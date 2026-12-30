import { ArrowUpRight, Check, ChevronDown, ChevronUp, X } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';

import {
  MAX_VISIBLE_COMPLETED_DEFAULT,
  focusSessionComposer,
  hasAnyKeyboardModifier,
  hasVisibleExternalOverlay,
  isAllDelegationsCompleted,
  isDismissibleDelegation,
  isEditableKeyboardTarget,
  isElementInertOrHidden,
  isToggleDelegationShortcutEvent,
  partitionDelegations,
  selectStackedDelegationAvatars,
  shouldShowLiveDelegationPill,
  stripLeadingAtPrefix,
  summarizeDelegations,
} from './live-delegation-helpers';
import type {
  LiveDelegationItem,
  LiveDelegationPillProps,
} from './live-delegation-types';
import { LiveDelegationPopover } from './LiveDelegationPopover';

import { BotAvatar } from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import { getOverlaysState } from '@/store/overlays';
import { cn } from '@/utils/cn';

/**
 * 底部委派触发胶囊与向上展开纵向清单容器（`LiveDelegationPill`）：
 * - 四态形态：
 *   1. 空态（`delegations.length === 0`）：零 DOM、0px 占位（若有 `leadingSlot` 则仅渲染 `leadingSlot`）；
 *   2. 活跃/异常态（`running + needsYou + failed > 0`）：`h-8 rounded-full bg-popover shadow-md`，
 *      叠放头像上限 3 枚且严格仅从 `needs_you > running > failed` 按 `botId` 去重选取，计数仅计未收口项；
 *   3. 全完成极轻收口态（仅剩已完成项）：`h-7 rounded-full bg-transparent shadow-none` 极细边分体容器，
 *      去全部头像，左侧绿勾 + 次级灰字 + 箭头，经 `1px × 12px` 竖线分隔右侧同级独立快捷 `×` 按钮（零嵌套按钮）；
 *   4. 窄容器紧凑态（`< 520px` 并排 / `< 340px` 单独）：单行 `flex-nowrap` 零溢出；
 * - 展开/收起严格对称维护 `useNativeBrowserOcclusion(isOpen)`；
 * - 完整键盘交互：`Alt+Shift+D` 开关、`↑`/`↓` 跨区高亮、`Enter` 直开一级会话标签、`Backspace`/`Delete` 快捷收起终态项、`Esc` 关闭并归还焦点。
 */
export function LiveDelegationPill({
  delegations,
  variant = 'floating',
  open: controlledOpen,
  defaultOpen = false,
  onOpenChange,
  initialHighlightedId = null,
  openSessionIds,
  leadingSlot,
  enableToggleShortcut = true,
  onSelectDelegation,
  onOpenFullSession,
  onReviewDecision,
  onDismissDelegation,
  onClearCompleted,
  className,
}: LiveDelegationPillProps) {
  const { t, pick } = useChromeI18n();
  const isDocked = variant === 'docked';
  const popoverId = useId();
  const popoverHostRef = useRef<HTMLDivElement>(null);
  const triggerWrapRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const [showEarlierCompleted, setShowEarlierCompleted] = useState(false);
  const isControlled = controlledOpen !== undefined;
  const hasDelegations = shouldShowLiveDelegationPill(delegations);
  const isOpen =
    hasDelegations && (isControlled ? controlledOpen : uncontrolledOpen);

  const { activeItems, completedItems } = useMemo(
    () => partitionDelegations(delegations),
    [delegations],
  );
  const counts = useMemo(
    () => summarizeDelegations(delegations),
    [delegations],
  );
  const stackedAvatars = useMemo(
    () => selectStackedDelegationAvatars(activeItems),
    [activeItems],
  );
  const allCompleted = isAllDelegationsCompleted(counts);

  // 当前在弹层中真实渲染的扁平行序（确保键盘 ↑/↓/Enter/Backspace 严格对齐可见行）
  const visibleRows = useMemo(
    () => [
      ...activeItems,
      ...(showEarlierCompleted
        ? completedItems
        : completedItems.slice(0, MAX_VISIBLE_COMPLETED_DEFAULT)),
    ],
    [activeItems, completedItems, showEarlierCompleted],
  );

  const resolveInitialHighlight = useCallback((): number => {
    if (visibleRows.length === 0) return -1;
    if (initialHighlightedId) {
      const idx = visibleRows.findIndex(
        (item) => item.id === initialHighlightedId,
      );
      if (idx >= 0) return idx;
    }
    return 0;
  }, [initialHighlightedId, visibleRows]);

  const [highlightedIndex, setHighlightedIndex] = useState<number>(() =>
    isOpen ? resolveInitialHighlight() : -1,
  );
  const [scrollHighlightSeq, setScrollHighlightSeq] = useState(0);
  const [prevIsOpen, setPrevIsOpen] = useState(isOpen);

  // 从关闭重新打开时复位高亮索引；关闭时折叠「显示更早的已完成」展开态
  if (isOpen !== prevIsOpen) {
    setPrevIsOpen(isOpen);
    if (isOpen) {
      setHighlightedIndex(resolveInitialHighlight());
    } else if (showEarlierCompleted) {
      setShowEarlierCompleted(false);
    }
  }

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

  const safeHighlightedIndex =
    isOpen && visibleRows.length > 0
      ? highlightedIndex >= 0 && highlightedIndex < visibleRows.length
        ? highlightedIndex
        : resolveInitialHighlight()
      : -1;

  const isNodeInsideOwnWidget = useCallback((node: EventTarget | null) => {
    if (!(node instanceof Node)) return false;
    const triggerEl = triggerWrapRef.current ?? triggerRef.current;
    const popoverEl = popoverHostRef.current;
    return Boolean(
      (triggerEl && triggerEl.contains(node)) ||
      (popoverEl && popoverEl.contains(node)),
    );
  }, []);

  const handleToggle = useCallback(() => {
    const nextOpen = !isOpen;
    if (nextOpen) {
      setHighlightedIndex(resolveInitialHighlight());
    }
    setOpenState(nextOpen);
  }, [isOpen, resolveInitialHighlight, setOpenState]);

  const handleSelect = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      onSelectDelegation?.(item);
    },
    [onSelectDelegation, setOpenState],
  );

  const handleReview = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      if (onReviewDecision) {
        onReviewDecision(item);
      } else {
        onSelectDelegation?.(item);
      }
    },
    [onReviewDecision, onSelectDelegation, setOpenState],
  );

  const handleOpenFull = useCallback(
    (item: LiveDelegationItem) => {
      setOpenState(false);
      onOpenFullSession?.(item);
    },
    [onOpenFullSession, setOpenState],
  );

  const handleDismiss = useCallback(
    (item: LiveDelegationItem) => {
      if (!isDismissibleDelegation(item)) return;
      if (delegations.length <= 1) {
        setOpenState(false);
        requestAnimationFrame(() => {
          focusSessionComposer();
        });
      }
      onDismissDelegation?.(item);
    },
    [delegations.length, onDismissDelegation, setOpenState],
  );

  const handleClearCompleted = useCallback(() => {
    if (activeItems.length === 0) {
      setOpenState(false);
      requestAnimationFrame(() => {
        focusSessionComposer();
      });
    }
    onClearCompleted?.();
  }, [activeItems.length, onClearCompleted, setOpenState]);

  // 点击本胶囊与上弹清单外部区域（含同级 leadingSlot）自动关闭上弹面板
  useEffect(() => {
    if (!isOpen) return;
    const handlePointerDown = (event: PointerEvent) => {
      if (!isNodeInsideOwnWidget(event.target)) {
        setOpenState(false);
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
    };
  }, [isNodeInsideOwnWidget, isOpen, setOpenState]);

  // 键盘交互：统一经 useGlobalKeydown 叠加五重标准守卫与本组件外部浮层识别
  useGlobalKeydown(
    (event) => {
      const triggerEl = triggerRef.current;
      const triggerWrapEl = triggerWrapRef.current;
      const popoverEl = popoverHostRef.current;

      // 后台保活页面（inert / hidden / aria-hidden）一律拦截全局快捷键
      if (isElementInertOrHidden(triggerEl)) return;

      // 前景弹窗或外部弹出菜单打开时，绝不穿透处理快捷键或抢夺焦点
      if (
        getOverlaysState().dialog !== null ||
        hasVisibleExternalOverlay([triggerWrapEl, triggerEl, popoverEl])
      ) {
        return;
      }

      const activeElement =
        typeof document !== 'undefined' ? document.activeElement : null;
      const isEditable =
        isEditableKeyboardTarget(event.target) ||
        isEditableKeyboardTarget(activeElement);

      // 全局展开/收起快捷键：Alt+Shift+D（兼容 macOS Option+Shift+D 的 event.code === 'KeyD'）
      if (enableToggleShortcut && isToggleDelegationShortcutEvent(event)) {
        if (isEditable) return;
        event.preventDefault();
        handleToggle();
        return;
      }

      if (!isOpen) return;

      // 展开态无修饰键交互：携带 Meta/Ctrl/Alt/Shift 时放行给系统/浏览器/应用快捷键
      if (hasAnyKeyboardModifier(event)) return;

      if (event.key === 'Escape') {
        event.preventDefault();
        setOpenState(false);
        triggerEl?.focus();
        return;
      }

      if (isEditable) return;

      const count = visibleRows.length;
      if (count === 0) return;

      if (event.key === 'ArrowDown') {
        event.preventDefault();
        setHighlightedIndex((prev) => {
          const base = prev < 0 || prev >= count ? safeHighlightedIndex : prev;
          return base < 0 ? 0 : (base + 1) % count;
        });
        setScrollHighlightSeq((seq) => seq + 1);
        return;
      }

      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setHighlightedIndex((prev) => {
          const base = prev < 0 || prev >= count ? safeHighlightedIndex : prev;
          return base <= 0 ? count - 1 : base - 1;
        });
        setScrollHighlightSeq((seq) => seq + 1);
        return;
      }

      if (event.key === 'Backspace' || event.key === 'Delete') {
        if (!onDismissDelegation || !isNodeInsideOwnWidget(activeElement)) {
          return;
        }
        const targetIndex =
          safeHighlightedIndex >= 0 ? safeHighlightedIndex : -1;
        const targetItem = targetIndex >= 0 ? visibleRows[targetIndex] : null;
        if (targetItem && isDismissibleDelegation(targetItem)) {
          event.preventDefault();
          handleDismiss(targetItem);
        }
        return;
      }

      if (event.key === 'Enter') {
        // 仅当焦点位于本胶囊/清单内部且非二级动作按钮时处理回车，绝不劫持同级 leadingSlot 或页面其他按钮/链接
        const focusInsideOwn = isNodeInsideOwnWidget(activeElement);
        if (!focusInsideOwn) {
          return;
        }
        const eventTargetEl =
          event.target instanceof Element
            ? event.target
            : event.target instanceof Node
              ? event.target.parentElement
              : null;
        if (
          eventTargetEl &&
          eventTargetEl !== document.body &&
          eventTargetEl !== document.documentElement &&
          !isNodeInsideOwnWidget(eventTargetEl)
        ) {
          return;
        }
        if (
          (activeElement instanceof Element &&
            activeElement.closest(
              '[data-delegation-secondary-action="true"]',
            )) ||
          (eventTargetEl &&
            eventTargetEl.closest('[data-delegation-secondary-action="true"]'))
        ) {
          return;
        }
        const targetIndex =
          safeHighlightedIndex >= 0 ? safeHighlightedIndex : 0;
        const targetItem = visibleRows[targetIndex];
        if (targetItem) {
          event.preventDefault();
          handleSelect(targetItem);
        }
      }
    },
    {
      enabled: hasDelegations,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  if (!hasDelegations) {
    if (!leadingSlot) return null;
    if (isDocked) {
      return (
        <div
          data-testid="live-delegation-dock"
          data-variant="docked"
          className={cn(
            '@container relative flex h-8 w-full items-center justify-between gap-2 border-b border-border-subtle bg-paper-inset/75 px-3 text-xs',
            className,
          )}
        >
          <div className="flex min-w-0 flex-1 items-center gap-2">
            {leadingSlot}
          </div>
        </div>
      );
    }
    return (
      <div
        data-testid="live-delegation-dock"
        data-variant="floating"
        className={cn(
          '@container relative mx-auto w-full max-w-[600px]',
          className,
        )}
      >
        <div className="flex w-full flex-nowrap items-center justify-center gap-2">
          {leadingSlot}
        </div>
      </div>
    );
  }

  const hasCoexistingPill = Boolean(leadingSlot);
  const compactVerbClass = hasCoexistingPill
    ? 'sr-only @[520px]:not-sr-only'
    : 'sr-only @[340px]:not-sr-only';
  const fullQuietLabelClass = hasCoexistingPill
    ? 'sr-only @[520px]:not-sr-only'
    : 'sr-only @[340px]:not-sr-only';
  const compactQuietLabelClass = hasCoexistingPill
    ? 'inline @[520px]:hidden'
    : 'inline @[340px]:hidden';

  const triggerTitle = isOpen
    ? t('delegation.collapseList')
    : t('delegation.expandList');
  const fullAllDoneLabel =
    counts.completed === 1
      ? t('delegation.allDoneSingular')
      : t('delegation.allDonePlural', { count: counts.completed });
  const compactAllDoneLabel = `${counts.completed} ${t('delegation.doneShort')}`;
  const primaryPeekTarget = activeItems[0] ?? completedItems[0] ?? null;
  const isPrimaryPeeking = Boolean(
    primaryPeekTarget && openSessionIds?.has(primaryPeekTarget.sessionId),
  );

  if (isDocked) {
    return (
      <div
        data-testid="live-delegation-dock"
        data-variant="docked"
        className={cn(
          '@container relative w-full border-b border-border-subtle bg-paper-inset/75',
          className,
        )}
      >
        {isOpen && (
          <div
            ref={popoverHostRef}
            className="absolute inset-x-0 bottom-[calc(100%+6px)] z-[var(--z-overlay)] flex justify-center px-1"
          >
            <LiveDelegationPopover
              id={popoverId}
              delegations={delegations}
              openSessionIds={openSessionIds}
              highlightedIndex={safeHighlightedIndex}
              scrollHighlightSeq={scrollHighlightSeq}
              showEarlierCompleted={showEarlierCompleted}
              onToggleShowEarlierCompleted={() => {
                setShowEarlierCompleted(true);
              }}
              onHighlightIndexChange={setHighlightedIndex}
              onSelectDelegation={handleSelect}
              onOpenFullSession={handleOpenFull}
              onReviewDecision={handleReview}
              onDismissDelegation={
                onDismissDelegation ? handleDismiss : undefined
              }
              onClearCompleted={
                onClearCompleted ? handleClearCompleted : undefined
              }
            />
          </div>
        )}

        <div
          ref={triggerWrapRef}
          className="flex h-8 w-full min-w-0 items-center justify-between gap-2 px-3"
        >
          <button
            ref={triggerRef}
            type="button"
            data-testid="live-delegation-pill"
            data-variant="docked"
            data-state={isOpen ? 'open' : 'closed'}
            data-mode={allCompleted ? 'completed' : 'active'}
            aria-expanded={isOpen}
            aria-haspopup="dialog"
            aria-controls={isOpen ? popoverId : undefined}
            title={triggerTitle}
            onClick={handleToggle}
            className={cn(
              'ello-press inline-flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 text-left text-xs whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring',
              allCompleted
                ? 'font-normal text-muted-foreground hover:text-foreground'
                : 'font-medium text-foreground',
            )}
          >
            <span className="sr-only">{t('delegation.srPrefix')}</span>

            {allCompleted ? (
              <>
                <Check
                  aria-hidden="true"
                  className="size-3 shrink-0 text-success"
                  strokeWidth={2.4}
                />
                <span className="min-w-0 truncate tabular-nums">
                  <span className={fullQuietLabelClass}>
                    {fullAllDoneLabel}
                  </span>
                  <span aria-hidden="true" className={compactQuietLabelClass}>
                    {compactAllDoneLabel}
                  </span>
                </span>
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
                        name={
                          stripLeadingAtPrefix(peer.botName) ||
                          t('delegation.teammateFallback')
                        }
                        size="2xs"
                        className={cn('ring-1 ring-card', idx > 0 && '-ml-1')}
                      />
                    ))}
                  </span>
                )}

                <span className="inline-flex min-w-0 items-center gap-1.5 truncate tabular-nums">
                  {counts.running > 0 && (
                    <span className="inline-flex shrink-0 items-center gap-1.5 text-foreground">
                      <span
                        aria-hidden="true"
                        className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
                      />
                      <span>
                        {counts.running}
                        <span className={compactVerbClass}>
                          {' '}
                          {t('delegation.running')}
                        </span>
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
                          {counts.needsYou}
                          <span className={compactVerbClass}>
                            {' '}
                            {t('delegation.needsYou')}
                          </span>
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
                          {counts.failed}
                          <span className={compactVerbClass}>
                            {' '}
                            {t('delegation.failed')}
                          </span>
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

          <div className="flex shrink-0 items-center gap-1.5">
            {leadingSlot}

            {primaryPeekTarget && onSelectDelegation && !allCompleted && (
              <button
                type="button"
                data-delegation-secondary-action="true"
                data-testid="live-delegation-peek-toggle"
                onClick={() => {
                  handleSelect(primaryPeekTarget);
                }}
                className="ello-press inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-sm px-2 text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span>
                  {isPrimaryPeeking
                    ? pick({ zh: '同屏监工中', en: 'Peeking' })
                    : pick({ zh: '右侧监工', en: 'Peek' })}
                </span>
                <ArrowUpRight aria-hidden="true" className="size-3 shrink-0" />
              </button>
            )}

            {allCompleted && onClearCompleted && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-delegation-secondary-action="true"
                    data-testid="live-delegation-quiet-dismiss"
                    aria-label={t('delegation.dismissAllCompletedAria')}
                    onClick={handleClearCompleted}
                    className="ello-press inline-grid size-6 shrink-0 cursor-pointer place-items-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <X aria-hidden="true" className="size-3" />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">
                  {t('delegation.dismissCompletedTooltip')}
                </TooltipContent>
              </Tooltip>
            )}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div
      data-testid="live-delegation-dock"
      className={cn(
        '@container relative mx-auto w-full max-w-[600px]',
        className,
      )}
    >
      {isOpen && (
        <div
          ref={popoverHostRef}
          className="absolute inset-x-0 bottom-[calc(100%+8px)] z-[var(--z-overlay)] flex justify-center"
        >
          <LiveDelegationPopover
            id={popoverId}
            delegations={delegations}
            openSessionIds={openSessionIds}
            highlightedIndex={safeHighlightedIndex}
            scrollHighlightSeq={scrollHighlightSeq}
            showEarlierCompleted={showEarlierCompleted}
            onToggleShowEarlierCompleted={() => {
              setShowEarlierCompleted(true);
            }}
            onHighlightIndexChange={setHighlightedIndex}
            onSelectDelegation={handleSelect}
            onOpenFullSession={handleOpenFull}
            onReviewDecision={handleReview}
            onDismissDelegation={
              onDismissDelegation ? handleDismiss : undefined
            }
            onClearCompleted={
              onClearCompleted ? handleClearCompleted : undefined
            }
          />
        </div>
      )}

      <div className="flex w-full min-w-0 flex-nowrap items-center justify-center gap-2">
        {leadingSlot}

        {allCompleted ? (
          <div
            ref={triggerWrapRef}
            data-testid="live-delegation-pill-quiet-wrap"
            data-state={isOpen ? 'open' : 'closed'}
            className={cn(
              'group/quiet ello-enter-chip inline-flex h-7 max-w-full min-w-0 shrink items-center rounded-full border border-[color-mix(in_srgb,var(--foreground)_11%,transparent)] bg-transparent shadow-none transition-colors hover:border-border hover:bg-muted/60',
              isOpen && 'border-border bg-muted/60',
            )}
          >
            <button
              ref={triggerRef}
              type="button"
              data-testid="live-delegation-pill"
              data-state={isOpen ? 'open' : 'closed'}
              data-mode="completed"
              aria-expanded={isOpen}
              aria-haspopup="dialog"
              aria-controls={isOpen ? popoverId : undefined}
              title={triggerTitle}
              onClick={handleToggle}
              className={cn(
                'ello-press inline-flex h-full min-w-0 cursor-pointer items-center gap-1.5 pr-2 pl-2.5 text-xs font-normal whitespace-nowrap text-muted-foreground transition-colors group-hover/quiet:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                onClearCompleted ? 'rounded-l-full' : 'rounded-full pr-2.5',
                isOpen && 'text-foreground',
              )}
            >
              <span className="sr-only">{t('delegation.srPrefix')}</span>
              <Check
                aria-hidden="true"
                className="size-3 shrink-0 text-success/75 transition-colors group-hover/quiet:text-success"
                strokeWidth={2.4}
              />
              <span className="min-w-0 truncate tabular-nums">
                <span className={fullQuietLabelClass}>{fullAllDoneLabel}</span>
                <span aria-hidden="true" className={compactQuietLabelClass}>
                  {compactAllDoneLabel}
                </span>
              </span>
              <span
                aria-hidden="true"
                className="inline-flex shrink-0 text-muted-foreground"
              >
                {isOpen ? (
                  <ChevronDown className="size-3" />
                ) : (
                  <ChevronUp className="size-3" />
                )}
              </span>
            </button>

            {onClearCompleted && (
              <>
                <span
                  aria-hidden="true"
                  className="h-3 w-px shrink-0 bg-[color-mix(in_srgb,var(--foreground)_11%,transparent)]"
                />
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-delegation-secondary-action="true"
                      data-testid="live-delegation-quiet-dismiss"
                      aria-label={t('delegation.dismissAllCompletedAria')}
                      onClick={handleClearCompleted}
                      className="ello-press inline-grid h-full w-6.5 shrink-0 cursor-pointer place-items-center rounded-r-full text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <X aria-hidden="true" className="size-3" />
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="top">
                    {t('delegation.dismissCompletedTooltip')}
                  </TooltipContent>
                </Tooltip>
              </>
            )}
          </div>
        ) : (
          <div ref={triggerWrapRef} className="inline-flex max-w-full min-w-0">
            <button
              ref={triggerRef}
              type="button"
              data-testid="live-delegation-pill"
              data-state={isOpen ? 'open' : 'closed'}
              data-mode="active"
              aria-expanded={isOpen}
              aria-haspopup="dialog"
              aria-controls={isOpen ? popoverId : undefined}
              title={triggerTitle}
              onClick={handleToggle}
              className={cn(
                'ello-press ello-enter-chip inline-flex h-8 max-w-full min-w-0 shrink cursor-pointer items-center gap-1.5 rounded-full border border-border bg-popover pr-2.5 pl-2 text-xs font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:border-[color-mix(in_srgb,var(--foreground)_24%,var(--border))] focus-visible:outline-2 focus-visible:outline-ring @[520px]:gap-2',
                isOpen &&
                  'border-[color-mix(in_srgb,var(--foreground)_26%,var(--border))]',
              )}
            >
              <span className="sr-only">{t('delegation.srPrefix')}</span>

              {stackedAvatars.length > 0 && (
                <span
                  aria-hidden="true"
                  data-testid="live-delegation-avatar-stack"
                  className={cn(
                    'shrink-0 items-center',
                    hasCoexistingPill
                      ? 'hidden @[420px]:inline-flex'
                      : 'inline-flex',
                  )}
                >
                  {stackedAvatars.map((peer, idx) => (
                    <BotAvatar
                      key={peer.id}
                      botId={peer.botId}
                      avatar={peer.botAvatar}
                      name={
                        stripLeadingAtPrefix(peer.botName) ||
                        t('delegation.teammateFallback')
                      }
                      size="2xs"
                      className={cn('ring-2 ring-popover', idx > 0 && '-ml-1')}
                    />
                  ))}
                </span>
              )}

              <span className="inline-flex min-w-0 items-center gap-1.5 truncate tabular-nums">
                {counts.running > 0 && (
                  <span className="inline-flex shrink-0 items-center gap-1 text-popover-foreground @[520px]:gap-1.5">
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
                    />
                    <span>
                      {counts.running}
                      <span className={compactVerbClass}>
                        {' '}
                        {t('delegation.running')}
                      </span>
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
                    <span className="inline-flex shrink-0 items-center gap-1 text-warning @[520px]:gap-1.5">
                      <span
                        aria-hidden="true"
                        className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                      />
                      <span>
                        {counts.needsYou}
                        <span className={compactVerbClass}>
                          {' '}
                          {t('delegation.needsYou')}
                        </span>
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
                    <span className="inline-flex shrink-0 items-center gap-1 text-destructive @[520px]:gap-1.5">
                      <span
                        aria-hidden="true"
                        className="size-1.5 shrink-0 rounded-full bg-destructive"
                      />
                      <span>
                        {counts.failed}
                        <span className={compactVerbClass}>
                          {' '}
                          {t('delegation.failed')}
                        </span>
                      </span>
                    </span>
                  </>
                )}
              </span>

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
        )}
      </div>
    </div>
  );
}
