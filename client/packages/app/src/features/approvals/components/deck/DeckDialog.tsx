import {
  AlertCircle,
  ArrowLeft,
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

import {
  isEditableKeyboardTarget,
  type DecisionAttachment,
  type DecisionSubmitPayload,
} from '../decision/decision-types';
import { DecisionInputBlock } from '../decision/DecisionInputBlock';

import {
  clearDeckDraft,
  DEFAULT_VISIBLE_ACTIVITY_COUNT,
  formatDeckStatusLabel,
  getDeckStackDepth,
  hasUnsavedDeckDraft,
  isImeComposingEvent,
  makeDeckDraftKey,
  readDeckDraft,
  sliceDeckActivities,
  stripLeadingAtPrefix,
  writeDeckDraft,
  type DeckActivityEntry,
  type DeckAncestorRef,
  type DeckAttachment,
  type DeckBotRef,
  type DeckDraftRecord,
  type DeckItem,
  type DeckItemStatus,
  type DeckOverflowAction,
  type DeckSourceAnchor,
  type DeckSwarmLink,
} from './deck-types';
import { DeckItemStatusIcon } from './DeckItemStatusIcon';
import {
  DeckInlineOverflowPanel,
  DeckOverflowMenu,
  type DeckInlineOverflowMode,
} from './DeckOverflowMenu';
import { DeckReadonlyTranscript } from './DeckReadonlyTranscript';
import './deck.css';

import { BotAvatar, getAvatarHueSync } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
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

function getStatusVisuals(status: DeckItemStatus): {
  dotClass: string;
  textClass: string;
} {
  switch (status) {
    case 'needs_you':
      return { dotClass: 'bg-warning-dot', textClass: 'text-warning' };
    case 'in_progress':
      return { dotClass: 'bg-running', textClass: 'text-running' };
    case 'waiting':
      return {
        dotClass: 'bg-muted-foreground',
        textClass: 'text-muted-foreground',
      };
    case 'done':
      return { dotClass: 'bg-success', textClass: 'text-success' };
    case 'cancelled':
      return {
        dotClass: 'bg-muted-foreground/60',
        textClass: 'text-muted-foreground',
      };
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

function ActivityLeadingGlyph({ entry }: { entry: DeckActivityEntry }) {
  if (entry.authorKind === 'bot') {
    return (
      <BotAvatar
        botId={entry.authorBotId}
        avatar={entry.authorAvatar}
        name={stripLeadingAtPrefix(entry.authorName)}
        size="2xs"
        className="mt-0.5"
      />
    );
  }
  if (entry.authorKind === 'user') {
    return (
      <span
        aria-hidden
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper-inset text-foreground"
      >
        <User className="size-2.5" strokeWidth={2.2} />
      </span>
    );
  }
  if (entry.kind === 'watch_pr') {
    return (
      <span
        aria-hidden
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[var(--radius-xs)] bg-paper-inset text-muted-foreground"
      >
        <GitPullRequest className="size-2.5" />
      </span>
    );
  }
  if (entry.kind === 'swarm') {
    return (
      <span
        aria-hidden
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[var(--radius-xs)] bg-paper-inset text-muted-foreground"
      >
        <GitFork className="size-2.5" />
      </span>
    );
  }
  return (
    <span
      aria-hidden
      className="mt-[7px] ml-1 inline-block size-1.5 shrink-0 rounded-full bg-muted-foreground/70"
    />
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
  /** 点击子任务、依赖项、Swarm 关联或指定任务切卡。 */
  onSelectItem?: (itemId: string) => void;
  /** 按根任务 → 直接父任务顺序排列的祖先链（即使冷打开子任务也展示顶部父级返回面包屑）。 */
  ancestors?: readonly DeckAncestorRef[];
  /** 当前导航栈栈顶可返回的上一项（下钻子任务或依赖项后用于一步回退）。 */
  backTarget?: DeckAncestorRef | null;
  /** 点击返回上一项回调（优先弹出导航栈，不关闭一叠）。 */
  onGoBack?: () => void;
  /** 点击顶部祖先面包屑跳转到指定父/祖父任务。 */
  onSelectAncestor?: (ancestorId: string) => void;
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
  ancestors = [],
  backTarget = null,
  onGoBack,
  onSelectAncestor,
  onNextItem,
  onDecisionSubmit,
  onDecisionRetry,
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
  const { locale, pick, t } = useI18n();
  const titleId = useId();
  const stageRef = useRef<HTMLDivElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const leftScrollBodyRef = useRef<HTMLDivElement>(null);
  const pinnedInnerScrollRef = useRef<HTMLDivElement>(null);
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
  const [inlineOverflowMode, setInlineOverflowMode] =
    useState<DeckInlineOverflowMode | null>(null);
  const [highlightState, setHighlightState] = useState<{
    anchor: DeckSourceAnchor;
    nonce: number;
  } | null>(null);
  const [escBlurredNotice, setEscBlurredNotice] = useState(false);
  const [activitiesExpanded, setActivitiesExpanded] = useState(false);
  const [leftScrollHasBottomOverflow, setLeftScrollHasBottomOverflow] =
    useState(false);
  const [followUpWakeBot, setFollowUpWakeBot] = useState(true);
  const [followUpSubmittingByItem, setFollowUpSubmittingByItem] = useState<
    Record<string, boolean>
  >({});
  const [followUpErrorByItem, setFollowUpErrorByItem] = useState<
    Record<string, string | null>
  >({});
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
    setInlineOverflowMode(null);
    setHighlightState(null);
    setEscBlurredNotice(false);
    if (resetActivityCollapse) {
      setActivitiesExpanded(false);
      followUpDragDepthRef.current = 0;
      setFollowUpDragOver(false);
    }
  }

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

  // 切卡或重新打开时同步复位左栏滚区与底部决策滚区的 scrollTop，防止上一张卡滚动位置串台。
  useLayoutEffect(() => {
    if (!open) return;
    if (leftScrollBodyRef.current) {
      leftScrollBodyRef.current.scrollTop = 0;
    }
    if (pinnedInnerScrollRef.current) {
      pinnedInnerScrollRef.current.scrollTop = 0;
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
      overflowMenuOpen ||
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
    autoFocusOnOpen,
    currentItemId,
    inlineOverflowMode,
    isResolved,
    open,
    overflowMenuOpen,
  ]);

  // 严格分级 `Esc` 退让与 `Tab` 兜底：
  // 处于 `[inert]` / 隐藏保活容器或被更高层可见前景模态遮挡时完全放行，不误关、不抢焦。
  useEffect(() => {
    if (!open) return;
    const handleWindowKeyDown = (event: KeyboardEvent) => {
      const container = dialogRef.current;
      if (
        !container ||
        isElementHiddenOrInert(container) ||
        isDialogObscuredByForegroundModal(container)
      ) {
        return;
      }

      if (event.key === 'Escape') {
        if (
          event.defaultPrevented ||
          isImeComposingEvent(event) ||
          event.repeat
        ) {
          return;
        }

        if (overflowMenuOpen || hasVisibleRadixPopper()) {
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

      if (event.key === 'Tab' && presentation === 'modal') {
        if (overflowMenuOpen || hasVisibleRadixPopper()) return;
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
    };

    window.addEventListener('keydown', handleWindowKeyDown);
    return () => {
      window.removeEventListener('keydown', handleWindowKeyDown);
    };
  }, [
    currentDraft,
    inlineOverflowMode,
    onClose,
    open,
    overflowMenuOpen,
    presentation,
  ]);

  const handleDialogKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'Tab') return;
    const container = dialogRef.current;
    if (
      !container ||
      overflowMenuOpen ||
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
  const statusVisuals = getStatusVisuals(item.status);
  const showQuestionBlock =
    Boolean(item.question) &&
    (isConflictResolved || (item.status === 'needs_you' && !answered));
  const remainingCount = remainingNeedsYouCount ?? 0;
  const hasSubtasks = Boolean(item.subtasks && item.subtasks.length > 0);
  const hasDependencies = Boolean(
    item.dependencies && item.dependencies.length > 0,
  );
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
  const hasFooterContent = isResolved || remainingCount > 0;
  const canSendFollowUp =
    (currentDraft.followUpText.trim().length > 0 ||
      currentDraft.followUpAttachments.length > 0) &&
    !currentFollowUpSubmitting &&
    !followUpAttachmentsUploading;

  const showQueueCounter =
    queueIndex !== undefined &&
    queueTotal !== undefined &&
    queueIndex > 0 &&
    queueTotal > 0;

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
          hasRightPane ? 'max-w-[1080px]' : 'max-w-[560px]',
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
              ? 'h-[min(680px,calc(100dvh-56px))]'
              : 'h-[min(640px,calc(100dvh-48px))] max-h-full',
          )}
        >
          {/* 左栏：固定顶头 + 上方独立滚动区（标题/子任务/芯片/可折叠经过） + 底部固定贴底区（决策/续说与队列导航） */}
          <div
            data-testid="deck-left-pane"
            data-single-column={hasRightPane ? 'false' : 'true'}
            className="ello-deck-left-pane flex flex-col"
          >
            {/* 1. 顶部固定头：Bot 头像 + 纯名 + 状态 + 等待时长 + 队列计数 + `⋯` 菜单（单栏/窄屏含 0px 对齐 `×`） */}
            <div className="shrink-0 px-5 pt-3.5 pb-1.5">
              <header className="flex min-w-0 items-center gap-2">
                <BotAvatar
                  botId={item.bot.id}
                  avatar={item.bot.avatar}
                  name={botPureName}
                  size="sm"
                />
                <span
                  data-testid="deck-bot-name"
                  className="min-w-0 truncate text-sm font-medium text-foreground"
                >
                  {botPureName}
                </span>
                <span
                  data-testid="deck-item-status"
                  className={cn(
                    'inline-flex shrink-0 items-center gap-1.5 text-xs font-medium whitespace-nowrap',
                    statusVisuals.textClass,
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(
                      'size-[7px] shrink-0 rounded-full',
                      statusVisuals.dotClass,
                    )}
                  />
                  <span>{statusLabel}</span>
                </span>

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
              </header>

              {/* 内联轻量原因输入 / 删除二次确认条（带复合 key 杜绝切模式串草稿） */}
              {inlineOverflowMode && (
                <div className="mt-3">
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
            </div>

            {/* 2. 上方独立滚动区：任务标题、完成标准、子任务/依赖、资源芯片与可折叠「经过」时间线（下方可滚时叠加柔和羽化遮罩） */}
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
                  zh: '任务详情与经过',
                  en: 'Task details and updates',
                })}
                onScroll={updateLeftScrollOverflow}
                className="ello-deck-left-scroll-body flex min-w-0 flex-col px-5 pt-1 pb-4 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
              >
                {/* 顶部单行父任务返回面包屑 / 下钻返回条 */}
                {(ancestors.length > 0 || backTarget) &&
                  (() => {
                    const directParent =
                      ancestors.length > 0
                        ? (ancestors[ancestors.length - 1] ?? null)
                        : null;
                    const backMatchesDirectParent = Boolean(
                      backTarget &&
                      directParent &&
                      backTarget.id === directParent.id,
                    );
                    const handleJumpToAncestor = (ancestorId: string) => {
                      if (
                        backTarget &&
                        backTarget.id === ancestorId &&
                        onGoBack
                      ) {
                        onGoBack();
                        return;
                      }
                      if (onSelectAncestor) {
                        onSelectAncestor(ancestorId);
                        return;
                      }
                      onSelectItem?.(ancestorId);
                    };

                    return (
                      <nav
                        aria-label={t('deck.parentBreadcrumb')}
                        data-testid="deck-parent-breadcrumb"
                        className="mb-1 flex min-w-0 items-center gap-1 text-xs text-muted-foreground"
                      >
                        {ancestors.length === 1 &&
                        directParent &&
                        (!backTarget || backMatchesDirectParent) ? (
                          <button
                            type="button"
                            data-testid="deck-back-btn"
                            data-ancestor-id={directParent.id}
                            title={directParent.title}
                            onClick={() => {
                              handleJumpToAncestor(directParent.id);
                            }}
                            className="ello-press-subtle -ml-1 inline-flex h-6 max-w-full min-w-0 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] px-1 text-left transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <ArrowLeft
                              aria-hidden
                              className="size-3 shrink-0"
                            />
                            <span className="truncate">
                              {directParent.title}
                            </span>
                          </button>
                        ) : (
                          <>
                            {backTarget ? (
                              <button
                                type="button"
                                data-testid="deck-back-btn"
                                title={t('deck.backToItem', {
                                  title: backTarget.title,
                                })}
                                aria-label={
                                  backMatchesDirectParent
                                    ? t('deck.backToItem', {
                                        title: backTarget.title,
                                      })
                                    : undefined
                                }
                                onClick={() => {
                                  onGoBack?.();
                                }}
                                className="ello-press-subtle -ml-1 inline-flex h-6 max-w-[160px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] px-1 text-left transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <ArrowLeft
                                  aria-hidden
                                  className="size-3 shrink-0"
                                />
                                {!backMatchesDirectParent && (
                                  <span className="truncate">
                                    {backTarget.title}
                                  </span>
                                )}
                              </button>
                            ) : directParent ? (
                              <button
                                type="button"
                                data-testid="deck-back-btn"
                                aria-label={t('deck.backToItem', {
                                  title: directParent.title,
                                })}
                                onClick={() => {
                                  handleJumpToAncestor(directParent.id);
                                }}
                                className="ello-press-subtle -ml-1 inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <ArrowLeft
                                  aria-hidden
                                  className="size-3 shrink-0"
                                />
                              </button>
                            ) : null}

                            {backTarget &&
                              !backMatchesDirectParent &&
                              ancestors.length > 0 && (
                                <span
                                  aria-hidden
                                  className="shrink-0 opacity-50"
                                >
                                  ·
                                </span>
                              )}

                            {ancestors.map((ancestor, idx) => (
                              <span
                                key={ancestor.id}
                                className="inline-flex min-w-0 items-center gap-1"
                              >
                                {idx > 0 && (
                                  <ChevronRight
                                    aria-hidden
                                    className="size-3 shrink-0 opacity-60"
                                  />
                                )}
                                <button
                                  type="button"
                                  data-testid={`deck-ancestor-${ancestor.id}`}
                                  title={ancestor.title}
                                  onClick={() => {
                                    handleJumpToAncestor(ancestor.id);
                                  }}
                                  className="ello-press-subtle inline-flex h-6 max-w-[180px] min-w-0 cursor-pointer items-center rounded-[var(--radius-xs)] px-1 text-left transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                                >
                                  <span className="truncate">
                                    {ancestor.title}
                                  </span>
                                </button>
                              </span>
                            ))}
                          </>
                        )}
                      </nav>
                    );
                  })()}

                {/* 任务标题 + 可选完成标准 */}
                <div className="flex min-w-0 flex-col gap-0.5">
                  <h2
                    id={titleId}
                    data-testid="deck-item-title"
                    className="text-base leading-[1.35] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-foreground"
                  >
                    {item.title}
                  </h2>
                  {item.doneMeans && (
                    <p
                      data-testid="deck-done-means"
                      className="text-xs leading-[1.45] [overflow-wrap:anywhere] break-words text-muted-foreground"
                    >
                      {item.doneMeans}
                    </p>
                  )}
                </div>

                {/* 3. 子任务与依赖清单（位于「经过」上方，点击无缝切卡） */}
                {(hasSubtasks || hasDependencies) && (
                  <div
                    data-testid="deck-relations-section"
                    className="mt-2.5 flex min-w-0 flex-col gap-1.5 border-t border-border-subtle pt-2.5"
                  >
                    {hasSubtasks && item.subtasks && (
                      <div className="flex min-w-0 flex-col gap-0.5">
                        <div className="text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '子任务', en: 'Subtasks' })}
                        </div>
                        <div className="flex min-w-0 flex-col gap-0.5">
                          {item.subtasks.map((sub) => {
                            const targetId = sub.targetItemId ?? sub.id;
                            const ownerPure = sub.ownerBotName
                              ? stripLeadingAtPrefix(sub.ownerBotName)
                              : null;
                            return (
                              <button
                                key={sub.id}
                                type="button"
                                data-testid={`deck-subtask-${sub.id}`}
                                onClick={() => {
                                  onSelectItem?.(targetId);
                                }}
                                className="ello-press-subtle flex min-h-[26px] w-full min-w-0 cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-1.5 py-0.5 text-left text-xs text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <DeckItemStatusIcon status={sub.status} />
                                <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                                  {sub.title}
                                </span>
                                {ownerPure && (
                                  <span className="shrink-0 text-2xs text-muted-foreground">
                                    {ownerPure}
                                  </span>
                                )}
                                <ChevronRight
                                  aria-hidden
                                  className="size-3 shrink-0 text-muted-foreground"
                                />
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    )}

                    {hasDependencies && item.dependencies && (
                      <div className="flex min-w-0 flex-col gap-0.5">
                        <div className="text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '依赖', en: 'Dependencies' })}
                        </div>
                        <div className="flex min-w-0 flex-col gap-0.5">
                          {item.dependencies.map((dep) => {
                            const targetId = dep.targetItemId ?? dep.id;
                            const relationLabel =
                              dep.relation === 'blocked_by'
                                ? pick({ zh: '等待前置', en: 'Blocked by' })
                                : pick({ zh: '阻塞后续', en: 'Blocks' });
                            return (
                              <button
                                key={dep.id}
                                type="button"
                                data-testid={`deck-dependency-${dep.id}`}
                                onClick={() => {
                                  onSelectItem?.(targetId);
                                }}
                                className="ello-press-subtle flex min-h-[26px] w-full min-w-0 cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-1.5 py-0.5 text-left text-xs text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <DeckItemStatusIcon status={dep.status} />
                                <span className="shrink-0 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-0.5 text-2xs font-medium text-muted-foreground">
                                  {relationLabel}
                                </span>
                                <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                                  {dep.title}
                                </span>
                                <ChevronRight
                                  aria-hidden
                                  className="size-3 shrink-0 text-muted-foreground"
                                />
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    )}
                  </div>
                )}

                {/* 4. 相关文件 / PR / Swarm / Honest Relay 紧凑芯片（中性 bg-paper-inset，零大面积彩底） */}
                {(hasAttachments || hasSwarmLinks) && (
                  <div
                    data-testid="deck-resources-section"
                    className="mt-2 flex flex-wrap items-center gap-1.5"
                  >
                    {item.attachments?.map((att) => (
                      <button
                        key={att.id}
                        type="button"
                        data-testid={`deck-attachment-chip-${att.id}`}
                        title={
                          att.meta ? `${att.name} · ${att.meta}` : att.name
                        }
                        onClick={() => {
                          onOpenAttachment?.(att);
                        }}
                        className="ello-press-subtle inline-flex h-[22px] max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper-inset px-2 text-2xs text-foreground transition-colors hover:bg-foreground/[0.06] focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <DeckAttachmentIcon kind={att.kind} />
                        <span className="min-w-0 truncate">{att.name}</span>
                        {att.meta && (
                          <span className="shrink-0 text-muted-foreground">
                            {att.meta}
                          </span>
                        )}
                        {att.statusLabel && (
                          <span className="shrink-0 text-2xs font-medium text-muted-foreground">
                            {att.statusLabel}
                          </span>
                        )}
                      </button>
                    ))}

                    {item.swarmLinks?.map((link) => {
                      const workerPure = stripLeadingAtPrefix(link.workerName);
                      return (
                        <button
                          key={link.id}
                          type="button"
                          data-testid={`deck-swarm-chip-${link.id}`}
                          title={
                            link.summary
                              ? `${workerPure}: ${link.label} · ${link.summary}`
                              : `${workerPure}: ${link.label}`
                          }
                          onClick={() => {
                            if (onOpenSwarmLink) {
                              onOpenSwarmLink(link);
                            } else if (link.targetItemId) {
                              onSelectItem?.(link.targetItemId);
                            }
                          }}
                          className="ello-press-subtle inline-flex h-[22px] max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper-inset px-2 text-2xs text-foreground transition-colors hover:bg-foreground/[0.06] focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span
                            aria-hidden
                            className={cn(
                              'size-1.5 shrink-0 rounded-full',
                              getSwarmStateDotClass(link.state),
                            )}
                          />
                          <span className="shrink-0 font-medium">
                            {workerPure}
                          </span>
                          <span className="min-w-0 truncate text-muted-foreground">
                            {link.label}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                )}

                {/* 5. 可点击「经过（Activity）」时间线：默认折起更早记录仅显近 4 条，严格校验 reachable 与同会话 */}
                {item.activities.length > 0 && (
                  <div
                    data-testid="deck-activity-list"
                    data-activities-expanded={
                      activitiesExpanded ? 'true' : 'false'
                    }
                    className="mt-2.5 flex min-w-0 flex-col gap-0.5 border-t border-border-subtle pt-2.5"
                  >
                    {activitySlice.isCollapsible && (
                      <button
                        type="button"
                        data-testid="deck-activity-expand-toggle"
                        aria-expanded={activitiesExpanded}
                        onClick={() => {
                          setActivitiesExpanded((prev) => !prev);
                        }}
                        className="ello-press-subtle mb-0.5 inline-flex h-[24px] w-fit cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper-inset px-2 text-2xs font-medium text-muted-foreground transition-colors hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        {activitiesExpanded ? (
                          <ChevronUp aria-hidden className="size-3 shrink-0" />
                        ) : (
                          <ChevronDown
                            aria-hidden
                            className="size-3 shrink-0"
                          />
                        )}
                        <span>
                          {activitiesExpanded
                            ? pick({
                                zh: '收起更早经过',
                                en: 'Show fewer updates',
                              })
                            : pick({
                                zh: `展开更早 ${activitySlice.hiddenCount} 条经过`,
                                en:
                                  activitySlice.hiddenCount === 1
                                    ? 'Show 1 earlier update'
                                    : `Show ${activitySlice.hiddenCount} earlier updates`,
                              })}
                        </span>
                      </button>
                    )}

                    {activitySlice.visibleActivities.map((entry) => {
                      const clickable = Boolean(
                        hasRightPane &&
                        entry.source?.reachable &&
                        excerptSessionId &&
                        entry.source.sessionId === excerptSessionId,
                      );
                      const rowContent = (
                        <>
                          <ActivityLeadingGlyph entry={entry} />
                          <span className="min-w-0 flex-1 text-xs leading-[1.46] [overflow-wrap:anywhere] break-words text-foreground">
                            {entry.metaBadge && (
                              <span className="mr-1.5 inline-flex h-[18px] items-center rounded-[var(--radius-xs)] bg-paper-inset px-1.5 align-middle text-2xs font-medium text-muted-foreground">
                                {entry.metaBadge}
                              </span>
                            )}
                            {entry.text}
                          </span>
                          <time className="shrink-0 font-mono text-2xs whitespace-nowrap text-muted-foreground tabular-nums">
                            {entry.timestampLabel}
                          </time>
                        </>
                      );

                      if (clickable && entry.source) {
                        const sourceAnchor = entry.source;
                        return (
                          <button
                            key={entry.id}
                            type="button"
                            data-testid={`deck-activity-${entry.id}`}
                            data-activity-anchored="true"
                            title={pick({
                              zh: '在右栏定位原话',
                              en: 'Highlight in transcript',
                            })}
                            onClick={() => {
                              setHighlightState((prev) => ({
                                anchor: sourceAnchor,
                                nonce: (prev?.nonce ?? 0) + 1,
                              }));
                            }}
                            className="ello-press-subtle -mx-1.5 flex w-[calc(100%+12px)] min-w-0 cursor-pointer items-start gap-2 rounded-[var(--radius-md)] px-1.5 py-1 text-left transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            {rowContent}
                          </button>
                        );
                      }

                      return (
                        <div
                          key={entry.id}
                          data-testid={`deck-activity-${entry.id}`}
                          data-activity-anchored="false"
                          className="flex min-w-0 items-start gap-2 py-1 text-muted-foreground"
                        >
                          {rowContent}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>

              {leftScrollHasBottomOverflow && (
                <div
                  aria-hidden="true"
                  data-testid="deck-left-scroll-fade"
                  className="ello-deck-scroll-fade pointer-events-none absolute inset-x-0 bottom-0 h-7"
                />
              )}
            </div>

            {/* 3. 底部固定贴底区：始终锁定决策/续说交互与队列导航；极端高决策表单仅内滚选项区，不裁切琥珀底边与主提交栏 */}
            <div
              data-testid="deck-left-pinned-bottom"
              className="ello-deck-left-pinned-bottom flex min-w-0 flex-col border-t border-border-subtle bg-paper px-5 pt-2.5 pb-3"
            >
              <div
                ref={pinnedInnerScrollRef}
                data-testid="deck-left-pinned-scroll"
                className="flex min-h-0 flex-1 flex-col overflow-y-auto"
              >
                {/* 6. 决策 / 续说交互区 */}
                {showQuestionBlock && item.question ? (
                  <div
                    data-testid="deck-decision-zone"
                    data-conflict-resolved={
                      isConflictResolved ? 'true' : 'false'
                    }
                    className={cn(
                      'ello-deck-decision-zone flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-xl)] border bg-paper p-2.5',
                      isConflictResolved
                        ? 'border-border'
                        : 'border-[color-mix(in_srgb,var(--warning-dot)_38%,var(--border))] dark:border-[color-mix(in_srgb,var(--warning-dot)_34%,var(--border))]',
                    )}
                  >
                    <div
                      data-testid="deck-question-prompt"
                      className="mb-2 shrink-0 text-sm leading-[1.4] font-semibold [overflow-wrap:anywhere] break-words text-foreground"
                    >
                      {item.question.prompt}
                    </div>

                    <DecisionInputBlock
                      key={`${item.id}:${item.question.askId}`}
                      decisionId={`${item.id}:${item.question.askId}`}
                      surfaceVariant="deck"
                      options={item.question.options}
                      multiSelect={item.question.multiSelect}
                      shortcutsEnabled={item.question.shortcutsEnabled ?? true}
                      mode={currentDraft.mode}
                      onModeChange={(nextMode) => {
                        updateCurrentDraft({ mode: nextMode });
                      }}
                      draftText={currentDraft.text}
                      onDraftTextChange={(nextText) => {
                        updateCurrentDraft({ text: nextText });
                      }}
                      selectedOptionIds={currentDraft.selectedOptionIds}
                      onSelectedOptionIdsChange={(nextIds) => {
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
                ) : (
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
                            zh: `接着说「${item.title}」`,
                            en: `Follow up on "${item.title}"`,
                          })}
                          placeholder={pick({
                            zh: `接着说「${item.title}」…`,
                            en: `Follow up on "${item.title}"…`,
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
              </div>

              {/* 7. 底部导航条：已答自动聚焦下一件 / 已答无下一件都处理完了 / 未答先看下一件 */}
              <footer
                data-testid="deck-footer"
                className={cn(
                  'flex min-w-0 shrink-0 flex-col gap-1.5',
                  hasFooterContent && 'mt-2.5',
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
                      <ArrowRight aria-hidden className="size-3.5 shrink-0" />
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
            </div>
          </div>

          {/* 右栏：原会话只读摘录（`no_session` 时隐藏并将左栏居中；桌面双栏承载 0px 居中关闭按钮） */}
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
