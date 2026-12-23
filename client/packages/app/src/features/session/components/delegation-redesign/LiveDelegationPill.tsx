import { Check, ChevronDown, ChevronUp } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';

import {
  isAllDelegationsCompleted,
  isEditableKeyboardTarget,
  isImeComposingKeyboardEvent,
  selectStackedDelegationAvatars,
  shouldShowLiveDelegationPill,
  sortDelegations,
  stripLeadingAtPrefix,
  summarizeDelegations,
} from './live-delegation-helpers';
import type {
  LiveDelegationItem,
  LiveDelegationPillProps,
} from './live-delegation-types';
import { LiveDelegationPopover } from './LiveDelegationPopover';

import { BotAvatar } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/**
 * 方案 1 底部活态脉搏胶囊与上弹清单容器（`LiveDelegationPill`）：
 * - 锚定于纯净 Composer 正上方 `8px`，支持通过 `leadingSlot` 与 `ScrolledAwayDecisionPill`
 *   在同一居中行水平并排共存（窄屏自动安全折行，零重叠、零遮挡、零横向溢出）；
 * - 当委派清单为空时整颗胶囊完全隐藏不占空间；仅剩已完成项时收敛为安静绿勾胶囊；
 * - 展开/收起严格接入 `useNativeBrowserOcclusion(hasDelegations && isOpen)`，确保 Electron 原生
 *   `WebContentsView` 在打开时 +1 避让、关闭或卸载时对称归 0；
 * - 完整键盘交互：`↑`/`↓` 切换高亮、`Enter` 拉起右侧分屏围观、`Esc` 关闭并精确将焦点归还触发胶囊，
 *   全链路守护 IME（`isComposing || keyCode === 229`）与 `event.repeat`。
 */
export function LiveDelegationPill({
  delegations,
  open: controlledOpen,
  defaultOpen = false,
  onOpenChange,
  initialHighlightedId = null,
  activePeekId = null,
  leadingSlot,
  enableToggleShortcut = true,
  onPeekDelegation,
  onOpenFullSession,
  onReviewDecision,
  className,
}: LiveDelegationPillProps) {
  const { pick } = useRedesignI18n();
  const popoverId = useId();
  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const isControlled = controlledOpen !== undefined;
  const hasDelegations = shouldShowLiveDelegationPill(delegations);
  const isOpen =
    hasDelegations && (isControlled ? controlledOpen : uncontrolledOpen);

  const sortedDelegations = useMemo(
    () => sortDelegations(delegations),
    [delegations],
  );
  const counts = useMemo(
    () => summarizeDelegations(sortedDelegations),
    [sortedDelegations],
  );
  const stackedAvatars = useMemo(
    () => selectStackedDelegationAvatars(sortedDelegations),
    [sortedDelegations],
  );
  const allCompleted = isAllDelegationsCompleted(counts);

  const resolveInitialHighlight = useCallback((): number => {
    if (sortedDelegations.length === 0) return -1;
    if (initialHighlightedId) {
      const idx = sortedDelegations.findIndex(
        (item) => item.id === initialHighlightedId,
      );
      if (idx >= 0) return idx;
    }
    return 0;
  }, [initialHighlightedId, sortedDelegations]);

  const [highlightedIndex, setHighlightedIndex] = useState<number>(() =>
    defaultOpen ? resolveInitialHighlight() : -1,
  );

  const setOpenState = useCallback(
    (nextOpen: boolean) => {
      if (!isControlled) {
        setUncontrolledOpen(nextOpen);
      }
      onOpenChange?.(nextOpen);
    },
    [isControlled, onOpenChange],
  );

  // 严格对称维护 Electron 原生浏览器遮罩避让计数：打开 +1，关闭/空态/卸载自动归 0
  useNativeBrowserOcclusion(isOpen);

  // 列表长度缩减时确保高亮索引不越界
  const safeHighlightedIndex =
    isOpen && sortedDelegations.length > 0
      ? highlightedIndex >= 0 && highlightedIndex < sortedDelegations.length
        ? highlightedIndex
        : resolveInitialHighlight()
      : -1;

  const handleToggle = useCallback(() => {
    const nextOpen = !isOpen;
    if (nextOpen) {
      setHighlightedIndex(resolveInitialHighlight());
    }
    setOpenState(nextOpen);
  }, [isOpen, resolveInitialHighlight, setOpenState]);

  const handlePeek = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      onPeekDelegation?.(item);
    },
    [onPeekDelegation, setOpenState],
  );

  const handleReview = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      if (onReviewDecision) {
        onReviewDecision(item);
      } else {
        onPeekDelegation?.(item);
      }
    },
    [onPeekDelegation, onReviewDecision, setOpenState],
  );

  const handleOpenFull = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      onOpenFullSession?.(item);
    },
    [onOpenFullSession, setOpenState],
  );

  // 点击清单与胶囊外部区域自动关闭上弹面板
  useEffect(() => {
    if (!isOpen) return;
    const handlePointerDown = (event: PointerEvent) => {
      const container = containerRef.current;
      if (!container) return;
      if (event.target instanceof Node && !container.contains(event.target)) {
        setOpenState(false);
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
    };
  }, [isOpen, setOpenState]);

  // 键盘交互：Alt+Shift+D 展开/收起；展开态支持 ↑/↓/Enter/Esc，全程守卫 IME 与 repeat
  useEffect(() => {
    if (!hasDelegations) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (isImeComposingKeyboardEvent(event)) return;
      if (event.repeat) return;

      // 可选全局展开/收起快捷键：Alt+Shift+D（避开可编辑输入框）
      if (
        enableToggleShortcut &&
        event.altKey &&
        event.shiftKey &&
        !event.metaKey &&
        !event.ctrlKey &&
        event.key.toLowerCase() === 'd'
      ) {
        if (isEditableKeyboardTarget(event.target)) return;
        event.preventDefault();
        handleToggle();
        return;
      }

      if (!isOpen) return;

      if (event.key === 'Escape') {
        event.preventDefault();
        setOpenState(false);
        triggerRef.current?.focus();
        return;
      }

      if (isEditableKeyboardTarget(event.target)) return;

      const count = sortedDelegations.length;
      if (count === 0) return;

      if (event.key === 'ArrowDown') {
        event.preventDefault();
        setHighlightedIndex((prev) => {
          const base = prev < 0 || prev >= count ? safeHighlightedIndex : prev;
          return base < 0 ? 0 : (base + 1) % count;
        });
        return;
      }

      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setHighlightedIndex((prev) => {
          const base = prev < 0 || prev >= count ? safeHighlightedIndex : prev;
          return base <= 0 ? count - 1 : base - 1;
        });
        return;
      }

      if (event.key === 'Enter') {
        // 若焦点明确位于二级按钮（如 `↗` 完整会话或「处理 >」），放行其原生点击，避免误拦截
        if (
          event.target instanceof Element &&
          event.target.closest('[data-delegation-secondary-action="true"]')
        ) {
          return;
        }
        const targetIndex =
          safeHighlightedIndex >= 0 ? safeHighlightedIndex : 0;
        const targetItem = sortedDelegations[targetIndex];
        if (targetItem) {
          event.preventDefault();
          handlePeek(targetItem);
        }
      }
    };

    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [
    enableToggleShortcut,
    handlePeek,
    handleToggle,
    hasDelegations,
    isOpen,
    safeHighlightedIndex,
    setOpenState,
    sortedDelegations,
  ]);

  if (!hasDelegations) {
    if (!leadingSlot) return null;
    return (
      <div
        data-testid="live-delegation-dock"
        className={cn(
          'relative mx-auto flex w-full max-w-[600px] flex-wrap items-center justify-center gap-2',
          className,
        )}
      >
        {leadingSlot}
      </div>
    );
  }

  const quietCompletedText =
    counts.completed === 1
      ? pick({ zh: '1 项委派已完成', en: '1 delegation done' })
      : pick({
          zh: `${counts.completed} 项委派已完成`,
          en: `${counts.completed} delegations done`,
        });

  const triggerTitle = isOpen
    ? pick({ zh: '收起本会话委派清单', en: 'Collapse session delegations' })
    : pick({ zh: '展开本会话委派清单', en: 'Expand session delegations' });

  return (
    <div
      ref={containerRef}
      data-testid="live-delegation-dock"
      className={cn(
        'relative mx-auto flex w-full max-w-[600px] flex-wrap items-center justify-center gap-2',
        className,
      )}
    >
      {isOpen && (
        <div className="absolute inset-x-0 bottom-[calc(100%+8px)] z-[var(--z-overlay)] flex justify-center">
          <LiveDelegationPopover
            id={popoverId}
            delegations={sortedDelegations}
            activePeekId={activePeekId}
            highlightedIndex={safeHighlightedIndex}
            onHighlightIndexChange={setHighlightedIndex}
            onPeekDelegation={handlePeek}
            onOpenFullSession={handleOpenFull}
            onReviewDecision={handleReview}
          />
        </div>
      )}

      {leadingSlot}

      <button
        ref={triggerRef}
        type="button"
        data-testid="live-delegation-pill"
        data-state={isOpen ? 'open' : 'closed'}
        data-mode={allCompleted ? 'completed' : 'active'}
        aria-expanded={isOpen}
        aria-haspopup="dialog"
        aria-controls={isOpen ? popoverId : undefined}
        title={triggerTitle}
        onClick={handleToggle}
        className={cn(
          'ello-press ello-enter-chip inline-flex h-8 max-w-full cursor-pointer items-center gap-2 rounded-full border border-border bg-popover text-xs font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:border-[color-mix(in_srgb,var(--foreground)_24%,var(--border))] focus-visible:outline-2 focus-visible:outline-ring',
          allCompleted ? 'px-3' : 'pr-2.5 pl-2',
          isOpen &&
            'border-[color-mix(in_srgb,var(--foreground)_26%,var(--border))]',
        )}
      >
        <span className="sr-only">
          {pick({ zh: '本会话委派：', en: 'Session delegations: ' })}
        </span>
        {allCompleted ? (
          <>
            <Check
              aria-hidden="true"
              className="size-3.5 shrink-0 text-success"
              strokeWidth={2.4}
            />
            <span className="truncate tabular-nums">{quietCompletedText}</span>
          </>
        ) : (
          <>
            {stackedAvatars.length > 0 && (
              <span
                aria-hidden="true"
                data-testid="live-delegation-avatar-stack"
                className="inline-flex shrink-0 items-center"
              >
                {stackedAvatars.map((peer, idx) => (
                  <BotAvatar
                    key={peer.id}
                    botId={peer.botId}
                    avatar={peer.botAvatar}
                    name={stripLeadingAtPrefix(peer.botName)}
                    size="2xs"
                    className={cn('ring-2 ring-popover', idx > 0 && '-ml-1')}
                  />
                ))}
              </span>
            )}

            <span className="inline-flex min-w-0 items-center gap-1.5 truncate tabular-nums">
              {counts.running > 0 && (
                <span className="inline-flex shrink-0 items-center gap-1.5 text-popover-foreground">
                  <span
                    aria-hidden="true"
                    className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
                  />
                  <span>
                    {pick({
                      zh: `${counts.running} 运行中`,
                      en: `${counts.running} running`,
                    })}
                  </span>
                </span>
              )}

              {counts.needsYou > 0 && (
                <>
                  {counts.running > 0 && (
                    <span
                      aria-hidden="true"
                      className="shrink-0 text-muted-foreground"
                    >
                      ·
                    </span>
                  )}
                  <span className="inline-flex shrink-0 items-center gap-1.5 text-warning">
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                    />
                    <span>
                      {pick({
                        zh: `${counts.needsYou} 待确认`,
                        en: `${counts.needsYou} needs you`,
                      })}
                    </span>
                  </span>
                </>
              )}

              {counts.failed > 0 && (
                <>
                  {(counts.running > 0 || counts.needsYou > 0) && (
                    <span
                      aria-hidden="true"
                      className="shrink-0 text-muted-foreground"
                    >
                      ·
                    </span>
                  )}
                  <span className="inline-flex shrink-0 items-center gap-1.5 text-destructive">
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-destructive"
                    />
                    <span>
                      {pick({
                        zh: `${counts.failed} 失败`,
                        en: `${counts.failed} failed`,
                      })}
                    </span>
                  </span>
                </>
              )}
            </span>
          </>
        )}

        <span
          aria-hidden="true"
          className="inline-flex shrink-0 text-muted-foreground"
        >
          {isOpen ? (
            <ChevronDown className="size-3.5" />
          ) : (
            <ChevronUp className="size-3.5" />
          )}
        </span>
      </button>
    </div>
  );
}
