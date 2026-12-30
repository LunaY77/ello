import {
  AlertCircle,
  ArrowRight,
  ArrowUp,
  Bell,
  BellOff,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  FileText,
  GitFork,
  GitPullRequest,
  Link2,
  Loader2,
  Paperclip,
  Radio,
  RotateCcw,
  User,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent as ReactClipboardEvent,
  type CSSProperties,
  type DragEvent as ReactDragEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';

import { extractMemoryCandidateFromInbox } from '../../model/memory-candidate';
import {
  canSubmitDecisionForm,
  isEditableKeyboardTarget,
  type DecisionAttachment,
  type DecisionSubmitPayload,
} from '../decision/decision-types';
import { DecisionInputBlock } from '../decision/DecisionInputBlock';

import {
  clearDeckDraft,
  DEFAULT_VISIBLE_ACTIVITY_COUNT,
  formatDeckStatusLabel,
  getDeckInboxFooterSpec,
  getDeckStackDepth,
  hasUnsavedDeckDraft,
  isImeComposingEvent,
  makeDeckDraftKey,
  readDeckDraft,
  sliceDeckActivities,
  stripLeadingAtPrefix,
  writeDeckDraft,
  type DeckActivityEntry,
  type DeckAttachment,
  type DeckBotRef,
  type DeckDraftRecord,
  type DeckInboxResolutionPayload,
  type DeckItem,
  type DeckItemStatus,
  type DeckOverflowAction,
  type DeckSourceAnchor,
  type DeckSwarmLink,
} from './deck-types';
import { DeckInboxBody } from './DeckInboxBody';
import { DeckItemStatusIcon } from './DeckItemStatusIcon';
import { DeckMarkdown } from './DeckMarkdown';
import {
  DeckInlineOverflowPanel,
  DeckOverflowMenu,
  type DeckInlineOverflowMode,
} from './DeckOverflowMenu';
import { DeckReadonlyTranscript } from './DeckReadonlyTranscript';
import './deck.css';

import { BotAvatar, getAvatarHueSync } from '@/components/bot-avatar';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { InlineCodeText } from '@/components/ui/inline-code-text';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import {
  extractClipboardFiles,
  hasTransferFiles,
} from '@/utils/clipboard-files';
import { cn } from '@/utils/cn';

const STACKED_BREAKPOINT_PX = 959;

/**
 * 测量与 `ResizeObserver` `contentRect.width` 及 CSS `@container` 内联尺寸严格一致的 content-box 宽度，
 * 消除 `960–1015px` 区间首帧（border-box）与次帧（content-box）翻转 `isStackedLayout` 的布局抖动。
 */
function measureContentBoxWidth(element: HTMLElement): number {
  const rectWidth = element.getBoundingClientRect().width;
  if (rectWidth <= 0) return 0;
  const style = window.getComputedStyle(element);
  const horizontalInsets =
    (Number.parseFloat(style.paddingLeft) || 0) +
    (Number.parseFloat(style.paddingRight) || 0) +
    (Number.parseFloat(style.borderLeftWidth) || 0) +
    (Number.parseFloat(style.borderRightWidth) || 0);
  return Math.max(0, rectWidth - horizontalInsets);
}

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'area[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'iframe',
  '[tabindex]:not([tabindex="-1"])',
  '[contenteditable="true"]',
].join(', ');

const VISIBLE_POPPER_SELECTOR =
  '[data-radix-popper-content-wrapper], [role="menu"][data-state="open"]';

const FOREGROUND_MODAL_SELECTOR = '[role="dialog"], [aria-modal="true"]';

/**
 * 递归检查元素及其全部祖先是否处于 `[inert]` / `[hidden]` / `aria-hidden` / 隐藏样式子树内。
 * 因为 CSS `display: none` 不会向子节点继承，必须逐层向上检查才能正确过滤保活/折叠子树。
 */
function isElementHiddenOrInert(element: HTMLElement): boolean {
  if (!element.isConnected) return true;
  if (element.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
    return true;
  }

  let current: HTMLElement | null = element;
  while (current) {
    if (current.inert) {
      return true;
    }
    const style = window.getComputedStyle(current);
    if (
      style.display === 'none' ||
      style.visibility === 'hidden' ||
      style.visibility === 'collapse'
    ) {
      return true;
    }
    current = current.parentElement;
  }

  if (
    typeof element.checkVisibility === 'function' &&
    !element.checkVisibility({ checkVisibilityCSS: true })
  ) {
    return true;
  }

  return false;
}

/**
 * 判断当前 `DeckDialog` 是否被其他可见前景模态（如后挂载的确认弹窗或命令面板）遮盖。
 * 若存在位于本弹窗之后的可见模态，禁止后台 `DeckDialog` 抢先吞掉 `Escape` 或劫持 `Tab` 焦点。
 */
function isDialogObscuredByForegroundModal(dialog: HTMLElement): boolean {
  const dialogs = document.querySelectorAll<HTMLElement>(
    FOREGROUND_MODAL_SELECTOR,
  );
  for (const other of dialogs) {
    if (other === dialog) continue;
    if (dialog.contains(other) || other.contains(dialog)) continue;
    if (other.getAttribute('data-state') === 'closed') continue;
    if (isElementHiddenOrInert(other)) continue;
    const isLaterInDom =
      (dialog.compareDocumentPosition(other) &
        Node.DOCUMENT_POSITION_FOLLOWING) !==
      0;
    if (isLaterInDom) {
      return true;
    }
  }
  return false;
}

/** 收集容器内当前可见、未被祖先隐藏或 `[inert]` 屏蔽的可聚焦元素，用于严格 `Tab` / `Shift+Tab` 焦点陷阱。 */
function getFocusableElements(container: HTMLElement): HTMLElement[] {
  const candidates = Array.from(
    container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
  );
  return candidates.filter((el) => {
    if (el.tabIndex < 0) return false;
    return !isElementHiddenOrInert(el);
  });
}

function hasVisibleRadixPopper(): boolean {
  const poppers = document.querySelectorAll<HTMLElement>(
    VISIBLE_POPPER_SELECTOR,
  );
  for (const popper of poppers) {
    if (popper.getAttribute('data-state') === 'closed') continue;
    if (!isElementHiddenOrInert(popper)) {
      return true;
    }
  }
  return false;
}

const INLINE_STATUS_OPTIONS: readonly (
  'in_progress' | 'waiting' | 'done' | 'cancelled'
)[] = ['in_progress', 'waiting', 'done', 'cancelled'];

const MAX_FALLBACK_VISIBLE_CHIPS = 8;

function getInlineStatusTriggerTone(status: DeckItemStatus): string {
  switch (status) {
    case 'needs_you':
      return 'text-warning';
    case 'waiting':
    case 'cancelled':
      return 'text-muted-foreground';
    case 'in_progress':
    case 'done':
      return 'text-foreground';
  }
}

function DeckAttachmentIcon({ kind }: { kind: DeckAttachment['kind'] }) {
  switch (kind) {
    case 'pr':
      return <GitPullRequest aria-hidden className="size-3 shrink-0" />;
    case 'swarm':
      return <GitFork aria-hidden className="size-3 shrink-0" />;
    case 'relay':
      return <Radio aria-hidden className="size-3 shrink-0" />;
    case 'link':
      return <Link2 aria-hidden className="size-3 shrink-0" />;
    case 'file':
      return <FileText aria-hidden className="size-3 shrink-0" />;
  }
}

function getSwarmStateDotClass(state: DeckSwarmLink['state']): string {
  switch (state) {
    case 'running':
      return 'bg-running animate-breathe';
    case 'waiting':
      return 'bg-warning-dot';
    case 'done':
      return 'bg-success';
    case 'failed':
      return 'bg-destructive';
  }
}

type UnifiedResourceChip =
  | { kind: 'attachment'; key: string; att: DeckAttachment }
  | { kind: 'swarm'; key: string; link: DeckSwarmLink };

function renderResourceChipButton(
  chip: UnifiedResourceChip,
  handlers: {
    onOpenAttachment?: (att: DeckAttachment) => void;
    onOpenSwarmLink?: (link: DeckSwarmLink) => void;
    onSelectItem?: (itemId: string) => void;
  },
  inPopover = false,
) {
  if (chip.kind === 'attachment') {
    const { att } = chip;
    const isPassingPr = Boolean(
      att.kind === 'pr' && att.statusLabel?.includes('✓'),
    );
    return (
      <button
        key={chip.key}
        type="button"
        data-testid={
          inPopover
            ? `deck-attachment-overflow-${att.id}`
            : `deck-attachment-chip-${att.id}`
        }
        title={att.meta ? `${att.name} · ${att.meta}` : att.name}
        onClick={() => {
          handlers.onOpenAttachment?.(att);
        }}
        className={cn(
          'ello-press-subtle inline-flex h-6 max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-xs text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring',
          inPopover && 'w-full justify-start',
        )}
      >
        <DeckAttachmentIcon kind={att.kind} />
        <span className="min-w-0 truncate">{att.name}</span>
        {att.meta && (
          <span className="shrink-0 text-2xs text-muted-foreground">
            {att.meta}
          </span>
        )}
        {att.statusLabel && (
          <span
            className={cn(
              'shrink-0 text-2xs font-medium',
              isPassingPr ? 'text-success' : 'text-muted-foreground',
            )}
          >
            {att.statusLabel}
          </span>
        )}
      </button>
    );
  }

  const { link } = chip;
  const workerPure = stripLeadingAtPrefix(link.workerName);
  return (
    <button
      key={chip.key}
      type="button"
      data-testid={
        inPopover
          ? `deck-swarm-overflow-${link.id}`
          : `deck-swarm-chip-${link.id}`
      }
      title={
        link.summary
          ? `${workerPure}: ${link.label} · ${link.summary}`
          : `${workerPure}: ${link.label}`
      }
      onClick={() => {
        if (handlers.onOpenSwarmLink) {
          handlers.onOpenSwarmLink(link);
        } else if (link.targetItemId) {
          handlers.onSelectItem?.(link.targetItemId);
        }
      }}
      className={cn(
        'ello-press-subtle inline-flex h-6 max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-xs text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring',
        inPopover && 'w-full justify-start',
      )}
    >
      <span
        aria-hidden
        className={cn(
          'size-1.5 shrink-0 rounded-full',
          getSwarmStateDotClass(link.state),
        )}
      />
      <span className="shrink-0 font-medium">{workerPure}</span>
      <span className="min-w-0 truncate text-muted-foreground">
        {link.label}
      </span>
    </button>
  );
}

/**
 * 关联资源芯片行（对齐 Orca `BotItemLinkChips`）：
 * - 单枚 `h-6 rounded-[var(--radius-sm)] border-border bg-paper text-xs`；
 * - 最多占两行（`54px`），超出部分自动隐藏并收拢为 `+N` 弹层，零裁切。
 */
function DeckLinkChipsRow({
  attachments,
  swarmLinks,
  onOpenAttachment,
  onOpenSwarmLink,
  onSelectItem,
  onPopoverOpenChange,
}: {
  attachments?: readonly DeckAttachment[];
  swarmLinks?: readonly DeckSwarmLink[];
  onOpenAttachment?: (att: DeckAttachment) => void;
  onOpenSwarmLink?: (link: DeckSwarmLink) => void;
  onSelectItem?: (itemId: string) => void;
  onPopoverOpenChange?: (open: boolean) => void;
}) {
  const { pick } = useI18n();
  const listRef = useRef<HTMLUListElement>(null);
  const chips = useMemo<UnifiedResourceChip[]>(() => {
    const out: UnifiedResourceChip[] = [];
    for (const att of attachments ?? []) {
      out.push({ kind: 'attachment', key: `att:${att.id}`, att });
    }
    for (const link of swarmLinks ?? []) {
      out.push({ kind: 'swarm', key: `swarm:${link.id}`, link });
    }
    return out;
  }, [attachments, swarmLinks]);

  const chipKeysSig = chips.map((c) => c.key).join('\n');
  const [visibleCount, setVisibleCount] = useState<number>(() =>
    Math.min(chips.length, MAX_FALLBACK_VISIBLE_CHIPS),
  );

  useLayoutEffect(() => {
    const root = listRef.current;
    if (!root) {
      setVisibleCount(Math.min(chips.length, MAX_FALLBACK_VISIBLE_CHIPS));
      return;
    }

    const measure = () => {
      const boxHeight = root.clientHeight;
      if (boxHeight <= 0) {
        setVisibleCount(Math.min(chips.length, MAX_FALLBACK_VISIBLE_CHIPS));
        return;
      }
      const items = Array.from(root.children).filter(
        (node): node is HTMLElement => node instanceof HTMLElement,
      );
      const firstClipped = items.findIndex(
        (node) => node.offsetTop + node.offsetHeight > boxHeight + 0.5,
      );
      setVisibleCount(firstClipped === -1 ? items.length : firstClipped);
    };

    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(root);
    return () => {
      observer.disconnect();
    };
  }, [chipKeysSig, chips.length]);

  if (chips.length === 0) return null;
  const overflowChips = chips.slice(visibleCount);

  return (
    <div
      data-testid="deck-resources-section"
      className="flex min-w-0 items-end gap-1.5"
    >
      <ul
        ref={listRef}
        aria-label={pick({ zh: '关联资源', en: 'Linked resources' })}
        className="relative m-0 flex max-h-[54px] min-w-0 flex-1 list-none flex-wrap items-center gap-1.5 overflow-hidden p-0"
      >
        {chips.map((chip, idx) => {
          const isOverflowed = idx >= visibleCount;
          return (
            <li
              key={chip.key}
              inert={isOverflowed || undefined}
              aria-hidden={isOverflowed || undefined}
              className="flex max-w-full min-w-0"
            >
              {renderResourceChipButton(chip, {
                onOpenAttachment,
                onOpenSwarmLink,
                onSelectItem,
              })}
            </li>
          );
        })}
      </ul>

      {overflowChips.length > 0 && (
        <Popover onOpenChange={onPopoverOpenChange}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid="deck-links-overflow-trigger"
              aria-label={pick({
                zh: `还有 ${overflowChips.length} 个关联资源`,
                en: `${overflowChips.length} more linked resources`,
              })}
              className="ello-press-subtle inline-flex h-6 shrink-0 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2 font-mono text-2xs font-medium text-muted-foreground tabular-nums transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              +{overflowChips.length}
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="end"
            sideOffset={6}
            data-testid="deck-links-overflow-popover"
            className="z-[var(--z-overlay)] flex max-h-[240px] w-[264px] flex-col gap-1 overflow-y-auto p-1.5"
          >
            {overflowChips.map((chip) =>
              renderResourceChipButton(
                chip,
                { onOpenAttachment, onOpenSwarmLink, onSelectItem },
                true,
              ),
            )}
          </PopoverContent>
        </Popover>
      )}
    </div>
  );
}

/** 动态卡片左侧 `20×20px` 头像/主体图块（与连续 1px 竖轨 0px 共轴）。 */
function ActivityActorTile({ entry }: { entry: DeckActivityEntry }) {
  if (entry.authorKind === 'bot') {
    return (
      <BotAvatar
        botId={entry.authorBotId}
        avatar={entry.authorAvatar}
        name={stripLeadingAtPrefix(entry.authorName)}
        size="xs"
        className="size-5 rounded-[var(--radius-sm)]"
      />
    );
  }
  if (entry.authorKind === 'user') {
    return (
      <span
        aria-hidden
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper-inset text-muted-foreground"
      >
        <User className="size-3" strokeWidth={2} />
      </span>
    );
  }
  if (entry.kind === 'watch_pr') {
    return (
      <span
        aria-hidden
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper-inset text-muted-foreground"
      >
        <GitPullRequest className="size-3" />
      </span>
    );
  }
  if (entry.kind === 'swarm') {
    return (
      <span
        aria-hidden
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper-inset text-muted-foreground"
      >
        <GitFork className="size-3" />
      </span>
    );
  }
  return (
    <span
      aria-hidden
      className="inline-flex size-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper-inset"
    >
      <span className="size-1.5 rounded-full bg-muted-foreground/70" />
    </span>
  );
}

function isQuietActivityEntry(entry: DeckActivityEntry): boolean {
  if (entry.foldedAskQuestion) return true;
  if (entry.cardTone) return entry.cardTone === 'quiet';
  return (
    entry.kind === 'status' ||
    entry.kind === 'system' ||
    entry.kind === 'watch_pr' ||
    entry.kind === 'swarm'
  );
}

export interface DeckDialogProps {
  /** 是否打开一叠；开启期间挂载 `useNativeBrowserOcclusion(open)`，关闭或卸载保证归零。 */
  open: boolean;
  /** 当前展示的工作项；为 `null` 时呈现温和完成态「都处理完了 / All caught up」。 */
  item: DeckItem | null;
  /** 当前项在锁定队列中的 1-based 序号（如 `1`）。 */
  queueIndex?: number;
  /** 锁定队列总件数（如 `3`）。 */
  queueTotal?: number;
  /** 除当前项外剩余待处理的 `needs_you` 件数（驱动纸片叠影层数与「先看下一件（还有 N 件）」）。 */
  remainingNeedsYouCount?: number;
  /** 下一件预览（当前项已回答且仍有下一件时用于渲染并自动聚焦主按钮「下一件：<标题>」）。 */
  nextItemPreview?: { id: string; title: string } | null;
  /** 当前项是否已在本轮作答收敛。 */
  answered?: boolean;
  /** 右上角 `⋯ -> 转交给` 可选目标 Bot 列表（展示纯名，零 `@`）。 */
  availableBots?: readonly DeckBotRef[];
  /** 受控单任务草稿（按 `item:<id>` 隔离）；省略时由组件内部按 `item:<id>` 字典隔离维护。 */
  draft?: DeckDraftRecord;
  onDraftChange?: (itemId: string, nextDraft: DeckDraftRecord) => void;
  /** 关闭一叠（Esc / 外部遮罩 / `×` / 完成态关闭）。 */
  onClose: () => void;
  /** 点击 Swarm 关联或指定任务切卡。 */
  onSelectItem?: (itemId: string) => void;
  /** 点击「下一件」或「先看下一件」推进队列。 */
  onNextItem?: () => void;
  /** 复用 `DecisionInputBlock` 的提交回调。 */
  onDecisionSubmit?: (
    itemId: string,
    payload: DecisionSubmitPayload,
  ) => void | Promise<void>;
  /** 复用 `DecisionInputBlock` 的失败重试回调。 */
  onDecisionRetry?: (
    itemId: string,
    payload: DecisionSubmitPayload,
  ) => void | Promise<void>;
  /** 5 类非 `choice` 阻塞卡（`cmd`/`bot_offer`/`soul_edit`/`memory_candidate`/`fail`）统一 Sticky 底栏拍板回调。 */
  onInboxResolve?: (
    payload: DeckInboxResolutionPayload,
  ) => void | Promise<void>;
  /** 非 `choice` 阻塞卡正在提交中态。 */
  inboxResolving?: boolean;
  /** 非 `choice` 阻塞卡提交失败错误文案。 */
  inboxErrorMessage?: string | null;
  /** 非 `choice` 阻塞卡处理完成后的简洁回执摘要。 */
  inboxResolvedReceipt?: string | null;
  /** 在决策区追加草稿附件回调。 */
  onAddDecisionAttachment?: (itemId: string) => void;
  /** 在决策区通过剪贴板粘贴或拖拽直接上传文件列表。 */
  onAddDecisionFiles?: (itemId: string, files: readonly File[]) => void;
  /** 决策区附件上传中态（独立于表单提交，防误重入）。 */
  decisionAttachmentsUploading?: boolean;
  /** 决策区附件上传独立错误提示（严禁复用表单提交错误通道）。 */
  decisionAttachmentError?: string | null;
  /** 关闭决策区附件上传错误提示回调。 */
  onDismissDecisionAttachmentError?: () => void;
  /** 非 `needs_you` 任务「接着说」提交回调（可选唤醒 Bot 继续推进，支持附件）。 */
  onFollowUpSubmit?: (
    itemId: string,
    payload: {
      text: string;
      attachments: DecisionAttachment[];
      wakeBot: boolean;
    },
  ) => void | Promise<void>;
  /** 非 `needs_you` 任务「接着说」追加附件回调。 */
  onAddFollowUpAttachment?: (itemId: string) => void;
  /** 非 `needs_you` 任务「接着说」通过剪贴板粘贴或拖拽直接上传文件列表。 */
  onAddFollowUpFiles?: (itemId: string, files: readonly File[]) => void;
  /** 非 `needs_you` 任务「接着说」附件上传中态。 */
  followUpAttachmentsUploading?: boolean;
  /** 初始拉取工作项详情中（避免冷打开未缓存工作项时误闪「都处理完了」）。 */
  loading?: boolean;
  /** 工作项详情加载失败文案（配合 `onRetryLoad`）。 */
  loadErrorMessage?: string | null;
  /** 点击加载失败重试按钮回调。 */
  onRetryLoad?: () => void;
  /** 右上角 `⋯` 菜单动作（改状态 / 强制完成 / 强制取消 / 转交 / 删除）。 */
  onOverflowAction?: (action: DeckOverflowAction) => void;
  /** 点击左栏或右栏相关文件 / PR / 链接 / Swarm / Honest Relay 芯片的回调。 */
  onOpenAttachment?: (attachment: DeckAttachment | DecisionAttachment) => void;
  /** 点击 Swarm 子 Worker 芯片的回调。 */
  onOpenSwarmLink?: (link: DeckSwarmLink) => void;
  /** 点击右栏「回到原话 / 打开会话」的回调。 */
  onJumpToSource?: (sessionId: string, anchor: DeckSourceAnchor | null) => void;
  /** 点击右栏顶部「加载更早」的回调。 */
  onLoadEarlierTranscript?: (sessionId: string) => void;
  /** 点击右栏底部「加载后续」的回调。 */
  onLoadLaterTranscript?: (sessionId: string) => void;
  /**
   * 展示形态：
   * - `'modal'`（默认）：全视口居中浮层（`fixed inset-0 z-[var(--z-deck)]`）；
   * - `'contained'`：限定于父舞台容器内（供 Storybook 720px 窄屏/内嵌预览使用），保留完整模态语义与焦点陷阱。
   */
  presentation?: 'modal' | 'contained';
  /** 打开时是否自动接管焦点（默认 `true`）。 */
  autoFocusOnOpen?: boolean;
  className?: string;
}

/**
 * 「一叠（Deck）」全局决策与任务审阅台主容器：
 * - 100% 复用 `DecisionInputBlock`（按 `item.id:askId` 复合 key 与 decisionId 严格隔离，
 *   支持单选 `1–9`、多选、自由输入、附件、只补充、409 与失败重试）；
 * - 全程挂载 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`；
 * - 内置 `Tab / Shift+Tab` 焦点陷阱、`useLayoutEffect` 开闭焦点恢复（兼容自由输入 `autoFocusInput`）、
 *   `[inert]` / 隐藏保活容器与前景模态守卫、`item:<id>` 草稿与异步续说状态隔离、分级 `Esc` 退让；
 * - 关闭按钮 `×` 置入对应顶栏 Flex 行（双栏在右栏最右、单栏与窄屏在左栏 `⋯` 右侧），实现全态 0px 垂直居中；
 * - 支持 `720–959px` 窄屏自动上下排布，零横向溢出。
 */
export function DeckDialog({
  open,
  item,
  queueIndex,
  queueTotal,
  remainingNeedsYouCount,
  nextItemPreview = null,
  answered = false,
  availableBots = [],
  draft: controlledDraft,
  onDraftChange,
  onClose,
  onSelectItem,
  onNextItem,
  onDecisionSubmit,
  onDecisionRetry,
  onInboxResolve,
  inboxResolving = false,
  inboxErrorMessage = null,
  inboxResolvedReceipt = null,
  onAddDecisionAttachment,
  onAddDecisionFiles,
  decisionAttachmentsUploading = false,
  decisionAttachmentError = null,
  onDismissDecisionAttachmentError,
  onFollowUpSubmit,
  onAddFollowUpAttachment,
  onAddFollowUpFiles,
  followUpAttachmentsUploading = false,
  loading = false,
  loadErrorMessage = null,
  onRetryLoad,
  onOverflowAction,
  onOpenAttachment,
  onOpenSwarmLink,
  onJumpToSource,
  onLoadEarlierTranscript,
  onLoadLaterTranscript,
  presentation = 'modal',
  autoFocusOnOpen = true,
  className,
}: DeckDialogProps) {
  const { locale, pick } = useI18n();
  const titleId = useId();
  const stageRef = useRef<HTMLDivElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const leftScrollBodyRef = useRef<HTMLDivElement>(null);
  const decisionZoneRef = useRef<HTMLDivElement>(null);
  const followUpDragDepthRef = useRef(0);
  const [followUpDragOver, setFollowUpDragOver] = useState(false);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);
  const nextActionButtonRef = useRef<HTMLButtonElement>(null);
  const resolvedTrackRef = useRef<{
    open: boolean;
    itemId: string | null;
    resolved: boolean;
  }>({ open: false, itemId: null, resolved: false });
  const isMountedRef = useRef(true);
  const followUpInFlightIdsRef = useRef<Set<string>>(new Set());

  // 强制 Electron 原生 WebContentsView 遮挡协议：open=true 期间 +1，关闭或 unmount 严格归零。
  useNativeBrowserOcclusion(open);

  const [internalDrafts, setInternalDrafts] = useState<
    Record<string, DeckDraftRecord>
  >({});
  const [trackedOpen, setTrackedOpen] = useState(open);
  const [trackedItemId, setTrackedItemId] = useState<string | null>(
    item?.id ?? null,
  );
  const [trackedSessionId, setTrackedSessionId] = useState<string | null>(
    item?.sourceExcerpt?.sessionId ?? null,
  );
  const [overflowMenuOpen, setOverflowMenuOpen] = useState(false);
  const [statusMenuOpen, setStatusMenuOpen] = useState(false);
  const [linksPopoverOpen, setLinksPopoverOpen] = useState(false);
  const [inlineOverflowMode, setInlineOverflowMode] =
    useState<DeckInlineOverflowMode | null>(null);
  const [highlightState, setHighlightState] = useState<{
    anchor: DeckSourceAnchor;
    nonce: number;
  } | null>(null);
  const [escBlurredNotice, setEscBlurredNotice] = useState(false);
  const [activitiesExpanded, setActivitiesExpanded] = useState(false);
  const [expandedFoldedAsks, setExpandedFoldedAsks] = useState<
    ReadonlySet<string>
  >(() => new Set());
  const [leftScrollHasBottomOverflow, setLeftScrollHasBottomOverflow] =
    useState(false);
  const [followUpWakeBot, setFollowUpWakeBot] = useState(true);
  const [followUpSubmittingByItem, setFollowUpSubmittingByItem] = useState<
    Record<string, boolean>
  >({});
  const [followUpErrorByItem, setFollowUpErrorByItem] = useState<
    Record<string, string | null>
  >({});
  const [memoryEditing, setMemoryEditing] = useState(false);
  const [memoryDraftBody, setMemoryDraftBody] = useState<string | null>(null);
  const [dismissedPreselectKeys, setDismissedPreselectKeys] = useState<
    ReadonlySet<string>
  >(() => new Set());
  const [isStackedLayout, setIsStackedLayout] = useState<boolean>(() =>
    typeof window !== 'undefined'
      ? window.innerWidth <= STACKED_BREAKPOINT_PX
      : false,
  );

  // 关闭、清空、切卡或绑定会话变更时同步复位菜单/内联面板/高亮与 Esc 失焦态，杜绝 Radix 卸载不回调导致 Esc/Tab 卡死。
  const currentItemId = item?.id ?? null;
  const currentSessionId = item?.sourceExcerpt?.sessionId ?? null;
  if (
    trackedOpen !== open ||
    trackedItemId !== currentItemId ||
    trackedSessionId !== currentSessionId
  ) {
    const resetActivityCollapse =
      trackedOpen !== open || trackedItemId !== currentItemId;
    setTrackedOpen(open);
    setTrackedItemId(currentItemId);
    setTrackedSessionId(currentSessionId);
    setOverflowMenuOpen(false);
    setStatusMenuOpen(false);
    setLinksPopoverOpen(false);
    setInlineOverflowMode(null);
    setHighlightState(null);
    setEscBlurredNotice(false);
    if (resetActivityCollapse) {
      setActivitiesExpanded(false);
      setExpandedFoldedAsks(new Set());
      setMemoryEditing(false);
      setMemoryDraftBody(null);
      if (!open) {
        setDismissedPreselectKeys(new Set());
      }
      followUpDragDepthRef.current = 0;
      setFollowUpDragOver(false);
    }
  }

  const anyMenuOpen = overflowMenuOpen || statusMenuOpen || linksPopoverOpen;

  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const updateLeftScrollOverflow = useCallback(() => {
    const el = leftScrollBodyRef.current;
    if (!el) {
      setLeftScrollHasBottomOverflow(false);
      return;
    }
    const remaining = el.scrollHeight - el.scrollTop - el.clientHeight;
    setLeftScrollHasBottomOverflow(remaining > 2);
  }, []);

  // 监听舞台容器 content-box 宽度以将单一关闭按钮 `×` 精准排入左/右顶栏 Flex 行，首帧前即完成对齐零跳动。
  useLayoutEffect(() => {
    if (!open) return;
    const stage = stageRef.current;
    if (!stage) return;

    const updateStackedFromWidth = (width: number) => {
      if (width > 0) {
        setIsStackedLayout(width <= STACKED_BREAKPOINT_PX);
      }
    };

    updateStackedFromWidth(measureContentBoxWidth(stage));

    if (typeof ResizeObserver === 'undefined') {
      return;
    }
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (entry) {
        updateStackedFromWidth(entry.contentRect.width);
      }
    });
    observer.observe(stage);
    return () => {
      observer.disconnect();
    };
  }, [open, currentItemId]);

  // 切卡或重新打开时同步复位左栏滚区 scrollTop，防止上一张卡滚动位置串台。
  useLayoutEffect(() => {
    if (!open) return;
    if (leftScrollBodyRef.current) {
      leftScrollBodyRef.current.scrollTop = 0;
    }
    updateLeftScrollOverflow();
  }, [open, currentItemId, updateLeftScrollOverflow]);

  // 监测左栏上方滚区的内容/尺寸变化，仅在下方存在剩余可滚内容时叠加柔和底部羽化遮罩。
  const currentActivityCount = item?.activities.length ?? 0;
  useLayoutEffect(() => {
    if (!open) return;
    updateLeftScrollOverflow();
    const scrollEl = leftScrollBodyRef.current;
    if (!scrollEl || typeof ResizeObserver === 'undefined') {
      return;
    }
    const observer = new ResizeObserver(() => {
      updateLeftScrollOverflow();
    });
    observer.observe(scrollEl);
    return () => {
      observer.disconnect();
    };
  }, [
    open,
    currentItemId,
    activitiesExpanded,
    currentActivityCount,
    isStackedLayout,
    inlineOverflowMode,
    locale,
    updateLeftScrollOverflow,
  ]);

  const currentItemKey = currentItemId ? makeDeckDraftKey(currentItemId) : null;
  const currentFollowUpSubmitting = Boolean(
    currentItemKey &&
    Object.hasOwn(followUpSubmittingByItem, currentItemKey) &&
    followUpSubmittingByItem[currentItemKey],
  );
  const currentFollowUpError =
    currentItemKey && Object.hasOwn(followUpErrorByItem, currentItemKey)
      ? (followUpErrorByItem[currentItemKey] ?? null)
      : null;

  const currentDraft = useMemo(() => {
    if (controlledDraft !== undefined) return controlledDraft;
    return readDeckDraft(internalDrafts, currentItemId);
  }, [controlledDraft, currentItemId, internalDrafts]);

  const updateDraftForItem = useCallback(
    (targetItemId: string, patch: Partial<DeckDraftRecord>) => {
      if (targetItemId === currentItemId) {
        setEscBlurredNotice(false);
      }
      if (controlledDraft !== undefined) {
        if (targetItemId === currentItemId) {
          onDraftChange?.(targetItemId, { ...controlledDraft, ...patch });
        }
        return;
      }
      setInternalDrafts((prev) => {
        const nextMap = writeDeckDraft(prev, targetItemId, patch);
        const updated = readDeckDraft(nextMap, targetItemId);
        onDraftChange?.(targetItemId, updated);
        return nextMap;
      });
    },
    [controlledDraft, currentItemId, onDraftChange],
  );

  const clearDraftForItem = useCallback(
    (targetItemId: string) => {
      if (targetItemId === currentItemId) {
        setEscBlurredNotice(false);
      }
      if (controlledDraft !== undefined) {
        if (targetItemId === currentItemId) {
          onDraftChange?.(targetItemId, readDeckDraft({}, null));
        }
        return;
      }
      setInternalDrafts((prev) => {
        const nextMap = clearDeckDraft(prev, targetItemId);
        onDraftChange?.(targetItemId, readDeckDraft({}, null));
        return nextMap;
      });
    },
    [controlledDraft, currentItemId, onDraftChange],
  );

  const updateCurrentDraft = useCallback(
    (patch: Partial<DeckDraftRecord>) => {
      if (!currentItemId) return;
      updateDraftForItem(currentItemId, patch);
    },
    [currentItemId, updateDraftForItem],
  );

  const isConflictResolved = item?.question?.submitPhase === 'conflict';
  const isResolved = answered || isConflictResolved;
  const isNonChoiceInboxCard = Boolean(
    item?.inboxItem &&
    item.inboxKind &&
    item.inboxKind !== 'choice' &&
    item.status === 'needs_you' &&
    !isResolved,
  );
  const activeQuestion = item?.question ?? null;
  const showQuestionBlock =
    !isNonChoiceInboxCard &&
    Boolean(activeQuestion) &&
    (isConflictResolved || (item?.status === 'needs_you' && !answered));
  const showChoicePrimaryFooter = showQuestionBlock && !isConflictResolved;
  const choiceAskScopeKey =
    item && activeQuestion ? `${item.id}:${activeQuestion.askId}` : null;
  const defaultRecommendedOptionId =
    showChoicePrimaryFooter && activeQuestion && !activeQuestion.multiSelect
      ? (activeQuestion.options?.find((opt) => opt.recommended && !opt.disabled)
          ?.id ?? null)
      : null;
  const shouldApplyDefaultRecommended = Boolean(
    defaultRecommendedOptionId &&
    choiceAskScopeKey &&
    !dismissedPreselectKeys.has(choiceAskScopeKey) &&
    currentDraft.mode === 'decide' &&
    currentDraft.selectedOptionIds.length === 0 &&
    currentDraft.text.trim().length === 0 &&
    currentDraft.attachments.length === 0,
  );
  const effectiveSelectedOptionIds = useMemo(
    () =>
      shouldApplyDefaultRecommended && defaultRecommendedOptionId
        ? [defaultRecommendedOptionId]
        : currentDraft.selectedOptionIds,
    [
      currentDraft.selectedOptionIds,
      defaultRecommendedOptionId,
      shouldApplyDefaultRecommended,
    ],
  );
  const choiceCanSubmit =
    showChoicePrimaryFooter && activeQuestion
      ? canSubmitDecisionForm({
          mode: currentDraft.mode,
          multiSelect: Boolean(activeQuestion.multiSelect),
          hasOptions: Boolean(
            activeQuestion.options && activeQuestion.options.length > 0,
          ),
          selectedOptionIds: effectiveSelectedOptionIds,
          draftText: currentDraft.text,
          draftAttachments: currentDraft.attachments,
        })
      : false;
  const choiceBusy =
    item?.question?.submitPhase === 'submitting' ||
    decisionAttachmentsUploading;

  const controlledSubmitPhase = item?.question?.submitPhase;

  const handleDecisionSubmitWrapped = useCallback(
    async (payload: DecisionSubmitPayload) => {
      const submitItemId = currentItemId;
      const submitControlledPhase = controlledSubmitPhase;
      if (!submitItemId) return;
      await onDecisionSubmit?.(submitItemId, payload);
      if (!isMountedRef.current || submitControlledPhase !== undefined) return;
      if (payload.mode === 'note') {
        updateDraftForItem(submitItemId, { text: '', attachments: [] });
      } else {
        clearDraftForItem(submitItemId);
      }
    },
    [
      clearDraftForItem,
      controlledSubmitPhase,
      currentItemId,
      onDecisionSubmit,
      updateDraftForItem,
    ],
  );

  const handleTriggerChoicePrimary = useCallback(() => {
    if (!showChoicePrimaryFooter || !choiceCanSubmit || choiceBusy) return;
    void handleDecisionSubmitWrapped({
      mode: currentDraft.mode,
      selectedOptionIds:
        currentDraft.mode === 'note' ? [] : [...effectiveSelectedOptionIds],
      text: currentDraft.text.trim(),
      attachments: [...currentDraft.attachments],
    });
  }, [
    choiceBusy,
    choiceCanSubmit,
    currentDraft.attachments,
    currentDraft.mode,
    currentDraft.text,
    effectiveSelectedOptionIds,
    handleDecisionSubmitWrapped,
    showChoicePrimaryFooter,
  ]);

  // 使用 `useLayoutEffect` 早于子组件 `DecisionInputBlock` 的 `useEffect(autoFocusInput)` 捕获原触发焦点，
  // 确保自由输入态打开后关闭一叠也能准确将焦点归还给原触发按钮而非退回 document.body。
  useLayoutEffect(() => {
    if (open && !wasOpenRef.current) {
      wasOpenRef.current = true;
      const active = document.activeElement;
      if (
        active instanceof HTMLElement &&
        !dialogRef.current?.contains(active)
      ) {
        previousFocusRef.current = active;
      }
      if (
        autoFocusOnOpen &&
        dialogRef.current &&
        !dialogRef.current.contains(document.activeElement)
      ) {
        dialogRef.current.focus();
      }
    } else if (!open && wasOpenRef.current) {
      wasOpenRef.current = false;
      const prev = previousFocusRef.current;
      previousFocusRef.current = null;
      if (prev?.isConnected) {
        prev.focus();
      }
    }
  }, [autoFocusOnOpen, open]);

  useLayoutEffect(() => {
    return () => {
      if (wasOpenRef.current) {
        wasOpenRef.current = false;
        const prev = previousFocusRef.current;
        previousFocusRef.current = null;
        if (prev?.isConnected) {
          prev.focus();
        }
      }
    };
  }, []);

  // 回答完成或 409 收敛后自动聚焦底部主按钮（「下一件：<标题>」或「关闭」），按回车即可连续推进：
  // - 当前已打开的同一卡片从待决转为已答复（含点击提交、`1–9` 快捷提交、多选/自由输入或 409 收敛）时，
  //   即使 `autoFocusOnOpen={false}`（如嵌入式或 Storybook 预览）也承接因选项按钮卸载丢失的焦点；
  // - 首次打开或直接切到已答复卡片时仍遵循 `autoFocusOnOpen`，防止静态预览初始挂载抢焦；
  // - 全程守卫弹窗与目标按钮未隐藏/`inert`、未被前景模态遮挡，且未打开 `⋯` 菜单或内联面板。
  useEffect(() => {
    const prev = resolvedTrackRef.current;
    const sameItemJustResolved =
      open &&
      currentItemId !== null &&
      isResolved &&
      prev.open &&
      prev.itemId === currentItemId &&
      !prev.resolved;
    const newlyShownResolved =
      open &&
      currentItemId !== null &&
      isResolved &&
      (!prev.open || prev.itemId !== currentItemId);

    resolvedTrackRef.current = {
      open,
      itemId: currentItemId,
      resolved: isResolved,
    };

    if (!(sameItemJustResolved || (autoFocusOnOpen && newlyShownResolved))) {
      return;
    }

    const container = dialogRef.current;
    const nextButton = nextActionButtonRef.current;
    if (!container || !nextButton) {
      return;
    }
    if (
      anyMenuOpen ||
      inlineOverflowMode !== null ||
      hasVisibleRadixPopper() ||
      isElementHiddenOrInert(container) ||
      isElementHiddenOrInert(nextButton) ||
      isDialogObscuredByForegroundModal(container)
    ) {
      return;
    }

    nextButton.focus();
  }, [
    anyMenuOpen,
    autoFocusOnOpen,
    currentItemId,
    inlineOverflowMode,
    isResolved,
    open,
  ]);

  // 严格分级 `Esc` 退让与 `Tab` 兜底：
  // 处于 `[inert]` / 隐藏保活容器或被更高层可见前景模态遮挡时完全放行，不误关、不抢焦。
  useGlobalKeydown(
    (event) => {
      const container = dialogRef.current;
      if (
        !container ||
        isElementHiddenOrInert(container) ||
        isDialogObscuredByForegroundModal(container)
      ) {
        return;
      }

      if (event.key === 'Escape') {
        if (isImeComposingEvent(event) || event.repeat) {
          return;
        }

        if (anyMenuOpen || hasVisibleRadixPopper()) {
          return;
        }

        if (inlineOverflowMode !== null) {
          event.preventDefault();
          setInlineOverflowMode(null);
          container.focus();
          return;
        }

        const active = document.activeElement;
        const activeInDialog =
          active instanceof HTMLElement && container.contains(active);

        if (activeInDialog && isEditableKeyboardTarget(active)) {
          const liveInputValue =
            active instanceof HTMLInputElement ||
            active instanceof HTMLTextAreaElement
              ? active.value.trim().length > 0
              : false;
          if (liveInputValue || hasUnsavedDeckDraft(currentDraft)) {
            event.preventDefault();
            active.blur();
            container.focus();
            setEscBlurredNotice(true);
            return;
          }
        }

        event.preventDefault();
        onClose();
        return;
      }

      if (
        event.key === 'Enter' &&
        !isImeComposingEvent(event) &&
        !event.repeat
      ) {
        if (
          anyMenuOpen ||
          hasVisibleRadixPopper() ||
          inlineOverflowMode !== null
        ) {
          return;
        }
        const active = document.activeElement;
        const isMetaEnter = event.metaKey || event.ctrlKey;
        const isNonInteractiveFocus =
          !(active instanceof HTMLButtonElement) &&
          !(active instanceof HTMLAnchorElement) &&
          !isEditableKeyboardTarget(active);

        if (
          item?.inboxItem &&
          item.inboxKind &&
          item.inboxKind !== 'choice' &&
          item.status === 'needs_you' &&
          !isResolved &&
          !inboxResolving &&
          (isMetaEnter || isNonInteractiveFocus)
        ) {
          const originalBody =
            item.inboxKind === 'memory_candidate'
              ? extractMemoryCandidateFromInbox(item.inboxItem, {
                  botName: stripLeadingAtPrefix(item.bot.name),
                }).proposedBody
              : '';
          const effectiveBody =
            memoryDraftBody !== null ? memoryDraftBody : originalBody;
          const trimmedDraft = effectiveBody.trim();
          const isBlankMemory =
            item.inboxKind === 'memory_candidate' && trimmedDraft.length === 0;
          if (isBlankMemory) {
            return;
          }
          const hasEdits =
            item.inboxKind === 'memory_candidate' &&
            trimmedDraft.length > 0 &&
            trimmedDraft !== originalBody.trim();
          const spec = getDeckInboxFooterSpec(item.inboxKind, locale, {
            hasMemoryEdits: hasEdits,
          });
          event.preventDefault();
          const editedBody =
            item.inboxKind === 'memory_candidate' &&
            spec.primaryDecision === 'edit_accept'
              ? trimmedDraft
              : undefined;
          void onInboxResolve?.({
            inboxItemId: item.inboxItem.id,
            kind: item.inboxKind,
            decision: spec.primaryDecision,
            ...(editedBody !== undefined ? { editedBody } : {}),
          });
          return;
        }

        if (
          showChoicePrimaryFooter &&
          choiceCanSubmit &&
          !choiceBusy &&
          (isMetaEnter || isNonInteractiveFocus)
        ) {
          event.preventDefault();
          handleTriggerChoicePrimary();
          return;
        }
      }

      if (event.key === 'Tab' && presentation === 'modal') {
        if (anyMenuOpen || hasVisibleRadixPopper()) return;
        const active = document.activeElement;
        if (active && container.contains(active)) return;
        const focusables = getFocusableElements(container);
        event.preventDefault();
        if (focusables.length === 0) {
          container.focus();
        } else if (event.shiftKey) {
          focusables[focusables.length - 1]?.focus();
        } else {
          focusables[0]?.focus();
        }
      }
    },
    {
      enabled: open,
      scopeRef: dialogRef,
      allowRepeat: true,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  const handleDialogKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'Tab') return;
    const container = dialogRef.current;
    if (
      !container ||
      anyMenuOpen ||
      hasVisibleRadixPopper() ||
      isElementHiddenOrInert(container) ||
      isDialogObscuredByForegroundModal(container)
    ) {
      return;
    }

    const focusables = getFocusableElements(container);
    if (focusables.length === 0) {
      event.preventDefault();
      container.focus();
      return;
    }

    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = document.activeElement;

    if (event.shiftKey) {
      if (active === first || active === container) {
        event.preventDefault();
        last?.focus();
      }
    } else if (active === last) {
      event.preventDefault();
      first?.focus();
    }
  };

  const handleDecisionRetryWrapped = useCallback(
    async (payload: DecisionSubmitPayload) => {
      const submitItemId = currentItemId;
      const submitControlledPhase = controlledSubmitPhase;
      if (!submitItemId) return;
      const handler = onDecisionRetry ?? onDecisionSubmit;
      await handler?.(submitItemId, payload);
      if (!isMountedRef.current || submitControlledPhase !== undefined) return;
      if (payload.mode === 'note') {
        updateDraftForItem(submitItemId, { text: '', attachments: [] });
      } else {
        clearDraftForItem(submitItemId);
      }
    },
    [
      clearDraftForItem,
      controlledSubmitPhase,
      currentItemId,
      onDecisionRetry,
      onDecisionSubmit,
      updateDraftForItem,
    ],
  );

  const handleFollowUpSubmitInternal = useCallback(async () => {
    const submitItemId = currentItemId;
    if (!submitItemId) return;
    const submitItemKey = makeDeckDraftKey(submitItemId);
    if (followUpInFlightIdsRef.current.has(submitItemKey)) {
      return;
    }
    const trimmed = currentDraft.followUpText.trim();
    const attachmentsSnapshot = [...currentDraft.followUpAttachments];
    if (!trimmed && attachmentsSnapshot.length === 0) return;

    followUpInFlightIdsRef.current.add(submitItemKey);
    setFollowUpSubmittingByItem((prev) =>
      Object.fromEntries([...Object.entries(prev), [submitItemKey, true]]),
    );
    setFollowUpErrorByItem((prev) =>
      Object.fromEntries([...Object.entries(prev), [submitItemKey, null]]),
    );

    try {
      await onFollowUpSubmit?.(submitItemId, {
        text: trimmed,
        attachments: attachmentsSnapshot,
        wakeBot: followUpWakeBot,
      });
      if (!isMountedRef.current) return;
      updateDraftForItem(submitItemId, {
        followUpText: '',
        followUpAttachments: [],
      });
    } catch (err) {
      if (!isMountedRef.current) return;
      const errMsg =
        err instanceof Error && err.message
          ? err.message
          : pick({
              zh: '发送失败，草稿已保留，请重试',
              en: 'Failed to send. Your draft is preserved.',
            });
      setFollowUpErrorByItem((prev) =>
        Object.fromEntries([...Object.entries(prev), [submitItemKey, errMsg]]),
      );
    } finally {
      followUpInFlightIdsRef.current.delete(submitItemKey);
      if (isMountedRef.current) {
        setFollowUpSubmittingByItem((prev) =>
          Object.fromEntries([...Object.entries(prev), [submitItemKey, false]]),
        );
      }
    }
  }, [
    currentDraft.followUpAttachments,
    currentDraft.followUpText,
    currentItemId,
    followUpWakeBot,
    onFollowUpSubmit,
    pick,
    updateDraftForItem,
  ]);

  const handleFollowUpKeyDown = (
    event: ReactKeyboardEvent<HTMLInputElement>,
  ) => {
    if (isImeComposingEvent(event.nativeEvent) || event.repeat) return;
    if (event.key !== 'Enter') return;
    event.preventDefault();
    void handleFollowUpSubmitInternal();
  };

  if (!open) {
    return null;
  }

  // 解析当前任务所属 Bot 底板色相，让一叠背景自然切到该 Bot 的克制色温。
  const botFloorStyle: CSSProperties = (() => {
    if (!item) {
      return {
        '--bot-hue': '260',
        '--bot-chroma': '0',
      } as CSSProperties;
    }
    const resolved = getAvatarHueSync(
      item.bot.avatar,
      item.bot.id || item.bot.name,
    );
    const hue = item.bot.hue ?? resolved?.hue ?? 260;
    const chroma = item.bot.chroma ?? resolved?.chroma ?? 0.8;
    return {
      '--bot-hue': String(hue),
      '--bot-chroma': String(chroma),
    } as CSSProperties;
  })();

  const hasRightPane = Boolean(
    item && item.sourceExcerpt && item.sourceExcerpt.state !== 'no_session',
  );
  const showCloseInLeftHeader = !hasRightPane || isStackedLayout;

  // 计算队列剩余件数与纸片叠影层数：>= 2 件呈现 1–2 层克制叠影，仅 1 件零叠层。
  const totalStackRemaining = (() => {
    if (!item) return 0;
    if (remainingNeedsYouCount !== undefined) {
      const currentCountsAsRemaining =
        item.status === 'needs_you' && !isResolved ? 1 : 0;
      return remainingNeedsYouCount + currentCountsAsRemaining;
    }
    if (queueTotal !== undefined) {
      return queueTotal;
    }
    return 1;
  })();

  const stackDepth = getDeckStackDepth(totalStackRemaining);

  const stageContainerClass =
    presentation === 'modal'
      ? 'fixed inset-0 z-[var(--z-deck)] flex items-center justify-center p-4 sm:p-7'
      : 'relative z-[var(--z-deck)] flex min-h-[580px] w-full items-center justify-center p-3 sm:p-6';

  const closeLabel = pick({ zh: '关闭一叠', en: 'Close deck' });

  const closeButtonNode = (
    <button
      type="button"
      data-testid="deck-close-btn"
      aria-label={closeLabel}
      onClick={onClose}
      className="ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    >
      <X aria-hidden className="size-4" />
    </button>
  );

  // 冷启动加载态 / 加载失败态（item === null 且正在拉取或报错，严禁误闪「都处理完了」）
  if (!item && (loading || loadErrorMessage)) {
    return (
      <div
        ref={stageRef}
        data-bot-floor
        data-testid="deck-backdrop"
        style={botFloorStyle}
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) {
            onClose();
          }
        }}
        className={cn(
          'ello-deck-stage bg-[color-mix(in_srgb,var(--floor)_74%,var(--overlay))]',
          stageContainerClass,
          className,
        )}
      >
        <div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          tabIndex={-1}
          data-testid="deck-dialog"
          data-deck-loading={loading ? 'true' : 'false'}
          data-stack-depth="0"
          onKeyDown={handleDialogKeyDown}
          className="ello-deck-enter relative flex w-full max-w-[440px] flex-col items-center gap-4 overflow-hidden rounded-[var(--radius-deck)] border border-border bg-paper px-7 pt-4 pb-8 text-center shadow-[var(--paper-lift),var(--shadow-lg)] outline-none"
        >
          <div className="flex w-full justify-end">{closeButtonNode}</div>
          {loading ? (
            <>
              <Loader2
                aria-hidden
                className="size-6 animate-spin text-muted-foreground"
              />
              <h2
                id={titleId}
                data-testid="deck-loading-title"
                className="text-sm font-medium text-muted-foreground"
              >
                {pick({ zh: '正在加载任务详情…', en: 'Loading task details…' })}
              </h2>
            </>
          ) : (
            <>
              <AlertCircle aria-hidden className="size-6 text-destructive" />
              <h2
                id={titleId}
                data-testid="deck-load-error-title"
                className="text-sm font-semibold text-foreground"
              >
                {pick({
                  zh: '加载任务详情失败',
                  en: 'Failed to load task details',
                })}
              </h2>
              {loadErrorMessage && (
                <p className="text-xs text-muted-foreground">
                  {loadErrorMessage}
                </p>
              )}
              <div className="flex items-center gap-2">
                {onRetryLoad && (
                  <button
                    type="button"
                    data-testid="deck-load-retry-btn"
                    onClick={onRetryLoad}
                    className="ello-press inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper px-3 text-xs font-medium text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <RotateCcw aria-hidden className="size-3.5" />
                    <span>{pick({ zh: '重试', en: 'Retry' })}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={onClose}
                  className="ello-press inline-flex h-8 cursor-pointer items-center rounded-[var(--radius-md)] bg-primary px-3 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {pick({ zh: '关闭', en: 'Close' })}
                </button>
              </div>
            </>
          )}
        </div>
      </div>
    );
  }

  // 队列清空完成态（item === null）
  if (!item) {
    return (
      <div
        ref={stageRef}
        data-bot-floor
        data-testid="deck-backdrop"
        style={botFloorStyle}
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) {
            onClose();
          }
        }}
        className={cn(
          'ello-deck-stage bg-[color-mix(in_srgb,var(--floor)_74%,var(--overlay))]',
          stageContainerClass,
          className,
        )}
      >
        <div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          tabIndex={-1}
          data-testid="deck-dialog"
          data-deck-empty="true"
          data-stack-depth="0"
          onKeyDown={handleDialogKeyDown}
          className="ello-deck-enter relative flex w-full max-w-[440px] flex-col items-center gap-4 overflow-hidden rounded-[var(--radius-deck)] border border-border bg-paper px-7 pt-4 pb-8 text-center shadow-[var(--paper-lift),var(--shadow-lg)] outline-none"
        >
          <div className="flex w-full justify-end">{closeButtonNode}</div>

          <span
            aria-hidden
            className="inline-flex size-10 items-center justify-center rounded-full border border-[var(--deck-inset-border)] bg-paper-inset text-success"
          >
            <Check className="size-5" strokeWidth={2.4} />
          </span>

          <h2
            id={titleId}
            data-testid="deck-all-caught-up-title"
            className="text-lg font-semibold tracking-[-0.01em] text-foreground"
          >
            {pick({ zh: '都处理完了', en: 'All caught up' })}
          </h2>

          <button
            ref={nextActionButtonRef}
            type="button"
            data-testid="deck-empty-close-btn"
            onClick={onClose}
            className="ello-press inline-flex h-9 min-w-[120px] cursor-pointer items-center justify-center rounded-[var(--radius-md)] bg-primary px-4 text-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
          >
            {pick({ zh: '关闭', en: 'Close' })}
          </button>
        </div>
      </div>
    );
  }

  const botPureName = stripLeadingAtPrefix(item.bot.name);
  const statusLabel = formatDeckStatusLabel(item.status, locale);
  const statusTriggerTone = getInlineStatusTriggerTone(item.status);
  const nonChoiceInboxKind =
    isNonChoiceInboxCard && item.inboxKind && item.inboxKind !== 'choice'
      ? item.inboxKind
      : null;
  const originalMemoryBody =
    nonChoiceInboxKind === 'memory_candidate' && item.inboxItem
      ? extractMemoryCandidateFromInbox(item.inboxItem, {
          botName: botPureName,
        }).proposedBody
      : '';
  const effectiveMemoryBody =
    memoryDraftBody !== null ? memoryDraftBody : originalMemoryBody;
  const trimmedMemoryDraft = effectiveMemoryBody.trim();
  const hasMemoryEdits =
    nonChoiceInboxKind === 'memory_candidate' &&
    trimmedMemoryDraft.length > 0 &&
    trimmedMemoryDraft !== originalMemoryBody.trim();
  const isMemoryDraftBlank =
    nonChoiceInboxKind === 'memory_candidate' &&
    trimmedMemoryDraft.length === 0;
  const nonChoiceFooterSpec = nonChoiceInboxKind
    ? getDeckInboxFooterSpec(nonChoiceInboxKind, locale, { hasMemoryEdits })
    : null;
  const remainingCount = remainingNeedsYouCount ?? 0;
  const hasAttachments = Boolean(
    item.attachments && item.attachments.length > 0,
  );
  const hasSwarmLinks = Boolean(item.swarmLinks && item.swarmLinks.length > 0);
  const excerptSessionId = item.sourceExcerpt?.sessionId ?? null;
  const activitySlice = sliceDeckActivities(
    item.activities,
    activitiesExpanded,
    DEFAULT_VISIBLE_ACTIVITY_COUNT,
  );
  const showFollowUpComposer =
    !showQuestionBlock && !isNonChoiceInboxCard && item.kind !== 'inbox_item';
  const resolvedReceiptText =
    inboxResolvedReceipt || item.question?.resolvedAnswer || null;
  const hasFooterContent =
    isResolved ||
    isNonChoiceInboxCard ||
    showChoicePrimaryFooter ||
    remainingCount > 0;
  const showBottomBar = showFollowUpComposer || hasFooterContent;
  const showSingleColumnSessionMeta = Boolean(
    (!hasRightPane || isStackedLayout) && item.sessionTitle,
  );
  const hasMetadataDl = Boolean(item.doneMeans || showSingleColumnSessionMeta);
  const canSendFollowUp =
    (currentDraft.followUpText.trim().length > 0 ||
      currentDraft.followUpAttachments.length > 0) &&
    !currentFollowUpSubmitting &&
    !followUpAttachmentsUploading;

  const handleTriggerInboxDecision = (decision: string) => {
    if (!item.inboxItem || !nonChoiceInboxKind || inboxResolving) return;
    if (
      nonChoiceInboxKind === 'memory_candidate' &&
      decision !== 'reject' &&
      isMemoryDraftBlank
    ) {
      return;
    }
    const effectiveDecision =
      nonChoiceInboxKind === 'memory_candidate' && decision !== 'reject'
        ? hasMemoryEdits
          ? 'edit_accept'
          : 'accept'
        : decision;
    const editedBody =
      nonChoiceInboxKind === 'memory_candidate' &&
      effectiveDecision === 'edit_accept'
        ? trimmedMemoryDraft
        : undefined;
    void onInboxResolve?.({
      inboxItemId: item.inboxItem.id,
      kind: nonChoiceInboxKind,
      decision: effectiveDecision,
      ...(editedBody !== undefined ? { editedBody } : {}),
    });
  };

  const handleMemoryEditingToggle = (nextEditing: boolean) => {
    if (nextEditing && memoryDraftBody === null && item.inboxItem) {
      setMemoryDraftBody(originalMemoryBody);
    }
    setMemoryEditing(nextEditing);
  };

  // 队列进度胶囊仅在多件时展示
  const showQueueCounter =
    queueIndex !== undefined &&
    queueTotal !== undefined &&
    queueIndex > 0 &&
    queueTotal > 1;

  const toggleFoldedAsk = (entryId: string) => {
    setExpandedFoldedAsks((prev) => {
      const next = new Set(prev);
      if (!next.delete(entryId)) {
        next.add(entryId);
      }
      return next;
    });
  };

  const handleFocusDecisionCard = () => {
    if (leftScrollBodyRef.current) {
      leftScrollBodyRef.current.scrollTop = 0;
    }
    const zone = decisionZoneRef.current;
    if (!zone) return;
    const firstFocusable = getFocusableElements(zone)[0];
    firstFocusable?.focus();
  };

  const metadataDlNode = hasMetadataDl ? (
    <dl
      data-testid="deck-metadata-dl"
      className={cn(
        'grid grid-cols-[60px_minmax(0,1fr)] gap-x-2.5 gap-y-1 text-xs leading-[1.5]',
        showQuestionBlock ? 'mt-3.5' : 'mb-4',
      )}
    >
      {item.doneMeans && (
        <>
          <dt className="text-muted-foreground">
            {pick({ zh: '完成标准', en: 'Done means' })}
          </dt>
          <dd
            data-testid="deck-done-means"
            className="min-w-0 [overflow-wrap:anywhere] break-words text-foreground"
          >
            {item.doneMeans}
          </dd>
        </>
      )}
      {showSingleColumnSessionMeta && item.sessionTitle && (
        <>
          <dt className="text-muted-foreground">
            {pick({ zh: '原会话', en: 'Session' })}
          </dt>
          <dd className="min-w-0 truncate text-foreground">
            {item.sessionTitle}
          </dd>
        </>
      )}
    </dl>
  ) : null;

  const activityTimelineNode =
    item.activities.length > 0 ? (
      <section
        aria-label={pick({ zh: '动态', en: 'Activity' })}
        data-testid="deck-activity-list"
        data-activities-expanded={activitiesExpanded ? 'true' : 'false'}
        className={cn(
          'flex min-w-0 flex-col',
          showQuestionBlock && !hasMetadataDl && 'mt-4',
          showQuestionBlock && hasMetadataDl && 'mt-3.5',
        )}
      >
        <div className="mb-1.5 flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
          <span>{pick({ zh: '动态', en: 'Activity' })}</span>
          {showQuestionBlock && (
            <span className="font-mono text-2xs text-muted-foreground tabular-nums">
              {pick({
                zh: `${item.activities.length} 条`,
                en: `${item.activities.length}`,
              })}
            </span>
          )}
        </div>

        {activitySlice.isCollapsible && (
          <button
            type="button"
            data-testid="deck-activity-expand-toggle"
            aria-expanded={activitiesExpanded}
            onClick={() => {
              setActivitiesExpanded((prev) => !prev);
            }}
            className="ello-press-subtle mb-1.5 inline-flex h-6 w-fit cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper-inset px-2 text-2xs font-medium text-muted-foreground transition-colors hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {activitiesExpanded ? (
              <ChevronUp aria-hidden className="size-3 shrink-0" />
            ) : (
              <ChevronDown aria-hidden className="size-3 shrink-0" />
            )}
            <span>
              {activitiesExpanded
                ? pick({
                    zh: '收起更早动态',
                    en: 'Show fewer updates',
                  })
                : pick({
                    zh: `展开更早 ${activitySlice.hiddenCount} 条动态`,
                    en:
                      activitySlice.hiddenCount === 1
                        ? 'Show 1 earlier update'
                        : `Show ${activitySlice.hiddenCount} earlier updates`,
                  })}
            </span>
          </button>
        )}

        <div
          data-testid="deck-activity-rail"
          className="ello-deck-activity-rail"
        >
          {activitySlice.visibleActivities.map((entry) => {
            const clickable = Boolean(
              hasRightPane &&
              entry.source?.reachable &&
              excerptSessionId &&
              entry.source.sessionId === excerptSessionId,
            );
            const pureActor = stripLeadingAtPrefix(entry.authorName);

            // 1. 折叠历史已答复提问（默认安静单行，点击原地展开）
            if (entry.foldedAskQuestion) {
              const isAskOpen = expandedFoldedAsks.has(entry.id);
              const answerBody = entry.foldedAnswerText || entry.text;
              return (
                <div
                  key={entry.id}
                  className="relative my-[5px] rounded-[var(--radius-xl)] bg-paper"
                >
                  <div
                    data-testid={`deck-activity-${entry.id}`}
                    data-activity-tone="quiet"
                    data-activity-folded-ask="true"
                    data-activity-anchored={clickable ? 'true' : 'false'}
                    className="ello-deck-activity-card ello-deck-activity-card-quiet ello-deck-activity-card-clickable flex min-w-0 flex-col px-3.5 py-2"
                  >
                    <button
                      type="button"
                      aria-expanded={isAskOpen}
                      data-testid={`deck-activity-folded-toggle-${entry.id}`}
                      onClick={() => {
                        toggleFoldedAsk(entry.id);
                        if (clickable && entry.source) {
                          const anchor = entry.source;
                          setHighlightState((prev) => ({
                            anchor,
                            nonce: (prev?.nonce ?? 0) + 1,
                          }));
                        }
                      }}
                      className="flex w-full min-w-0 cursor-pointer items-start gap-2 text-left focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <ActivityActorTile entry={entry} />
                      <span className="flex min-w-0 flex-1 items-center gap-1.5 text-xs leading-5 text-muted-foreground">
                        <span className="shrink-0">
                          {pick({ zh: '已答复', en: 'Answered' })}
                        </span>
                        <strong className="min-w-0 truncate font-medium text-foreground">
                          {entry.foldedAskQuestion}
                        </strong>
                        <ChevronRight
                          aria-hidden
                          className={cn(
                            'size-3 shrink-0 opacity-65 transition-transform duration-[150ms] ease-[var(--ease-out)]',
                            isAskOpen && 'rotate-90',
                          )}
                        />
                      </span>
                      <time className="ml-auto shrink-0 font-mono text-2xs leading-5 whitespace-nowrap text-muted-foreground tabular-nums">
                        {entry.timestampLabel}
                      </time>
                    </button>
                    {isAskOpen && answerBody && (
                      <div
                        data-testid={`deck-activity-folded-body-${entry.id}`}
                        className="mt-1.5 border-t border-border-subtle pt-1.5 text-xs leading-[1.52] [overflow-wrap:anywhere] break-words text-foreground"
                      >
                        {answerBody}
                      </div>
                    )}
                  </div>
                </div>
              );
            }

            // 2. 安静事件卡（创建、状态流转、关联资源、系统事件）：单行主语前置
            if (isQuietActivityEntry(entry)) {
              const showActorPrefix =
                entry.authorKind !== 'system' &&
                Boolean(pureActor) &&
                !entry.text.startsWith(pureActor);
              const quietContent = (
                <div className="flex w-full min-w-0 items-start gap-2">
                  <ActivityActorTile entry={entry} />
                  <span className="min-w-0 flex-1 text-xs leading-5 [overflow-wrap:anywhere] break-words text-muted-foreground">
                    {showActorPrefix && (
                      <strong className="mr-1 font-medium text-foreground">
                        {pureActor}
                      </strong>
                    )}
                    {entry.metaBadge && (
                      <span className="mr-1.5 inline-flex h-[18px] items-center rounded-[var(--radius-xs)] bg-paper-inset px-1.5 align-middle text-2xs font-medium text-muted-foreground">
                        {entry.metaBadge}
                      </span>
                    )}
                    <span>{entry.text}</span>
                    {entry.statusTarget && (
                      <span className="ml-1 inline-flex items-center gap-1 align-middle font-medium text-foreground">
                        <DeckItemStatusIcon status={entry.statusTarget} />
                        <span>
                          {formatDeckStatusLabel(entry.statusTarget, locale)}
                        </span>
                      </span>
                    )}
                  </span>
                  <time className="ml-auto shrink-0 font-mono text-2xs leading-5 whitespace-nowrap text-muted-foreground tabular-nums">
                    {entry.timestampLabel}
                  </time>
                </div>
              );

              if (clickable && entry.source) {
                const sourceAnchor = entry.source;
                return (
                  <div
                    key={entry.id}
                    className="relative my-[5px] rounded-[var(--radius-xl)] bg-paper"
                  >
                    <button
                      type="button"
                      data-testid={`deck-activity-${entry.id}`}
                      data-activity-tone="quiet"
                      data-activity-anchored="true"
                      onClick={() => {
                        setHighlightState((prev) => ({
                          anchor: sourceAnchor,
                          nonce: (prev?.nonce ?? 0) + 1,
                        }));
                      }}
                      className="ello-deck-activity-card ello-deck-activity-card-quiet ello-deck-activity-card-clickable flex w-full min-w-0 cursor-pointer flex-col px-3.5 py-2 text-left focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      {quietContent}
                    </button>
                  </div>
                );
              }

              return (
                <div
                  key={entry.id}
                  className="relative my-[5px] rounded-[var(--radius-xl)] bg-paper"
                >
                  <div
                    data-testid={`deck-activity-${entry.id}`}
                    data-activity-tone="quiet"
                    data-activity-anchored="false"
                    className="ello-deck-activity-card ello-deck-activity-card-quiet flex min-w-0 flex-col px-3.5 py-2"
                  >
                    {quietContent}
                  </div>
                </div>
              );
            }

            // 3. 正文评论 / 进展汇报卡：微抬底面 + inset-ring + 顶行头像/纯名/时间 + 紧凑 Markdown 正文
            const bodyCardInner = (
              <>
                <div className="flex w-full min-w-0 items-center gap-2">
                  <ActivityActorTile entry={entry} />
                  <span className="min-w-0 truncate text-xs leading-5 font-medium text-foreground">
                    {pureActor}
                  </span>
                  {entry.metaBadge && (
                    <span className="inline-flex h-[18px] shrink-0 items-center rounded-[var(--radius-xs)] bg-paper-inset px-1.5 text-2xs font-medium text-muted-foreground">
                      {entry.metaBadge}
                    </span>
                  )}
                  <time className="ml-auto shrink-0 font-mono text-2xs leading-5 whitespace-nowrap text-muted-foreground tabular-nums">
                    {entry.timestampLabel}
                  </time>
                </div>
                <div className="min-w-0">
                  <DeckMarkdown
                    content={entry.text}
                    surface="paper"
                    compact
                    nonInteractive={clickable}
                  />
                </div>
              </>
            );

            if (clickable && entry.source) {
              const sourceAnchor = entry.source;
              const triggerHighlight = () => {
                setHighlightState((prev) => ({
                  anchor: sourceAnchor,
                  nonce: (prev?.nonce ?? 0) + 1,
                }));
              };
              return (
                <div
                  key={entry.id}
                  className="relative my-[5px] rounded-[var(--radius-xl)] bg-paper"
                >
                  <div
                    role="button"
                    tabIndex={0}
                    data-testid={`deck-activity-${entry.id}`}
                    data-activity-tone="substantive"
                    data-activity-anchored="true"
                    onClick={triggerHighlight}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter' || event.key === ' ') {
                        event.preventDefault();
                        triggerHighlight();
                      }
                    }}
                    className="ello-deck-activity-card ello-deck-activity-card-body ello-deck-activity-card-clickable flex w-full min-w-0 cursor-pointer flex-col gap-1.5 px-3.5 py-2.5 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    {bodyCardInner}
                  </div>
                </div>
              );
            }

            return (
              <div
                key={entry.id}
                className="relative my-[5px] rounded-[var(--radius-xl)] bg-paper"
              >
                <div
                  data-testid={`deck-activity-${entry.id}`}
                  data-activity-tone="substantive"
                  data-activity-anchored="false"
                  className="ello-deck-activity-card ello-deck-activity-card-body flex min-w-0 flex-col gap-1.5 px-3.5 py-2.5"
                >
                  {bodyCardInner}
                </div>
              </div>
            );
          })}
        </div>
      </section>
    ) : null;

  return (
    <div
      ref={stageRef}
      data-bot-floor
      data-testid="deck-backdrop"
      style={botFloorStyle}
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
      className={cn(
        'ello-deck-stage bg-[color-mix(in_srgb,var(--floor)_74%,var(--overlay))]',
        stageContainerClass,
        className,
      )}
    >
      <div
        className={cn(
          'relative isolate w-full',
          hasRightPane ? 'max-w-[1120px]' : 'max-w-[560px]',
        )}
      >
        {/* 纸片叠影层：剩余 >= 2 件显示 1 层，>= 3 件显示 2 层；仅 1 件时完全不渲染。 */}
        {stackDepth >= 1 && (
          <div
            aria-hidden="true"
            data-testid="deck-stack-layer-1"
            className="pointer-events-none absolute inset-x-[18px] -bottom-[8px] -z-10 h-10 rounded-b-[var(--radius-deck)] border border-border bg-[color-mix(in_srgb,var(--paper)_82%,var(--floor))]"
          />
        )}
        {stackDepth >= 2 && (
          <div
            aria-hidden="true"
            data-testid="deck-stack-layer-2"
            className="pointer-events-none absolute inset-x-[36px] -bottom-[15px] -z-20 h-10 rounded-b-[var(--radius-deck)] border border-border bg-[color-mix(in_srgb,var(--paper)_66%,var(--floor))]"
          />
        )}

        <div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          tabIndex={-1}
          data-testid="deck-dialog"
          data-item-id={item.id}
          data-has-right-pane={hasRightPane ? 'true' : 'false'}
          data-stacked={isStackedLayout ? 'true' : 'false'}
          data-stack-depth={String(stackDepth)}
          data-esc-blurred={escBlurredNotice ? 'true' : 'false'}
          onKeyDown={handleDialogKeyDown}
          className={cn(
            'ello-deck-enter ello-deck-card-grid relative overflow-hidden rounded-[var(--radius-deck)] border border-border bg-paper text-foreground shadow-[var(--paper-lift),var(--shadow-lg)] outline-none',
            presentation === 'modal'
              ? 'h-[min(700px,calc(100dvh-56px))]'
              : 'h-[min(660px,calc(100dvh-48px))] max-h-full',
          )}
        >
          {/* 左栏：固定顶头（归属 Bot + 内联状态选择器 + 扁平标题 + 关联资源芯片） + 自然流滚动体 + 底部栏 */}
          <div
            data-testid="deck-left-pane"
            data-single-column={hasRightPane ? 'false' : 'true'}
            className="ello-deck-left-pane flex flex-col"
          >
            {/* 1. 固定顶头 */}
            <header className="flex shrink-0 flex-col gap-2 border-b border-border-subtle px-5 pt-4 pb-3">
              <div className="flex min-w-0 items-center gap-2">
                <BotAvatar
                  botId={item.bot.id}
                  avatar={item.bot.avatar}
                  name={botPureName}
                  size="xs"
                  className="size-5 rounded-[var(--radius-sm)]"
                />
                <span
                  data-testid="deck-bot-name"
                  className="min-w-0 truncate text-sm font-medium text-foreground"
                >
                  {botPureName}
                </span>

                {onOverflowAction && item.kind !== 'inbox_item' ? (
                  <DropdownMenu onOpenChange={setStatusMenuOpen}>
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        data-testid="deck-item-status"
                        aria-label={pick({
                          zh: `当前状态：${statusLabel}，点击更改状态`,
                          en: `Status: ${statusLabel}, click to change`,
                        })}
                        className={cn(
                          'ello-press-subtle inline-flex h-6 shrink-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-1.5 text-xs font-medium whitespace-nowrap transition-colors hover:bg-foreground/[0.06] focus-visible:outline-2 focus-visible:outline-ring',
                          statusTriggerTone,
                        )}
                      >
                        <DeckItemStatusIcon status={item.status} />
                        <span>{statusLabel}</span>
                        {item.status !== 'needs_you' && (
                          <ChevronDown
                            aria-hidden
                            className="size-3 shrink-0 text-muted-foreground"
                          />
                        )}
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent
                      align="start"
                      sideOffset={4}
                      data-testid="deck-status-menu-content"
                      className="z-[var(--z-overlay)] w-44"
                    >
                      {INLINE_STATUS_OPTIONS.map((statusOption) => {
                        const isCurrent = item.status === statusOption;
                        const label =
                          statusOption === 'done'
                            ? pick({ zh: '标记完成', en: 'Mark done' })
                            : statusOption === 'cancelled'
                              ? pick({ zh: '取消任务', en: 'Cancel task' })
                              : formatDeckStatusLabel(statusOption, locale);
                        return (
                          <DropdownMenuItem
                            key={statusOption}
                            data-testid={`deck-inline-status-${statusOption}`}
                            disabled={isCurrent}
                            onSelect={() => {
                              onOverflowAction({
                                type: 'set_status',
                                itemId: item.id,
                                status: statusOption,
                              });
                            }}
                          >
                            <DeckItemStatusIcon status={statusOption} />
                            <span className="flex-1 truncate">{label}</span>
                            {isCurrent && (
                              <Check
                                aria-hidden
                                className="size-3.5 shrink-0 text-foreground"
                              />
                            )}
                          </DropdownMenuItem>
                        );
                      })}
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : (
                  <span
                    data-testid="deck-item-status"
                    className={cn(
                      'inline-flex h-6 shrink-0 items-center gap-1.5 px-1 text-xs font-medium whitespace-nowrap',
                      statusTriggerTone,
                    )}
                  >
                    <DeckItemStatusIcon status={item.status} />
                    <span>{statusLabel}</span>
                  </span>
                )}

                {item.waitLabel && (
                  <span
                    data-testid="deck-wait-label"
                    className={cn(
                      'shrink-0 text-xs whitespace-nowrap tabular-nums',
                      item.status === 'needs_you'
                        ? 'text-warning'
                        : 'text-muted-foreground',
                    )}
                  >
                    {item.waitLabel}
                  </span>
                )}

                <div className="ml-auto flex shrink-0 items-center gap-1">
                  {showQueueCounter && (
                    <span
                      data-testid="deck-queue-counter"
                      className="inline-flex h-5 items-center rounded-[var(--radius-xs)] bg-paper-inset px-1.5 font-mono text-2xs font-medium text-muted-foreground tabular-nums"
                    >
                      {queueIndex} / {queueTotal}
                    </span>
                  )}
                  <DeckOverflowMenu
                    itemId={item.id}
                    internalRefId={item.internalRefId ?? item.id}
                    showWorkItemActions={item.kind !== 'inbox_item'}
                    currentStatus={item.status}
                    currentOwnerBotId={item.bot.id}
                    availableBots={availableBots}
                    onMenuOpenChange={setOverflowMenuOpen}
                    onAction={(action) => {
                      onOverflowAction?.(action);
                    }}
                    onRequestInlineAction={(mode) => {
                      setInlineOverflowMode(mode);
                    }}
                  />
                  {showCloseInLeftHeader && closeButtonNode}
                </div>
              </div>

              <h2
                id={titleId}
                data-testid="deck-item-title"
                className="text-lg leading-[1.35] font-semibold tracking-[-0.015em] [overflow-wrap:anywhere] break-words text-foreground"
              >
                <InlineCodeText text={item.title} codeSize="base" />
              </h2>

              {(item.lineageText ||
                (item.workItemTitle && item.workItemTitle !== item.title)) && (
                <div
                  data-testid="deck-lineage-row"
                  className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-muted-foreground"
                >
                  {item.lineageText ? <span>{item.lineageText}</span> : null}
                  {item.workItemTitle && item.workItemTitle !== item.title ? (
                    <>
                      {item.lineageText ? (
                        <span aria-hidden="true">·</span>
                      ) : null}
                      <span className="min-w-0 truncate">
                        {pick({ zh: '关联任务：', en: 'Task: ' })}
                        <span className="text-foreground">
                          {item.workItemTitle}
                        </span>
                      </span>
                    </>
                  ) : null}
                </div>
              )}

              {(hasAttachments || hasSwarmLinks) && (
                <DeckLinkChipsRow
                  attachments={item.attachments}
                  swarmLinks={item.swarmLinks}
                  onOpenAttachment={onOpenAttachment}
                  onOpenSwarmLink={onOpenSwarmLink}
                  onSelectItem={onSelectItem}
                  onPopoverOpenChange={setLinksPopoverOpen}
                />
              )}

              {/* 内联轻量原因输入 / 删除二次确认条（带复合 key 杜绝切模式串草稿） */}
              {inlineOverflowMode && (
                <div className="pt-1">
                  <DeckInlineOverflowPanel
                    key={`${item.id}:${inlineOverflowMode}`}
                    mode={inlineOverflowMode}
                    itemId={item.id}
                    itemTitle={item.title}
                    onConfirm={(action) => {
                      setInlineOverflowMode(null);
                      onOverflowAction?.(action);
                    }}
                    onCancel={() => {
                      setInlineOverflowMode(null);
                    }}
                  />
                </div>
              )}
            </header>

            {/* 2. 主滚动体：Needs You 态采用零空洞自然流（决策卡置顶、完成标准与动态紧随）；非待决态直接呈现完成标准与动态竖轨 */}
            <div className="ello-deck-left-scroll-shell relative flex min-h-0 flex-1 flex-col">
              <div
                ref={leftScrollBodyRef}
                data-testid="deck-left-scroll-body"
                data-has-bottom-overflow={
                  leftScrollHasBottomOverflow ? 'true' : 'false'
                }
                tabIndex={0}
                role="region"
                aria-label={pick({
                  zh: '任务详情与动态',
                  en: 'Task details and activity',
                })}
                onScroll={updateLeftScrollOverflow}
                className="ello-deck-left-scroll-body flex min-w-0 flex-col px-5 pt-3.5 pb-4 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
              >
                {isNonChoiceInboxCard && item.inboxItem ? (
                  <>
                    <div
                      ref={decisionZoneRef}
                      data-testid="deck-inbox-body-zone"
                      className="flex min-w-0 flex-col gap-3"
                    >
                      <DeckInboxBody
                        item={item}
                        inboxItem={item.inboxItem}
                        memoryEditing={memoryEditing}
                        memoryDraftBody={effectiveMemoryBody}
                        onMemoryEditingChange={
                          item.inboxItem.kind === 'memory_candidate'
                            ? handleMemoryEditingToggle
                            : undefined
                        }
                        onMemoryDraftBodyChange={setMemoryDraftBody}
                      />

                      {inboxErrorMessage ? (
                        <div
                          role="alert"
                          data-testid="deck-inbox-error"
                          className="flex min-w-0 items-center gap-2 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper-inset px-2.5 py-1.5 text-xs text-destructive"
                        >
                          <AlertCircle
                            aria-hidden
                            className="size-3.5 shrink-0"
                          />
                          <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                            {inboxErrorMessage}
                          </span>
                        </div>
                      ) : null}
                    </div>
                    {metadataDlNode}
                    {activityTimelineNode}
                  </>
                ) : showQuestionBlock && item.question ? (
                  <>
                    <div
                      ref={decisionZoneRef}
                      data-testid="deck-decision-zone"
                      data-conflict-resolved={
                        isConflictResolved ? 'true' : 'false'
                      }
                      className={cn(
                        'ello-deck-decision-zone flex min-w-0 flex-col gap-2.5 rounded-[var(--radius-xl)] border bg-paper px-3.5 pt-3 pb-3',
                        isConflictResolved
                          ? 'border-border'
                          : 'border-[color-mix(in_srgb,var(--warning-dot)_40%,var(--border))]',
                      )}
                    >
                      {(item.question.prompt.trim().length > 0 &&
                        item.question.prompt.trim() !== item.title.trim()) ||
                      item.question.description ? (
                        <div className="flex min-w-0 flex-col gap-1">
                          {item.question.prompt.trim().length > 0 &&
                          item.question.prompt.trim() !== item.title.trim() ? (
                            <div
                              data-testid="deck-question-prompt"
                              className="text-base leading-[1.4] font-semibold [overflow-wrap:anywhere] break-words text-foreground"
                            >
                              <InlineCodeText
                                text={item.question.prompt}
                                codeSize="sm"
                              />
                            </div>
                          ) : null}
                          {item.question.description && (
                            <p
                              data-testid="deck-question-description"
                              className="m-0 text-xs leading-[1.5] [overflow-wrap:anywhere] break-words text-muted-foreground"
                            >
                              <InlineCodeText
                                text={item.question.description}
                                codeSize="xs"
                              />
                            </p>
                          )}
                        </div>
                      ) : null}

                      <DecisionInputBlock
                        key={`${item.id}:${item.question.askId}`}
                        decisionId={`${item.id}:${item.question.askId}`}
                        surfaceVariant="deck"
                        hideSubmitButton
                        options={item.question.options}
                        multiSelect={item.question.multiSelect}
                        shortcutsEnabled={
                          item.question.shortcutsEnabled ?? true
                        }
                        mode={currentDraft.mode}
                        onModeChange={(nextMode) => {
                          updateCurrentDraft({ mode: nextMode });
                        }}
                        draftText={currentDraft.text}
                        onDraftTextChange={(nextText) => {
                          updateCurrentDraft({ text: nextText });
                        }}
                        selectedOptionIds={effectiveSelectedOptionIds}
                        onSelectedOptionIdsChange={(nextIds) => {
                          if (choiceAskScopeKey && nextIds.length === 0) {
                            setDismissedPreselectKeys((prev) => {
                              if (prev.has(choiceAskScopeKey)) return prev;
                              const next = new Set(prev);
                              next.add(choiceAskScopeKey);
                              return next;
                            });
                          }
                          updateCurrentDraft({ selectedOptionIds: nextIds });
                        }}
                        contextAttachments={item.question.contextAttachments}
                        draftAttachments={currentDraft.attachments}
                        onOpenAttachment={onOpenAttachment}
                        onAddDraftAttachment={
                          onAddDecisionAttachment
                            ? () => {
                                onAddDecisionAttachment(item.id);
                              }
                            : undefined
                        }
                        onAddFiles={
                          onAddDecisionFiles
                            ? (files) => {
                                onAddDecisionFiles(item.id, files);
                              }
                            : undefined
                        }
                        attachmentsUploading={decisionAttachmentsUploading}
                        attachmentError={decisionAttachmentError}
                        onDismissAttachmentError={
                          onDismissDecisionAttachmentError
                        }
                        onRemoveDraftAttachment={(attId) => {
                          updateCurrentDraft({
                            attachments: currentDraft.attachments.filter(
                              (att) => att.id !== attId,
                            ),
                          });
                        }}
                        notes={item.question.notes}
                        submitPhase={item.question.submitPhase}
                        errorMessage={item.question.errorMessage}
                        conflictResolution={item.question.conflictResolution}
                        onSubmit={handleDecisionSubmitWrapped}
                        onRetry={handleDecisionRetryWrapped}
                        autoFocusInput={
                          autoFocusOnOpen &&
                          (!item.question.options ||
                            item.question.options.length === 0) &&
                          item.question.submitPhase !== 'conflict'
                        }
                      />
                    </div>
                    {metadataDlNode}
                    {activityTimelineNode}
                  </>
                ) : (
                  <>
                    {metadataDlNode}
                    {activityTimelineNode}
                  </>
                )}
              </div>

              {leftScrollHasBottomOverflow && (
                <div
                  aria-hidden="true"
                  data-testid="deck-left-scroll-fade"
                  className="ello-deck-scroll-fade pointer-events-none absolute inset-x-0 bottom-0 h-[18px]"
                />
              )}
            </div>

            {/* 3. 左栏 Sticky 底栏：全部 6 类阻塞卡统一将主/次拍板钮锚定于右下角，与左下角「先看下一件」同行对齐 */}
            {showBottomBar && (
              <div
                data-testid="deck-left-pinned-bottom"
                className={cn(
                  'ello-deck-left-pinned-bottom flex min-w-0 flex-col border-t border-border-subtle bg-paper px-5',
                  showFollowUpComposer ? 'pt-2.5 pb-3' : 'py-2.5',
                )}
              >
                {answered && resolvedReceiptText && !showFollowUpComposer ? (
                  <div
                    data-testid="deck-answered-receipt"
                    className="ello-enter-morph mb-2 flex min-w-0 items-center gap-2 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper-inset px-3 py-2 text-xs text-muted-foreground"
                  >
                    <Check
                      aria-hidden
                      className="size-3.5 shrink-0 text-success"
                      strokeWidth={2.4}
                    />
                    <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                      {pick({ zh: '已处理', en: 'Resolved' })} →{' '}
                      <strong className="font-medium text-foreground">
                        {resolvedReceiptText}
                      </strong>
                    </span>
                  </div>
                ) : null}

                {showFollowUpComposer && (
                  <div
                    data-testid="deck-followup-zone"
                    className="flex min-w-0 flex-col gap-2"
                  >
                    {answered && item.question?.resolvedAnswer && (
                      <div
                        data-testid="deck-answered-receipt"
                        className="ello-enter-morph flex min-w-0 items-center gap-2 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper-inset px-3 py-2 text-xs text-muted-foreground"
                      >
                        <Check
                          aria-hidden
                          className="size-3.5 shrink-0 text-success"
                          strokeWidth={2.4}
                        />
                        <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                          {pick({ zh: '已答复', en: 'Answered' })} →{' '}
                          <strong className="font-medium text-foreground">
                            {item.question.resolvedAnswer}
                          </strong>
                        </span>
                      </div>
                    )}

                    {currentFollowUpError && (
                      <div
                        role="alert"
                        data-testid="deck-followup-error"
                        className="flex min-w-0 items-center gap-2 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper-inset px-2.5 py-1.5 text-xs"
                      >
                        <AlertCircle
                          aria-hidden
                          className="size-3.5 shrink-0 text-destructive"
                        />
                        <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words text-destructive">
                          {currentFollowUpError}
                        </span>
                        <button
                          type="button"
                          disabled={currentFollowUpSubmitting}
                          data-testid="deck-followup-retry-btn"
                          onClick={() => {
                            void handleFollowUpSubmitInternal();
                          }}
                          className="ello-press inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2 text-2xs font-medium text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <RotateCcw aria-hidden className="size-3 shrink-0" />
                          <span>{pick({ zh: '重试', en: 'Retry' })}</span>
                        </button>
                      </div>
                    )}

                    <div
                      data-testid="deck-followup-dropzone"
                      data-drag-over={followUpDragOver ? 'true' : undefined}
                      onDragEnter={(event: ReactDragEvent<HTMLDivElement>) => {
                        if (
                          !onAddFollowUpFiles ||
                          currentFollowUpSubmitting ||
                          followUpAttachmentsUploading ||
                          !hasTransferFiles(event.dataTransfer)
                        ) {
                          return;
                        }
                        event.preventDefault();
                        followUpDragDepthRef.current += 1;
                        setFollowUpDragOver(true);
                      }}
                      onDragOver={(event: ReactDragEvent<HTMLDivElement>) => {
                        if (
                          !onAddFollowUpFiles ||
                          currentFollowUpSubmitting ||
                          followUpAttachmentsUploading ||
                          !hasTransferFiles(event.dataTransfer)
                        ) {
                          return;
                        }
                        event.preventDefault();
                        event.dataTransfer.dropEffect = 'copy';
                        if (!followUpDragOver) setFollowUpDragOver(true);
                      }}
                      onDragLeave={() => {
                        if (!onAddFollowUpFiles) return;
                        followUpDragDepthRef.current = Math.max(
                          0,
                          followUpDragDepthRef.current - 1,
                        );
                        if (followUpDragDepthRef.current === 0) {
                          setFollowUpDragOver(false);
                        }
                      }}
                      onDrop={(event: ReactDragEvent<HTMLDivElement>) => {
                        followUpDragDepthRef.current = 0;
                        setFollowUpDragOver(false);
                        if (
                          !onAddFollowUpFiles ||
                          currentFollowUpSubmitting ||
                          followUpAttachmentsUploading
                        ) {
                          return;
                        }
                        const files = extractClipboardFiles(event.dataTransfer);
                        if (files.length === 0) return;
                        event.preventDefault();
                        onAddFollowUpFiles(item.id, files);
                      }}
                      className={cn(
                        'flex min-w-0 flex-col gap-1.5 rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper-inset px-2.5 py-2',
                        followUpDragOver && 'ring-1 ring-ring',
                      )}
                    >
                      {currentDraft.followUpAttachments.length > 0 && (
                        <div
                          data-testid="deck-followup-attachments"
                          className="flex flex-wrap items-center gap-1.5"
                        >
                          {currentDraft.followUpAttachments.map((att) => (
                            <span
                              key={att.id}
                              className="ello-enter-chip inline-flex h-[22px] max-w-full items-center gap-1 rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper pr-1 pl-1.5 text-2xs text-foreground"
                            >
                              <FileText
                                aria-hidden
                                className="size-3 shrink-0"
                              />
                              <span className="max-w-[160px] truncate">
                                {att.name}
                              </span>
                              <button
                                type="button"
                                aria-label={pick({
                                  zh: `移除附件 ${att.name}`,
                                  en: `Remove attachment ${att.name}`,
                                })}
                                onClick={() => {
                                  updateCurrentDraft({
                                    followUpAttachments:
                                      currentDraft.followUpAttachments.filter(
                                        (entry) => entry.id !== att.id,
                                      ),
                                  });
                                }}
                                className="inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground hover:bg-foreground/[0.08] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <X aria-hidden className="size-2.5" />
                              </button>
                            </span>
                          ))}
                        </div>
                      )}

                      <div className="flex min-w-0 items-center gap-1.5">
                        <input
                          type="text"
                          value={currentDraft.followUpText}
                          disabled={currentFollowUpSubmitting}
                          data-testid="deck-followup-input"
                          aria-label={pick({
                            zh: `给 ${botPureName} 补充一句或给出下一步指令`,
                            en: `Follow up with ${botPureName}`,
                          })}
                          placeholder={pick({
                            zh: `给 ${botPureName} 补充一句或给出下一步指令…`,
                            en: `Message ${botPureName} or give next steps…`,
                          })}
                          onChange={(event) => {
                            updateCurrentDraft({
                              followUpText: event.target.value,
                            });
                          }}
                          onKeyDown={handleFollowUpKeyDown}
                          onPaste={(
                            event: ReactClipboardEvent<HTMLInputElement>,
                          ) => {
                            if (
                              !onAddFollowUpFiles ||
                              currentFollowUpSubmitting ||
                              followUpAttachmentsUploading
                            ) {
                              return;
                            }
                            const files = extractClipboardFiles(
                              event.clipboardData,
                            );
                            if (files.length === 0) return;
                            event.preventDefault();
                            onAddFollowUpFiles(item.id, files);
                          }}
                          className="min-w-0 flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:opacity-60"
                        />

                        <button
                          type="button"
                          aria-pressed={followUpWakeBot}
                          data-testid="deck-followup-wake-toggle"
                          title={
                            followUpWakeBot
                              ? pick({
                                  zh: '发送后唤醒 Bot 继续推进',
                                  en: 'Wake Bot on send',
                                })
                              : pick({
                                  zh: '仅记录留言，不唤醒 Bot',
                                  en: 'Log only, do not wake Bot',
                                })
                          }
                          onClick={() => {
                            setFollowUpWakeBot((prev) => !prev);
                          }}
                          className={cn(
                            'ello-press-subtle inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] border px-1.5 text-2xs font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                            followUpWakeBot
                              ? 'border-[var(--deck-inset-border)] bg-paper text-foreground'
                              : 'border-transparent bg-transparent text-muted-foreground hover:text-foreground',
                          )}
                        >
                          {followUpWakeBot ? (
                            <Bell aria-hidden className="size-3 shrink-0" />
                          ) : (
                            <BellOff aria-hidden className="size-3 shrink-0" />
                          )}
                          <span>
                            {followUpWakeBot
                              ? pick({ zh: '唤醒', en: 'Wake' })
                              : pick({ zh: '静默', en: 'Quiet' })}
                          </span>
                        </button>

                        {onAddFollowUpAttachment && (
                          <button
                            type="button"
                            disabled={
                              currentFollowUpSubmitting ||
                              followUpAttachmentsUploading
                            }
                            data-testid="deck-followup-add-attachment-btn"
                            aria-label={pick({
                              zh: '添加附件',
                              en: 'Add attachment',
                            })}
                            onClick={() => {
                              onAddFollowUpAttachment(item.id);
                            }}
                            className="ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-paper hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-45"
                          >
                            <Paperclip aria-hidden className="size-3.5" />
                          </button>
                        )}

                        <button
                          type="button"
                          disabled={!canSendFollowUp}
                          data-testid="deck-followup-submit-btn"
                          aria-label={pick({ zh: '发送', en: 'Send' })}
                          onClick={() => {
                            void handleFollowUpSubmitInternal();
                          }}
                          className={cn(
                            'ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed',
                            canSendFollowUp
                              ? 'bg-primary text-primary-foreground hover:opacity-90'
                              : 'bg-paper text-muted-foreground opacity-65',
                          )}
                        >
                          {currentFollowUpSubmitting ? (
                            <Loader2
                              aria-hidden
                              className="size-3.5 animate-spin"
                            />
                          ) : (
                            <ArrowUp
                              aria-hidden
                              className="size-3.5"
                              strokeWidth={2.2}
                            />
                          )}
                        </button>
                      </div>
                    </div>
                  </div>
                )}

                {hasFooterContent && (
                  <footer
                    data-testid="deck-footer"
                    className={cn(
                      'flex min-w-0 shrink-0 flex-col gap-1.5',
                      showFollowUpComposer && 'mt-2.5',
                    )}
                  >
                    {isResolved ? (
                      nextItemPreview ? (
                        <button
                          ref={nextActionButtonRef}
                          type="button"
                          data-testid="deck-next-primary-btn"
                          onClick={() => {
                            if (onNextItem) {
                              onNextItem();
                            } else {
                              onSelectItem?.(nextItemPreview.id);
                            }
                          }}
                          className="ello-press inline-flex h-[38px] w-full min-w-0 cursor-pointer items-center justify-center gap-2 rounded-[var(--radius-lg)] bg-primary px-3.5 text-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span className="min-w-0 truncate">
                            {pick({
                              zh: `下一件：${nextItemPreview.title}`,
                              en: `Next: ${nextItemPreview.title}`,
                            })}
                          </span>
                          <ArrowRight
                            aria-hidden
                            className="size-3.5 shrink-0"
                          />
                        </button>
                      ) : (
                        <div
                          data-testid="deck-all-caught-up-bar"
                          className="ello-enter-morph flex items-center justify-between gap-3 rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper-inset px-3.5 py-2"
                        >
                          <span className="inline-flex items-center gap-1.5 text-sm font-medium text-foreground">
                            <Check
                              aria-hidden
                              className="size-4 shrink-0 text-success"
                              strokeWidth={2.4}
                            />
                            <span>
                              {pick({ zh: '都处理完了', en: 'All caught up' })}
                            </span>
                          </span>
                          <button
                            ref={nextActionButtonRef}
                            type="button"
                            data-testid="deck-done-close-btn"
                            onClick={onClose}
                            className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-[var(--radius-sm)] bg-primary px-3 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            {pick({ zh: '关闭', en: 'Close' })}
                          </button>
                        </div>
                      )
                    ) : isNonChoiceInboxCard && nonChoiceFooterSpec ? (
                      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
                        {remainingCount > 0 ? (
                          <button
                            type="button"
                            data-testid="deck-skip-next-btn"
                            onClick={() => {
                              if (onNextItem) {
                                onNextItem();
                              } else if (nextItemPreview) {
                                onSelectItem?.(nextItemPreview.id);
                              }
                            }}
                            className="ello-press-subtle inline-flex h-8 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-md)] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <span>
                              {pick({
                                zh: `先看下一件（还有 ${remainingCount} 件）`,
                                en: `Next (${remainingCount} left)`,
                              })}
                            </span>
                            <ArrowRight
                              aria-hidden
                              className="size-3 shrink-0"
                            />
                          </button>
                        ) : (
                          <span />
                        )}

                        <div className="ml-auto flex shrink-0 items-center gap-2">
                          <button
                            type="button"
                            disabled={inboxResolving}
                            data-testid="deck-secondary-cta"
                            onClick={() => {
                              handleTriggerInboxDecision(
                                nonChoiceFooterSpec.secondaryDecision,
                              );
                            }}
                            className={cn(
                              'ello-press inline-flex h-8 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-md)] border border-border bg-paper px-3 text-xs font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45',
                              nonChoiceFooterSpec.secondaryDanger
                                ? 'text-destructive hover:bg-destructive/10'
                                : 'text-foreground hover:bg-paper-inset',
                            )}
                          >
                            {nonChoiceFooterSpec.secondaryLabel}
                          </button>
                          <button
                            type="button"
                            disabled={inboxResolving || isMemoryDraftBlank}
                            data-testid="deck-primary-cta"
                            onClick={() => {
                              handleTriggerInboxDecision(
                                nonChoiceFooterSpec.primaryDecision,
                              );
                            }}
                            className="ello-press inline-flex h-8 shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-3.5 text-xs font-medium whitespace-nowrap text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45"
                          >
                            {inboxResolving ? (
                              <Loader2
                                aria-hidden
                                className="size-3.5 shrink-0 animate-spin"
                              />
                            ) : null}
                            <span>{nonChoiceFooterSpec.primaryLabel}</span>
                          </button>
                        </div>
                      </div>
                    ) : showChoicePrimaryFooter && item.question ? (
                      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
                        {remainingCount > 0 ? (
                          <button
                            type="button"
                            data-testid="deck-skip-next-btn"
                            onClick={() => {
                              if (onNextItem) {
                                onNextItem();
                              } else if (nextItemPreview) {
                                onSelectItem?.(nextItemPreview.id);
                              }
                            }}
                            className="ello-press-subtle inline-flex h-8 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-md)] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <span>
                              {pick({
                                zh: `先看下一件（还有 ${remainingCount} 件）`,
                                en: `Next (${remainingCount} left)`,
                              })}
                            </span>
                            <ArrowRight
                              aria-hidden
                              className="size-3 shrink-0"
                            />
                          </button>
                        ) : (
                          <span />
                        )}

                        <button
                          type="button"
                          disabled={!choiceCanSubmit || choiceBusy}
                          data-testid="deck-primary-cta"
                          data-choice-mode={currentDraft.mode}
                          onClick={handleTriggerChoicePrimary}
                          className={cn(
                            'ello-press ml-auto inline-flex h-8 shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-[var(--radius-md)] px-3.5 text-xs font-medium whitespace-nowrap transition-opacity focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45',
                            currentDraft.mode === 'note'
                              ? 'border border-border bg-paper text-foreground hover:bg-paper-inset'
                              : 'bg-primary text-primary-foreground hover:opacity-90',
                          )}
                        >
                          {item.question.submitPhase === 'submitting' ? (
                            <Loader2
                              aria-hidden
                              className="size-3.5 shrink-0 animate-spin"
                            />
                          ) : null}
                          <span>
                            {currentDraft.mode === 'note'
                              ? pick({ zh: '添加补充 ↵', en: 'Add note ↵' })
                              : item.question.multiSelect
                                ? currentDraft.selectedOptionIds.length > 0
                                  ? pick({
                                      zh: `确认选择 (${currentDraft.selectedOptionIds.length}) ↵`,
                                      en: `Confirm (${currentDraft.selectedOptionIds.length}) ↵`,
                                    })
                                  : pick({
                                      zh: '确认选择 ↵',
                                      en: 'Confirm ↵',
                                    })
                                : pick({ zh: '确认提交 ↵', en: 'Submit ↵' })}
                          </span>
                        </button>
                      </div>
                    ) : remainingCount > 0 ? (
                      <button
                        type="button"
                        data-testid="deck-skip-next-btn"
                        onClick={() => {
                          if (onNextItem) {
                            onNextItem();
                          } else if (nextItemPreview) {
                            onSelectItem?.(nextItemPreview.id);
                          }
                        }}
                        className="ello-press-subtle inline-flex h-8 w-full cursor-pointer items-center justify-center rounded-[var(--radius-md)] text-xs font-medium text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        {pick({
                          zh: `先看下一件（还有 ${remainingCount} 件）`,
                          en: `Next (${remainingCount} left)`,
                        })}
                      </button>
                    ) : null}
                  </footer>
                )}
              </div>
            )}
          </div>

          {/* 右栏：纯净关联原话（`no_session` 时隐藏并将左栏居中；桌面双栏承载 0px 居中关闭按钮） */}
          {hasRightPane && item.sourceExcerpt && (
            <DeckReadonlyTranscript
              excerpt={item.sourceExcerpt}
              activeAnchor={
                highlightState?.anchor ?? item.sourceExcerpt.anchor ?? null
              }
              highlightNonce={highlightState?.nonce ?? 0}
              headerCloseSlot={
                showCloseInLeftHeader ? undefined : closeButtonNode
              }
              onJumpToSource={onJumpToSource}
              onFocusDecisionCard={
                showQuestionBlock ? handleFocusDecisionCard : undefined
              }
              onLoadEarlier={onLoadEarlierTranscript}
              onLoadLater={onLoadLaterTranscript}
              onOpenAttachment={onOpenAttachment}
            />
          )}
        </div>
      </div>
    </div>
  );
}
