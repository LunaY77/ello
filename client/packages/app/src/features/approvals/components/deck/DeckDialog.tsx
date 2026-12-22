import {
  AlertCircle,
  ArrowRight,
  ArrowUp,
  Bell,
  BellOff,
  Check,
  ChevronRight,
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
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';

import {
  isEditableKeyboardTarget,
  type DecisionAttachment,
  type DecisionSubmitPayload,
} from '../redesign/decision-types';
import { DecisionInputBlock } from '../redesign/DecisionInputBlock';

import {
  clearDeckDraft,
  formatDeckStatusLabel,
  getDeckStackDepth,
  hasUnsavedDeckDraft,
  readDeckDraft,
  stripLeadingAtPrefix,
  toBotItemIconStatus,
  writeDeckDraft,
  type DeckActivityEntry,
  type DeckAttachment,
  type DeckBotRef,
  type DeckDraftRecord,
  type DeckItem,
  type DeckItemStatus,
  type DeckOverflowAction,
  type DeckSourceAnchor,
  type DeckSwarmLink,
} from './deck-types';
import {
  DeckInlineOverflowPanel,
  DeckOverflowMenu,
  type DeckInlineOverflowMode,
} from './DeckOverflowMenu';
import { DeckReadonlyTranscript } from './DeckReadonlyTranscript';
import './deck.css';

import { BotAvatar, getAvatarHueSync } from '@/components/bot-avatar';
import { BotItemStatusIcon } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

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

/** 收集容器内当前可见、未被 `inert` / `hidden` 屏蔽的可聚焦元素，用于严格 `Tab` / `Shift+Tab` 焦点陷阱。 */
function getFocusableElements(container: HTMLElement): HTMLElement[] {
  const candidates = Array.from(
    container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
  );
  return candidates.filter((el) => {
    if (el.tabIndex < 0) return false;
    if (el.closest('[inert], [hidden], [aria-hidden="true"]') !== null) {
      return false;
    }
    const style = window.getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden';
  });
}

function hasVisibleRadixPopper(): boolean {
  const poppers = document.querySelectorAll<HTMLElement>(
    VISIBLE_POPPER_SELECTOR,
  );
  for (const popper of poppers) {
    if (popper.getAttribute('data-state') === 'closed') continue;
    const style = window.getComputedStyle(popper);
    if (style.display !== 'none' && style.visibility !== 'hidden') {
      return true;
    }
  }
  return false;
}

function isImeComposingKeyEvent(event: KeyboardEvent): boolean {
  const legacyKeyCode: unknown = Reflect.get(event, 'keyCode');
  return event.isComposing || event.key === 'Process' || legacyKeyCode === 229;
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
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] border border-border bg-paper-inset text-foreground"
      >
        <User className="size-2.5" strokeWidth={2.2} />
      </span>
    );
  }
  if (entry.kind === 'watch_pr') {
    return (
      <span
        aria-hidden
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] bg-paper-inset text-muted-foreground"
      >
        <GitPullRequest className="size-2.5" />
      </span>
    );
  }
  if (entry.kind === 'swarm') {
    return (
      <span
        aria-hidden
        className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] bg-paper-inset text-muted-foreground"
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
 * - 100% 复用 `DecisionInputBlock` 承接单选 `1–9`、多选、自由输入、附件、只补充、409 与失败重试；
 * - 全程挂载 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`；
 * - 内置 `Tab / Shift+Tab` 焦点陷阱、开闭焦点恢复、`item:<id>` 草稿隔离与分级 `Esc` 退让
 *   （IME / repeat / `⋯` 下拉 / 内联面板 / 有草稿输入先失焦保草稿再关）；
 * - 右栏按 `anchored / unanchored / retracted / no_session` 精准展示只读原话或隐藏居中单栏；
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
  onAddDecisionAttachment,
  onFollowUpSubmit,
  onAddFollowUpAttachment,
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
  const dialogRef = useRef<HTMLDivElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);
  const nextActionButtonRef = useRef<HTMLButtonElement>(null);
  const resolvedTrackRef = useRef<{ itemId: string | null; resolved: boolean }>(
    { itemId: null, resolved: false },
  );
  const followUpInFlightRef = useRef(false);

  // 强制 Electron 原生 WebContentsView 遮挡协议：open=true 期间 +1，关闭或 unmount 严格归零。
  useNativeBrowserOcclusion(open);

  const [internalDrafts, setInternalDrafts] = useState<
    Record<string, DeckDraftRecord>
  >({});
  const [trackedItemId, setTrackedItemId] = useState<string | null>(
    item?.id ?? null,
  );
  const [overflowMenuOpen, setOverflowMenuOpen] = useState(false);
  const [inlineOverflowMode, setInlineOverflowMode] =
    useState<DeckInlineOverflowMode | null>(null);
  const [highlightState, setHighlightState] = useState<{
    anchor: DeckSourceAnchor;
    nonce: number;
  } | null>(null);
  const [escBlurredNotice, setEscBlurredNotice] = useState(false);
  const [followUpWakeBot, setFollowUpWakeBot] = useState(true);
  const [followUpSubmitting, setFollowUpSubmitting] = useState(false);
  const [followUpError, setFollowUpError] = useState<string | null>(null);

  // 切卡时清理前一张卡的局部瞬态（内联面板、原话闪动请求、Esc 失焦标记、续说报错），草稿则保留在 `item:<id>` 中。
  const currentItemId = item?.id ?? null;
  if (trackedItemId !== currentItemId) {
    setTrackedItemId(currentItemId);
    setInlineOverflowMode(null);
    setHighlightState(null);
    setEscBlurredNotice(false);
    setFollowUpError(null);
    setFollowUpSubmitting(false);
  }

  const currentDraft = useMemo(() => {
    if (controlledDraft !== undefined) return controlledDraft;
    return readDeckDraft(internalDrafts, currentItemId);
  }, [controlledDraft, currentItemId, internalDrafts]);

  const updateCurrentDraft = useCallback(
    (patch: Partial<DeckDraftRecord>) => {
      if (!currentItemId) return;
      setEscBlurredNotice(false);
      if (controlledDraft !== undefined) {
        onDraftChange?.(currentItemId, { ...controlledDraft, ...patch });
        return;
      }
      setInternalDrafts((prev) => {
        const nextMap = writeDeckDraft(prev, currentItemId, patch);
        const updated = readDeckDraft(nextMap, currentItemId);
        onDraftChange?.(currentItemId, updated);
        return nextMap;
      });
    },
    [controlledDraft, currentItemId, onDraftChange],
  );

  const clearCurrentDraft = useCallback(() => {
    if (!currentItemId) return;
    setEscBlurredNotice(false);
    if (controlledDraft !== undefined) {
      onDraftChange?.(currentItemId, readDeckDraft({}, null));
      return;
    }
    setInternalDrafts((prev) => {
      const nextMap = clearDeckDraft(prev, currentItemId);
      onDraftChange?.(currentItemId, readDeckDraft({}, null));
      return nextMap;
    });
  }, [controlledDraft, currentItemId, onDraftChange]);

  const isConflictResolved = item?.question?.submitPhase === 'conflict';
  const isResolved = answered || isConflictResolved;

  // 打开时记录并移交焦点，关闭或卸载时严格归还至原触发元素。
  useEffect(() => {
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

  useEffect(() => {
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

  // 回答完成后自动聚焦底部主按钮（「下一件：<标题>」或「关闭」），按回车即可连续推进。
  useEffect(() => {
    const prev = resolvedTrackRef.current;
    const justResolved =
      isResolved && (prev.itemId !== currentItemId || !prev.resolved);
    resolvedTrackRef.current = { itemId: currentItemId, resolved: isResolved };
    if (open && autoFocusOnOpen && justResolved) {
      nextActionButtonRef.current?.focus();
    }
  }, [autoFocusOnOpen, isResolved, open, currentItemId]);

  // 严格分级 `Esc` 退让：IME / repeat -> Radix `⋯` 下拉 -> 内联面板 -> 有草稿聚焦输入先失焦保草稿 -> 关闭一叠。
  useEffect(() => {
    if (!open) return;
    const handleWindowKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (
          event.defaultPrevented ||
          isImeComposingKeyEvent(event) ||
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
          dialogRef.current?.focus();
          return;
        }

        const active = document.activeElement;
        const activeInDialog =
          active instanceof HTMLElement &&
          Boolean(dialogRef.current?.contains(active));

        if (activeInDialog && isEditableKeyboardTarget(active)) {
          const liveInputValue =
            active instanceof HTMLInputElement ||
            active instanceof HTMLTextAreaElement
              ? active.value.trim().length > 0
              : false;
          if (liveInputValue || hasUnsavedDeckDraft(currentDraft)) {
            event.preventDefault();
            active.blur();
            dialogRef.current?.focus();
            setEscBlurredNotice(true);
            return;
          }
        }

        event.preventDefault();
        onClose();
        return;
      }

      if (event.key === 'Tab' && presentation === 'modal') {
        const container = dialogRef.current;
        if (!container || overflowMenuOpen || hasVisibleRadixPopper()) return;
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
    if (!container || overflowMenuOpen || hasVisibleRadixPopper()) return;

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
      if (!currentItemId) return;
      await onDecisionSubmit?.(currentItemId, payload);
      if (controlledSubmitPhase !== undefined) return;
      if (payload.mode === 'note') {
        updateCurrentDraft({ text: '', attachments: [] });
      } else {
        clearCurrentDraft();
      }
    },
    [
      clearCurrentDraft,
      controlledSubmitPhase,
      currentItemId,
      onDecisionSubmit,
      updateCurrentDraft,
    ],
  );

  const handleDecisionRetryWrapped = useCallback(
    async (payload: DecisionSubmitPayload) => {
      if (!currentItemId) return;
      const handler = onDecisionRetry ?? onDecisionSubmit;
      await handler?.(currentItemId, payload);
      if (controlledSubmitPhase !== undefined) return;
      if (payload.mode === 'note') {
        updateCurrentDraft({ text: '', attachments: [] });
      } else {
        clearCurrentDraft();
      }
    },
    [
      clearCurrentDraft,
      controlledSubmitPhase,
      currentItemId,
      onDecisionRetry,
      onDecisionSubmit,
      updateCurrentDraft,
    ],
  );

  const handleFollowUpSubmitInternal = useCallback(async () => {
    if (!currentItemId || followUpInFlightRef.current || followUpSubmitting) {
      return;
    }
    const trimmed = currentDraft.followUpText.trim();
    if (!trimmed && currentDraft.followUpAttachments.length === 0) return;

    followUpInFlightRef.current = true;
    setFollowUpSubmitting(true);
    setFollowUpError(null);
    try {
      await onFollowUpSubmit?.(currentItemId, {
        text: trimmed,
        attachments: [...currentDraft.followUpAttachments],
        wakeBot: followUpWakeBot,
      });
      updateCurrentDraft({ followUpText: '', followUpAttachments: [] });
    } catch (err) {
      setFollowUpError(
        err instanceof Error && err.message
          ? err.message
          : pick({
              zh: '发送失败，草稿已保留，请重试',
              en: 'Failed to send. Your draft is preserved.',
            }),
      );
    } finally {
      followUpInFlightRef.current = false;
      setFollowUpSubmitting(false);
    }
  }, [
    currentDraft.followUpAttachments,
    currentDraft.followUpText,
    currentItemId,
    followUpSubmitting,
    followUpWakeBot,
    onFollowUpSubmit,
    pick,
    updateCurrentDraft,
  ]);

  const handleFollowUpKeyDown = (
    event: ReactKeyboardEvent<HTMLInputElement>,
  ) => {
    if (event.nativeEvent.isComposing || event.repeat) return;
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

  // 队列清空完成态（item === null）
  if (!item) {
    return (
      <div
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
          className="ello-deck-enter relative flex w-full max-w-[440px] flex-col items-center gap-4 overflow-hidden rounded-[var(--radius-deck)] border border-border bg-paper px-7 py-9 text-center shadow-[var(--paper-lift),var(--shadow-lg)] outline-none"
        >
          <button
            type="button"
            data-testid="deck-close-btn"
            aria-label={closeLabel}
            onClick={onClose}
            className="ello-press absolute top-3.5 right-3.5 inline-flex size-7 cursor-pointer items-center justify-center rounded-[7px] text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <X aria-hidden className="size-4" />
          </button>

          <span
            aria-hidden
            className="inline-flex size-10 items-center justify-center rounded-full border border-border bg-paper-inset text-success"
          >
            <Check className="size-5" strokeWidth={2.4} />
          </span>

          <h2
            id={titleId}
            data-testid="deck-all-caught-up-title"
            className="text-[16px] font-semibold tracking-[-0.01em] text-foreground"
          >
            {pick({ zh: '都处理完了', en: 'All caught up' })}
          </h2>

          <button
            ref={nextActionButtonRef}
            type="button"
            data-testid="deck-empty-close-btn"
            onClick={onClose}
            className="ello-press inline-flex h-9 min-w-[120px] cursor-pointer items-center justify-center rounded-[9px] bg-primary px-4 text-[13px] font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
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
    item.status === 'needs_you' && Boolean(item.question) && !answered;
  const remainingCount = remainingNeedsYouCount ?? 0;
  const hasSubtasks = Boolean(item.subtasks && item.subtasks.length > 0);
  const hasDependencies = Boolean(
    item.dependencies && item.dependencies.length > 0,
  );
  const hasAttachments = Boolean(
    item.attachments && item.attachments.length > 0,
  );
  const hasSwarmLinks = Boolean(item.swarmLinks && item.swarmLinks.length > 0);
  const canSendFollowUp =
    (currentDraft.followUpText.trim().length > 0 ||
      currentDraft.followUpAttachments.length > 0) &&
    !followUpSubmitting;

  const showQueueCounter =
    queueIndex !== undefined &&
    queueTotal !== undefined &&
    queueIndex > 0 &&
    queueTotal > 0;

  return (
    <div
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
          data-stack-depth={String(stackDepth)}
          data-esc-blurred={escBlurredNotice ? 'true' : 'false'}
          onKeyDown={handleDialogKeyDown}
          className={cn(
            'ello-deck-enter ello-deck-card-grid relative overflow-hidden rounded-[var(--radius-deck)] border border-border bg-paper text-foreground shadow-[var(--paper-lift),var(--shadow-lg)] outline-none',
            presentation === 'modal'
              ? 'h-[min(680px,calc(100dvh-56px))]'
              : 'h-[min(640px,100%)]',
          )}
        >
          {/* 全局唯一关闭按钮：宽屏落于右栏右上，单栏/窄屏落于左栏右上，绝不重复渲染 DOM。 */}
          <button
            type="button"
            data-testid="deck-close-btn"
            aria-label={closeLabel}
            onClick={onClose}
            className="ello-press absolute top-2.5 right-2.5 z-10 inline-flex size-7 cursor-pointer items-center justify-center rounded-[7px] text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <X aria-hidden className="size-4" />
          </button>

          {/* 左栏：任务概览、子任务依赖、资源芯片、可点击经过、决策/续说与底部队列导航 */}
          <div
            data-testid="deck-left-pane"
            data-single-column={hasRightPane ? 'false' : 'true'}
            className="ello-deck-left-pane flex flex-col overflow-y-auto px-5 pt-4 pb-4"
          >
            {/* 1. 顶部：Bot 头像 + 纯名 + 状态 + 等待时长 + 队列计数 + `⋯` 菜单 */}
            <header
              data-has-right-pane={hasRightPane ? 'true' : 'false'}
              className="ello-deck-left-header flex min-w-0 items-center gap-2"
            >
              <BotAvatar
                botId={item.bot.id}
                avatar={item.bot.avatar}
                name={botPureName}
                size="sm"
              />
              <span
                data-testid="deck-bot-name"
                className="min-w-0 truncate text-[13px] font-medium text-foreground"
              >
                {botPureName}
              </span>
              <span
                data-testid="deck-item-status"
                className={cn(
                  'inline-flex shrink-0 items-center gap-1.5 text-[12px] font-medium whitespace-nowrap',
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
                    'shrink-0 text-[12px] whitespace-nowrap tabular-nums',
                    item.status === 'needs_you'
                      ? 'text-warning'
                      : 'text-muted-foreground',
                  )}
                >
                  {item.waitLabel}
                </span>
              )}

              <div className="ml-auto flex shrink-0 items-center gap-1.5">
                {showQueueCounter && (
                  <span
                    data-testid="deck-queue-counter"
                    className="inline-flex h-5 items-center rounded-[5px] bg-paper-inset px-1.5 font-mono text-[11px] font-medium text-muted-foreground tabular-nums"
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
              </div>
            </header>

            {/* 内联轻量原因输入 / 删除二次确认条（不叠第二层重弹窗） */}
            {inlineOverflowMode && (
              <div className="mt-3">
                <DeckInlineOverflowPanel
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

            {/* 2. 任务标题 + 可选完成标准 */}
            <div className="mt-3.5 flex min-w-0 flex-col gap-1">
              <h2
                id={titleId}
                data-testid="deck-item-title"
                className="text-[15px] leading-[1.38] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-foreground"
              >
                {item.title}
              </h2>
              {item.doneMeans && (
                <p
                  data-testid="deck-done-means"
                  className="text-[13px] leading-[1.5] [overflow-wrap:anywhere] break-words text-muted-foreground"
                >
                  {item.doneMeans}
                </p>
              )}
            </div>

            {/* 3. 子任务与依赖清单（位于「经过」上方，点击无缝切卡） */}
            {(hasSubtasks || hasDependencies) && (
              <div
                data-testid="deck-relations-section"
                className="mt-3.5 flex min-w-0 flex-col gap-2 border-t border-border-subtle pt-3"
              >
                {hasSubtasks && item.subtasks && (
                  <div className="flex min-w-0 flex-col gap-1">
                    <div className="text-[11.5px] font-medium text-muted-foreground">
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
                            className="ello-press-subtle flex min-h-[28px] w-full min-w-0 cursor-pointer items-center gap-2 rounded-[7px] px-2 py-1 text-left text-[12.5px] text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <BotItemStatusIcon
                              status={toBotItemIconStatus(sub.status)}
                            />
                            <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                              {sub.title}
                            </span>
                            {ownerPure && (
                              <span className="shrink-0 text-[11px] text-muted-foreground">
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
                  <div className="flex min-w-0 flex-col gap-1">
                    <div className="text-[11.5px] font-medium text-muted-foreground">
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
                            className="ello-press-subtle flex min-h-[28px] w-full min-w-0 cursor-pointer items-center gap-2 rounded-[7px] px-2 py-1 text-left text-[12.5px] text-foreground transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <BotItemStatusIcon
                              status={toBotItemIconStatus(dep.status)}
                            />
                            <span className="shrink-0 rounded-[4px] bg-paper-inset px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground">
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
                className="mt-3 flex flex-wrap items-center gap-1.5"
              >
                {item.attachments?.map((att) => (
                  <button
                    key={att.id}
                    type="button"
                    data-testid={`deck-attachment-chip-${att.id}`}
                    title={att.meta ? `${att.name} · ${att.meta}` : att.name}
                    onClick={() => {
                      onOpenAttachment?.(att);
                    }}
                    className="ello-press-subtle inline-flex h-[24px] max-w-full cursor-pointer items-center gap-1.5 rounded-[6px] border border-border bg-paper-inset px-2 text-[11.5px] text-foreground transition-colors hover:bg-foreground/[0.06] focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <DeckAttachmentIcon kind={att.kind} />
                    <span className="min-w-0 truncate">{att.name}</span>
                    {att.meta && (
                      <span className="shrink-0 text-muted-foreground">
                        {att.meta}
                      </span>
                    )}
                    {att.statusLabel && (
                      <span className="shrink-0 text-[11px] font-medium text-muted-foreground">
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
                      className="ello-press-subtle inline-flex h-[24px] max-w-full cursor-pointer items-center gap-1.5 rounded-[6px] border border-border bg-paper-inset px-2 text-[11.5px] text-foreground transition-colors hover:bg-foreground/[0.06] focus-visible:outline-2 focus-visible:outline-ring"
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
                })}
              </div>
            )}

            {/* 5. 可点击「经过（Activity）」时间线：带 source 可点并触发 1.6s 高亮，无 source 静态不可点 */}
            {item.activities.length > 0 && (
              <div
                data-testid="deck-activity-list"
                className="mt-3.5 flex min-w-0 flex-col gap-0.5 border-t border-border-subtle pt-3"
              >
                {item.activities.map((entry) => {
                  const clickable = Boolean(entry.source && hasRightPane);
                  const rowContent = (
                    <>
                      <ActivityLeadingGlyph entry={entry} />
                      <span className="min-w-0 flex-1 text-[12.5px] leading-[1.48] [overflow-wrap:anywhere] break-words text-foreground">
                        {entry.metaBadge && (
                          <span className="mr-1.5 inline-flex h-[18px] items-center rounded-[4px] bg-paper-inset px-1.5 align-middle text-[10.5px] font-medium text-muted-foreground">
                            {entry.metaBadge}
                          </span>
                        )}
                        {entry.text}
                      </span>
                      <time className="shrink-0 font-mono text-[11px] whitespace-nowrap text-muted-foreground tabular-nums">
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
                        className="ello-press-subtle -mx-1.5 flex w-[calc(100%+12px)] min-w-0 cursor-pointer items-start gap-2 rounded-[8px] px-1.5 py-1.5 text-left transition-colors hover:bg-paper-inset focus-visible:outline-2 focus-visible:outline-ring"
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
                      className="flex min-w-0 items-start gap-2 py-1.5 text-muted-foreground"
                    >
                      {rowContent}
                    </div>
                  );
                })}
              </div>
            )}

            <div className="min-h-3 flex-1" />

            {/* 6. 决策 / 续说交互区 */}
            {showQuestionBlock && item.question ? (
              <div
                data-testid="deck-decision-zone"
                className="mt-3 overflow-hidden rounded-[12px] border border-[color-mix(in_srgb,var(--warning-dot)_38%,var(--border))] bg-paper p-3 dark:border-[color-mix(in_srgb,var(--warning-dot)_34%,var(--border))]"
              >
                <div
                  data-testid="deck-question-prompt"
                  className="mb-2.5 text-[13.5px] leading-[1.4] font-semibold [overflow-wrap:anywhere] break-words text-foreground"
                >
                  {item.question.prompt}
                </div>

                <DecisionInputBlock
                  decisionId={item.id}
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
                className="mt-3 flex min-w-0 flex-col gap-2"
              >
                {answered && item.question?.resolvedAnswer && (
                  <div
                    data-testid="deck-answered-receipt"
                    className="ello-enter-morph flex min-w-0 items-center gap-2 rounded-[9px] border border-border bg-paper-inset px-3 py-2 text-[12.5px] text-muted-foreground"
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

                {followUpError && (
                  <div
                    role="alert"
                    data-testid="deck-followup-error"
                    className="flex min-w-0 items-center gap-2 rounded-[8px] border border-border bg-paper-inset px-2.5 py-1.5 text-[12px]"
                  >
                    <AlertCircle
                      aria-hidden
                      className="size-3.5 shrink-0 text-destructive"
                    />
                    <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words text-destructive">
                      {followUpError}
                    </span>
                    <button
                      type="button"
                      disabled={followUpSubmitting}
                      data-testid="deck-followup-retry-btn"
                      onClick={() => {
                        void handleFollowUpSubmitInternal();
                      }}
                      className="ello-press inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[6px] border border-border bg-paper px-2 text-[11.5px] font-medium text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <RotateCcw aria-hidden className="size-3 shrink-0" />
                      <span>{pick({ zh: '重试', en: 'Retry' })}</span>
                    </button>
                  </div>
                )}

                <div className="flex min-w-0 flex-col gap-1.5 rounded-[10px] border border-border bg-paper-inset px-2.5 py-2">
                  {currentDraft.followUpAttachments.length > 0 && (
                    <div
                      data-testid="deck-followup-attachments"
                      className="flex flex-wrap items-center gap-1.5"
                    >
                      {currentDraft.followUpAttachments.map((att) => (
                        <span
                          key={att.id}
                          className="ello-enter-chip inline-flex h-[22px] max-w-full items-center gap-1 rounded-[5px] border border-border bg-paper pr-1 pl-1.5 text-[11px] text-foreground"
                        >
                          <FileText aria-hidden className="size-3 shrink-0" />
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
                            className="inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-[3px] text-muted-foreground hover:bg-foreground/[0.08] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
                      disabled={followUpSubmitting}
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
                      className="min-w-0 flex-1 bg-transparent text-[12.5px] text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:opacity-60"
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
                        'ello-press-subtle inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[5px] border px-1.5 text-[11px] font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                        followUpWakeBot
                          ? 'border-border bg-paper text-foreground'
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
                        disabled={followUpSubmitting}
                        data-testid="deck-followup-add-attachment-btn"
                        aria-label={pick({
                          zh: '添加附件',
                          en: 'Add attachment',
                        })}
                        onClick={() => {
                          onAddFollowUpAttachment(item.id);
                        }}
                        className="ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-paper hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-45"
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
                        'ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[6px] transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed',
                        canSendFollowUp
                          ? 'bg-primary text-primary-foreground hover:opacity-90'
                          : 'bg-paper text-muted-foreground opacity-65',
                      )}
                    >
                      {followUpSubmitting ? (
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

            {/* 7. 底部导航条：已答自动聚焦下一件 / 已答无下一件都处理完了 / 未答先看下一件 */}
            <footer
              data-testid="deck-footer"
              className="mt-3 flex min-w-0 flex-col gap-1.5"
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
                    className="ello-press inline-flex h-[38px] w-full min-w-0 cursor-pointer items-center justify-center gap-2 rounded-[10px] bg-primary px-3.5 text-[13px] font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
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
                    className="ello-enter-morph flex items-center justify-between gap-3 rounded-[10px] border border-border bg-paper-inset px-3.5 py-2"
                  >
                    <span className="inline-flex items-center gap-1.5 text-[13px] font-medium text-foreground">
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
                      className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-[7px] bg-primary px-3 text-[12px] font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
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
                  className="ello-press-subtle inline-flex h-8 w-full cursor-pointer items-center justify-center rounded-[8px] text-[12px] font-medium text-muted-foreground transition-colors hover:bg-paper-inset hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {pick({
                    zh: `先看下一件（还有 ${remainingCount} 件）`,
                    en: `Next (${remainingCount} left)`,
                  })}
                </button>
              ) : null}
            </footer>
          </div>

          {/* 右栏：原会话只读摘录（`no_session` 时隐藏并将左栏居中） */}
          {hasRightPane && item.sourceExcerpt && (
            <DeckReadonlyTranscript
              excerpt={item.sourceExcerpt}
              activeAnchor={
                highlightState?.anchor ?? item.sourceExcerpt.anchor ?? null
              }
              highlightNonce={highlightState?.nonce ?? 0}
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
