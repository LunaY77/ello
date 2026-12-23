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
  hasAnyKeyboardModifier,
  hasVisibleExternalOverlay,
  isAllDelegationsCompleted,
  isEditableKeyboardTarget,
  isElementInertOrHidden,
  isImeComposingKeyboardEvent,
  isToggleDelegationShortcutEvent,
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
import { getOverlaysState } from '@/store/overlays';
import { cn } from '@/utils/cn';

/**
 * 方案 1 底部活态脉搏胶囊与上弹清单容器（`LiveDelegationPill`）：
 * - 锚定于纯净 Composer 正上方 `8px`，通过 `@container` 容器查询与 `leadingSlot`
 *   （例如 `ScrolledAwayDecisionPill`）保持水平单行并排居中共存：宽度 `< 520px` 时自动收短次要文案，
 *   绝不折行叠罗汉且零横向溢出；
 * - 当委派清单为空时整颗胶囊完全隐藏不占空间；仅剩已完成项时收敛为安静绿勾胶囊；
 * - 展开/收起严格接入 `useNativeBrowserOcclusion(hasDelegations && isOpen)`，确保 Electron 原生
 *   `WebContentsView` 在打开时 +1 避让、关闭/空态或卸载时对称归 0；
 * - 完整键盘与安全守卫：
 *   - 拦截 `event.defaultPrevented`、前景弹窗（`getOverlaysState().dialog !== null` 与外部可见 dialog/menu/listbox/popper）、
 *     `[inert]`/`[hidden]`/`[aria-hidden="true"]` 后台保活子树、IME（`isComposing`/`Process`/`229`）与 `event.repeat`；
 *   - `Alt+Shift+D`（兼容 macOS `Option+Shift+D` `code === 'KeyD'`）展开/收起；
 *   - 展开态无修饰键 `↑`/`↓` 切换高亮（仅键盘导航触发 `scrollIntoView`）、`Esc` 关闭并归还焦点至胶囊；
 *   - 展开态 `Enter` 仅当焦点位于本胶囊/清单内部且非二级动作按钮时生效，绝不劫持同级 `leadingSlot` 或页面其他控件。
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
  const popoverHostRef = useRef<HTMLDivElement>(null);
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
    isOpen ? resolveInitialHighlight() : -1,
  );
  const [scrollHighlightSeq, setScrollHighlightSeq] = useState(0);
  const [prevIsOpen, setPrevIsOpen] = useState(isOpen);

  // 受控或非受控从关闭重新打开时，将高亮索引复位至初始/首项（不触发自动滚动）
  if (isOpen !== prevIsOpen) {
    setPrevIsOpen(isOpen);
    if (isOpen) {
      setHighlightedIndex(resolveInitialHighlight());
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

  // 列表长度缩减时确保高亮索引不越界
  const safeHighlightedIndex =
    isOpen && sortedDelegations.length > 0
      ? highlightedIndex >= 0 && highlightedIndex < sortedDelegations.length
        ? highlightedIndex
        : resolveInitialHighlight()
      : -1;

  const isNodeInsideOwnWidget = useCallback((node: EventTarget | null) => {
    if (!(node instanceof Node)) return false;
    const triggerEl = triggerRef.current;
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

  // 键盘交互：完整守卫前景弹窗、[inert]/隐藏态、defaultPrevented、修饰键、可编辑目标与 IME/repeat
  useEffect(() => {
    if (!hasDelegations) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented) return;
      if (isImeComposingKeyboardEvent(event)) return;
      if (event.repeat) return;

      const triggerEl = triggerRef.current;
      const popoverEl = popoverHostRef.current;

      // 后台保活页面（inert / hidden / aria-hidden）一律拦截全局快捷键
      if (isElementInertOrHidden(triggerEl)) return;

      // 前景弹窗或外部弹出菜单打开时，绝不穿透处理快捷键或抢夺焦点
      if (
        getOverlaysState().dialog !== null ||
        hasVisibleExternalOverlay([triggerEl, popoverEl])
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

      const count = sortedDelegations.length;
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
    isNodeInsideOwnWidget,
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

  const triggerTitle = isOpen
    ? pick({ zh: '收起本会话委派清单', en: 'Collapse session delegations' })
    : pick({ zh: '展开本会话委派清单', en: 'Expand session delegations' });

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
            delegations={sortedDelegations}
            activePeekId={activePeekId}
            highlightedIndex={safeHighlightedIndex}
            scrollHighlightSeq={scrollHighlightSeq}
            onHighlightIndexChange={setHighlightedIndex}
            onPeekDelegation={handlePeek}
            onOpenFullSession={handleOpenFull}
            onReviewDecision={handleReview}
          />
        </div>
      )}

      <div className="flex w-full min-w-0 flex-nowrap items-center justify-center gap-2">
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
            'ello-press ello-enter-chip inline-flex h-8 max-w-full min-w-0 shrink cursor-pointer items-center gap-1.5 rounded-full border border-border bg-popover text-xs font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:border-[color-mix(in_srgb,var(--foreground)_24%,var(--border))] focus-visible:outline-2 focus-visible:outline-ring @[520px]:gap-2',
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
              <span className="min-w-0 truncate tabular-nums">
                {counts.completed}{' '}
                <span className={compactVerbClass}>
                  {counts.completed === 1
                    ? pick({ zh: '项委派', en: 'delegation ' })
                    : pick({ zh: '项委派', en: 'delegations ' })}
                </span>
                {pick({ zh: '已完成', en: 'done' })}
              </span>
            </>
          ) : (
            <>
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
                        pick({ zh: '协作者', en: 'Teammate' })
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
                        {pick({ zh: ' 运行中', en: ' running' })}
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
                          {pick({ zh: ' 待确认', en: ' needs you' })}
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
                          {pick({ zh: ' 失败', en: ' failed' })}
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
      </div>
    </div>
  );
}
