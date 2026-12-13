import {
  AlertCircle,
  ArrowLeft,
  Check,
  ChevronDown,
  ChevronRight,
  Info,
  Search,
  Zap,
} from 'lucide-react';
import {
  type KeyboardEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import {
  computeFlyoutLayout,
  computeFlyoutTop,
  FLYOUT_ESTIMATED_HEIGHT,
  isRowVisibleInScrollContainer,
  type FlyoutLayoutMode,
} from './flyout-position';

import { usePaneActive } from '@/components/layouts';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { HarnessId, ReasoningEffort } from '@/lib/api';
import {
  defaultEffortForModel,
  emptyHarnessCapabilities,
  HARNESS_UI_META,
  normalizeEffortForCapability,
  resolveModelCapability,
  type CapabilityEffortLevel,
  type ComposerModelSelection,
  type HarnessCapabilitySchema,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import type { MessageKey } from '@/lib/i18n';
import { cn } from '@/utils/cn';

export type ModelSelection = ComposerModelSelection;

export interface ModelPickerPopoverProps {
  /** 当前 Bot 绑定的 Harness 引擎（仅展示该引擎下的模型，不提供 Harness 切换）。 */
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  ultracode?: boolean;
  disabled?: boolean;
  /** 可选自定义能力目录（默认消费内置四引擎 Schema）。 */
  catalog?: Record<HarnessId, HarnessCapabilitySchema>;
  /** 可选按模型 ID/名称独立保存的思考强度映射，避免模型间 effort 互相污染。 */
  effortByModel?: Readonly<Record<string, ReasoningEffort>>;
  onChange: (next: ModelSelection) => void;
  /** 仅用于 Storybook/测试默认展开主弹层。 */
  defaultOpen?: boolean;
  /** 仅用于 Storybook/测试默认展开指定模型的右侧思考强度浮层。 */
  defaultFlyoutModel?: string;
}

function effortLabelKey(level: CapabilityEffortLevel): MessageKey {
  switch (level) {
    case 'none':
    case 'minimal':
      return 'composer.effortDefault';
    case 'low':
      return 'composer.effortLow';
    case 'medium':
      return 'composer.effortMedium';
    case 'high':
      return 'composer.effortHigh';
    case 'xhigh':
      return 'composer.effortXHigh';
    case 'max':
    case 'ultra':
      return 'composer.effortMax';
    case 'ultracode':
      return 'composer.ultracode';
  }
}

function selectableEfforts(
  item: ModelCapabilitySchema,
): readonly ReasoningEffort[] {
  return item.effort_levels.filter(
    (level): level is ReasoningEffort => level !== 'ultracode',
  );
}

function hasFlyoutOptions(item: ModelCapabilitySchema): boolean {
  if (!item.available) return true;
  return selectableEfforts(item).length > 0 || item.fast || item.ultracode;
}

/**
 * Antigravity 风格极简单列模型选择器 + 右侧悬浮思考强度二级浮层：
 * 仅展示当前 Bot 所属 Harness 的模型，不含 Harness 切换、Usage、Upgrade 或 New 标签；
 * 鼠标悬浮（或方向键 `→`）展开右侧 `Thinking effort` 独立浮层，并带悬浮桥接容错与视口边界翻转。
 */
export function ModelPickerPopover({
  engine,
  model,
  effort,
  fast,
  ultracode = false,
  disabled = false,
  catalog: catalogProp,
  effortByModel,
  onChange,
  defaultOpen = false,
  defaultFlyoutModel,
}: ModelPickerPopoverProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const catalog = useMemo(
    () => catalogProp ?? emptyHarnessCapabilities(),
    [catalogProp],
  );
  const [open, setOpen] = useState(defaultOpen);
  const [searchQuery, setSearchQuery] = useState('');
  const [localEffortByModel, setLocalEffortByModel] = useState<
    Record<string, ReasoningEffort>
  >(() => (effortByModel ? { ...effortByModel } : {}));
  const [flyoutModelId, setFlyoutModelId] = useState<string | null>(() => {
    if (!defaultOpen || !defaultFlyoutModel) return null;
    const match = catalog[engine].models.find(
      (item) =>
        item.id === defaultFlyoutModel || item.name === defaultFlyoutModel,
    );
    return match?.id ?? null;
  });
  const [flyoutSide, setFlyoutSide] = useState<FlyoutLayoutMode>('right');
  const [flyoutTop, setFlyoutTop] = useState(0);

  const contentRef = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const flyoutRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const rowRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const flyoutItemRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const closeTimerRef = useRef<number | null>(null);
  const focusFlyoutRafRef = useRef<number | null>(null);

  const allModels = useMemo<readonly ModelCapabilitySchema[]>(
    () => catalog[engine].models,
    [catalog, engine],
  );
  const showSearch = allModels.length >= 8;
  const models = useMemo<readonly ModelCapabilitySchema[]>(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!showSearch || !q) return allModels;
    return allModels.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.id.toLowerCase().includes(q),
    );
  }, [allModels, searchQuery, showSearch]);

  // 展开时对称递增 nativeBrowserOccludedCount，避让右侧 Electron 原生 WebContentsView
  useNativeBrowserOcclusion(open);

  // 切页失活自动收起
  useEffect(() => {
    if (!paneActive) {
      setOpen(false);
      setFlyoutModelId(null);
      setSearchQuery('');
    }
  }, [paneActive]);

  const currentCapability = useMemo(
    () => resolveModelCapability(catalog, engine, model),
    [catalog, engine, model],
  );

  const flyoutModel = useMemo(
    () => models.find((item) => item.id === flyoutModelId) ?? null,
    [flyoutModelId, models],
  );

  /** 解析指定模型独立的生效思考强度：绝不把当前选中模型的 effort 污染到其他模型。 */
  const resolveModelEffort = useCallback(
    (item: ModelCapabilitySchema): ReasoningEffort => {
      if (item.id === model || item.name === model) {
        return normalizeEffortForCapability(effort, item);
      }
      const controlled = effortByModel?.[item.id] ?? effortByModel?.[item.name];
      if (controlled !== undefined) {
        return normalizeEffortForCapability(controlled, item);
      }
      const saved = localEffortByModel[item.id];
      if (saved !== undefined) {
        return normalizeEffortForCapability(saved, item);
      }
      return defaultEffortForModel(item);
    },
    [effort, effortByModel, localEffortByModel, model],
  );

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const clearFocusFlyoutRaf = useCallback(() => {
    if (focusFlyoutRafRef.current !== null) {
      window.cancelAnimationFrame(focusFlyoutRafRef.current);
      focusFlyoutRafRef.current = null;
    }
  }, []);

  useEffect(
    () => () => {
      clearCloseTimer();
      clearFocusFlyoutRaf();
    },
    [clearCloseTimer, clearFocusFlyoutRaf],
  );

  const updateFlyoutPosition = useCallback(
    (
      targetModelId: string | null,
      options?: { closeIfOutOfView?: boolean },
    ) => {
      if (!targetModelId) return;
      const containerEl = contentRef.current;
      if (!containerEl) return;

      const targetIdx = models.findIndex((item) => item.id === targetModelId);
      const rowEl = targetIdx >= 0 ? rowRefs.current[targetIdx] : null;
      if (!rowEl) return;

      const rowRect = rowEl.getBoundingClientRect();
      const menuEl = menuRef.current;
      if (options?.closeIfOutOfView && menuEl) {
        const menuRect = menuEl.getBoundingClientRect();
        if (
          !isRowVisibleInScrollContainer(
            rowRect.top,
            rowRect.bottom,
            menuRect.top,
            menuRect.bottom,
          )
        ) {
          setFlyoutModelId(null);
          return;
        }
      }

      const containerRect = containerEl.getBoundingClientRect();
      const nextSide = computeFlyoutLayout(
        containerRect.left,
        containerRect.right,
        window.innerWidth,
      );
      setFlyoutSide((prev) => (prev === nextSide ? prev : nextSide));
      if (nextSide === 'inline') {
        return;
      }

      // 优先读取未受 CSS transform 缩放影响的真实布局高度 offsetHeight，避免入场 scale 动画首帧算偏 flyoutTop
      const measuredFlyoutHeight =
        (flyoutRef.current?.offsetHeight ||
          flyoutRef.current?.getBoundingClientRect().height) ??
        0;
      const containerHeight = containerRect.bottom - containerRect.top;
      if (containerHeight <= 0 && measuredFlyoutHeight <= 0) {
        return;
      }

      const flyoutHeight =
        measuredFlyoutHeight > 0
          ? measuredFlyoutHeight
          : FLYOUT_ESTIMATED_HEIGHT;
      const nextTop = computeFlyoutTop({
        containerTop: containerRect.top,
        containerBottom: containerRect.bottom,
        containerBorderTop: containerEl.clientTop,
        rowTop: rowRect.top,
        flyoutHeight,
        viewportHeight: window.innerHeight,
      });
      setFlyoutTop((prev) => (prev === nextTop ? prev : nextTop));
    },
    [models],
  );

  useLayoutEffect(() => {
    if (!open || !flyoutModelId) return;
    updateFlyoutPosition(flyoutModelId);
    const rafId = window.requestAnimationFrame(() => {
      updateFlyoutPosition(flyoutModelId);
    });
    return () => {
      window.cancelAnimationFrame(rafId);
    };
  }, [flyoutModelId, open, updateFlyoutPosition]);

  useEffect(() => {
    if (!open || !flyoutModelId) return;
    const handleResize = () => {
      updateFlyoutPosition(flyoutModelId);
    };
    window.addEventListener('resize', handleResize);
    return () => {
      window.removeEventListener('resize', handleResize);
    };
  }, [flyoutModelId, open, updateFlyoutPosition]);

  const handleMenuScroll = useCallback(() => {
    if (!flyoutModelId) return;
    updateFlyoutPosition(flyoutModelId, { closeIfOutOfView: true });
  }, [flyoutModelId, updateFlyoutPosition]);

  const openFlyoutFor = useCallback(
    (item: ModelCapabilitySchema) => {
      clearCloseTimer();
      if (!hasFlyoutOptions(item)) {
        setFlyoutModelId(null);
        return;
      }
      updateFlyoutPosition(item.id);
      setFlyoutModelId(item.id);
    },
    [clearCloseTimer, updateFlyoutPosition],
  );

  const scheduleCloseFlyout = useCallback(() => {
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      setFlyoutModelId(null);
    }, 150);
  }, [clearCloseTimer]);

  const handleOpenChange = (nextOpen: boolean) => {
    clearCloseTimer();
    clearFocusFlyoutRaf();
    setOpen(nextOpen);
    if (!nextOpen) {
      setFlyoutModelId(null);
      setSearchQuery('');
    }
  };

  const selectModelWithOptions = (
    target: ModelCapabilitySchema,
    overrides?: {
      effort?: ReasoningEffort;
      fast?: boolean;
      ultracode?: boolean;
    },
  ) => {
    if (!target.available) return;
    const nextEffort =
      overrides?.effort !== undefined
        ? normalizeEffortForCapability(overrides.effort, target)
        : resolveModelEffort(target);
    const nextFast = target.fast ? (overrides?.fast ?? fast) : false;
    const nextUltracode = target.ultracode
      ? (overrides?.ultracode ?? ultracode)
      : false;
    setLocalEffortByModel((prev) => {
      const updated: Record<string, ReasoningEffort> = { ...prev };
      if (currentCapability && currentCapability.id !== target.id) {
        updated[currentCapability.id] = normalizeEffortForCapability(
          effort,
          currentCapability,
        );
      }
      updated[target.id] = nextEffort;
      return updated;
    });
    onChange({
      model: target.id,
      effort: nextEffort,
      fast: nextFast,
      ultracode: nextUltracode,
      engine: target.harness,
    });
    handleOpenChange(false);
    triggerRef.current?.focus();
  };

  const switchToFallback = (target: ModelCapabilitySchema) => {
    if (!target.fallback_model) return;
    const fallbackTarget = resolveModelCapability(
      catalog,
      target.harness,
      target.fallback_model,
    );
    if (fallbackTarget && fallbackTarget.available) {
      selectModelWithOptions(fallbackTarget);
    }
  };

  const focusModelRow = (index: number) => {
    if (models.length === 0) return;
    const normalized =
      ((index % models.length) + models.length) % models.length;
    const targetRow = rowRefs.current[normalized];
    targetRow?.scrollIntoView({ block: 'nearest' });
    targetRow?.focus();
  };

  const handleMainMenuKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (models.length === 0) return;
    const activeEl = document.activeElement;
    const currentIdx = rowRefs.current.findIndex((el) => el === activeEl);

    if (event.key === 'ArrowDown') {
      event.preventDefault();
      focusModelRow(currentIdx < 0 ? 0 : currentIdx + 1);
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      focusModelRow(currentIdx < 0 ? models.length - 1 : currentIdx - 1);
      return;
    }
    if (event.key === 'Home') {
      event.preventDefault();
      focusModelRow(0);
      return;
    }
    if (event.key === 'End') {
      event.preventDefault();
      focusModelRow(models.length - 1);
      return;
    }
    if (
      (event.key === 'ArrowRight' &&
        (flyoutSide === 'right' || flyoutSide === 'inline')) ||
      (event.key === 'ArrowLeft' && flyoutSide === 'left')
    ) {
      const target = models[currentIdx];
      if (target && hasFlyoutOptions(target)) {
        event.preventDefault();
        openFlyoutFor(target);
        clearFocusFlyoutRaf();
        focusFlyoutRafRef.current = window.requestAnimationFrame(() => {
          focusFlyoutRafRef.current = null;
          flyoutItemRefs.current[0]?.focus();
        });
      }
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      handleOpenChange(false);
      triggerRef.current?.focus();
    }
  };

  const handleFlyoutKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const items = flyoutItemRefs.current.filter(
      (el): el is HTMLButtonElement => el !== null,
    );
    if (items.length === 0) return;
    const currentIdx = items.findIndex((el) => el === document.activeElement);

    if (event.key === 'ArrowDown') {
      event.preventDefault();
      items[(currentIdx + 1 + items.length) % items.length]?.focus();
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      items[(currentIdx - 1 + items.length) % items.length]?.focus();
      return;
    }
    if (
      (event.key === 'ArrowLeft' &&
        (flyoutSide === 'right' || flyoutSide === 'inline')) ||
      (event.key === 'ArrowRight' && flyoutSide === 'left')
    ) {
      event.preventDefault();
      const idx = models.findIndex((item) => item.id === flyoutModelId);
      setFlyoutModelId(null);
      if (idx >= 0) rowRefs.current[idx]?.focus();
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      handleOpenChange(false);
      triggerRef.current?.focus();
    }
  };

  const triggerUnavailable = currentCapability?.available === false;
  const triggerEffortText = ultracode
    ? t('composer.ultracode')
    : t(effortLabelKey(effort));
  const flyoutEfforts = flyoutModel ? selectableEfforts(flyoutModel) : [];

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <button
          ref={triggerRef}
          type="button"
          disabled={disabled}
          aria-haspopup="menu"
          aria-expanded={open}
          data-testid="model-picker-trigger"
          className={cn(
            'ello-composer-model-trigger inline-flex h-7 max-w-[260px] min-w-0 shrink items-center gap-1.5 overflow-hidden rounded-md px-2 text-xs text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50',
            triggerUnavailable && 'text-destructive',
          )}
        >
          <span className="sr-only">{t('composer.model')}:</span>{' '}
          <span className="min-w-0 flex-1 truncate text-left font-medium">
            {currentCapability?.name ?? model}
          </span>{' '}
          {triggerUnavailable ? (
            <span className="shrink-0 rounded-sm bg-destructive/12 px-1 py-0.25 text-2xs font-medium text-destructive">
              ({t('composer.unavailable')})
            </span>
          ) : (
            <span className="ello-composer-model-effort shrink-0 text-xs text-muted-foreground">
              {triggerEffortText}
            </span>
          )}
          {fast && !triggerUnavailable && (
            <Zap
              aria-hidden
              className="size-3 shrink-0 text-muted-foreground"
            />
          )}
          <ChevronDown
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        </button>
      </PopoverTrigger>

      <PopoverContent
        ref={contentRef}
        side="top"
        align="start"
        sideOffset={8}
        collisionPadding={8}
        onMouseLeave={scheduleCloseFlyout}
        onMouseEnter={clearCloseTimer}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          menuRef.current?.focus();
        }}
        className="relative w-[276px] max-w-[calc(100vw-16px)] overflow-visible rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
      >
        <div>
          {flyoutSide === 'inline' && flyoutModel ? (
            <div
              ref={flyoutRef}
              data-testid="thinking-effort-flyout"
              data-flyout-side="inline"
              data-flyout-model={flyoutModel.id}
            >
              <div className="mb-1 flex items-center gap-1.5 border-b border-border px-1.5 pb-1.5">
                <button
                  type="button"
                  aria-label={t('composer.backToModels')}
                  data-testid="model-inline-back"
                  onClick={() => {
                    setFlyoutModelId(null);
                    menuRef.current?.focus();
                  }}
                  className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ArrowLeft aria-hidden className="size-3.5" />
                </button>
                <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                  {flyoutModel.name}
                </span>
              </div>
              {!flyoutModel.available ? (
                <div
                  role="alert"
                  className="flex flex-col gap-1.5 p-1.5 text-xs"
                >
                  <div className="flex items-center gap-1 font-medium text-destructive">
                    <AlertCircle aria-hidden className="size-3.5 shrink-0" />
                    <span>{t('composer.unavailable')}</span>
                  </div>
                  {flyoutModel.unavailableReason && (
                    <p className="text-2xs leading-snug text-muted-foreground">
                      {flyoutModel.unavailableReason}
                    </p>
                  )}
                  {flyoutModel.fallback_model && (
                    <button
                      ref={(el) => {
                        flyoutItemRefs.current = el ? [el] : [];
                      }}
                      type="button"
                      onClick={() => {
                        switchToFallback(flyoutModel);
                      }}
                      className="mt-1 inline-flex min-h-7 w-full items-center justify-center rounded-md bg-primary px-2 py-1 text-center text-2xs leading-tight font-medium text-primary-foreground transition-colors duration-[120ms] hover:bg-primary/90 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring"
                    >
                      {t('composer.switchFallback', {
                        model: flyoutModel.fallback_model,
                      })}
                    </button>
                  )}
                </div>
              ) : (
                <div
                  role="menu"
                  aria-label={t('composer.thinkingEffort')}
                  onKeyDown={handleFlyoutKeyDown}
                  className="flex flex-col gap-0.5"
                >
                  {(() => {
                    flyoutItemRefs.current = [];
                    let refIdx = 0;
                    const isSameModel =
                      flyoutModel.id === model || flyoutModel.name === model;
                    const flyoutActiveEffort = resolveModelEffort(flyoutModel);

                    return (
                      <>
                        {flyoutEfforts.map((level) => {
                          const checked =
                            level === flyoutActiveEffort &&
                            !(isSameModel && ultracode);
                          const slot = refIdx++;
                          return (
                            <button
                              key={level}
                              ref={(el) => {
                                flyoutItemRefs.current[slot] = el;
                              }}
                              type="button"
                              role="menuitemradio"
                              aria-checked={checked}
                              data-effort-level={level}
                              onClick={() => {
                                selectModelWithOptions(flyoutModel, {
                                  effort: level,
                                  ultracode: false,
                                });
                              }}
                              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-sm font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                            >
                              <span>{t(effortLabelKey(level))}</span>
                              {checked && (
                                <Check
                                  aria-hidden
                                  className="size-4 shrink-0 text-foreground"
                                />
                              )}
                            </button>
                          );
                        })}
                        {(flyoutModel.fast || flyoutModel.ultracode) && (
                          <div
                            role="separator"
                            className="my-1 border-t border-border"
                          />
                        )}
                        {flyoutModel.fast &&
                          (() => {
                            const checked = isSameModel && fast;
                            const slot = refIdx++;
                            return (
                              <button
                                key="flag-fast"
                                ref={(el) => {
                                  flyoutItemRefs.current[slot] = el;
                                }}
                                type="button"
                                role="menuitemcheckbox"
                                aria-checked={checked}
                                data-capability-flag="fast"
                                onClick={() => {
                                  selectModelWithOptions(flyoutModel, {
                                    fast: isSameModel ? !fast : true,
                                  });
                                }}
                                className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                              >
                                <span className="flex items-center gap-1.5">
                                  <Zap
                                    aria-hidden
                                    className="size-3.5 shrink-0 text-muted-foreground"
                                  />
                                  <span>{t('composer.fast')}</span>
                                </span>
                                {checked && (
                                  <Check
                                    aria-hidden
                                    className="size-3.5 shrink-0 text-foreground"
                                  />
                                )}
                              </button>
                            );
                          })()}
                        {flyoutModel.ultracode &&
                          (() => {
                            const checked = isSameModel && ultracode;
                            const slot = refIdx++;
                            return (
                              <button
                                key="flag-ultracode"
                                ref={(el) => {
                                  flyoutItemRefs.current[slot] = el;
                                }}
                                type="button"
                                role="menuitemcheckbox"
                                aria-checked={checked}
                                data-capability-flag="ultracode"
                                onClick={() => {
                                  selectModelWithOptions(flyoutModel, {
                                    ultracode: isSameModel ? !ultracode : true,
                                  });
                                }}
                                className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                              >
                                <span>{t('composer.ultracode')}</span>
                                {checked && (
                                  <Check
                                    aria-hidden
                                    className="size-3.5 shrink-0 text-foreground"
                                  />
                                )}
                              </button>
                            );
                          })()}
                      </>
                    );
                  })()}
                </div>
              )}
            </div>
          ) : (
            <>
              <div className="px-2.5 pt-1 pb-1.5 text-xs font-medium text-muted-foreground">
                {t('composer.model')}
              </div>

              {showSearch && (
                <div className="relative mb-1.5 px-1">
                  <Search
                    aria-hidden
                    className="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-muted-foreground"
                  />
                  <input
                    type="text"
                    value={searchQuery}
                    onChange={(event) => {
                      setSearchQuery(event.target.value);
                    }}
                    placeholder={t('composer.searchModels', {
                      harness: HARNESS_UI_META[engine].short,
                    })}
                    aria-label={t('composer.searchModels', {
                      harness: HARNESS_UI_META[engine].short,
                    })}
                    data-testid="model-picker-search"
                    className="h-7 w-full rounded-[6px] border border-border bg-background pr-2 pl-7 text-xs text-foreground placeholder:text-muted-foreground focus:border-ring focus:outline-none"
                  />
                </div>
              )}

              <div
                ref={menuRef}
                tabIndex={-1}
                role="menu"
                aria-label={t('composer.model')}
                data-testid="model-picker-menu"
                onKeyDown={handleMainMenuKeyDown}
                onScroll={handleMenuScroll}
                className="flex max-h-[min(360px,calc(100vh-140px),calc(var(--radix-popover-content-available-height,100vh)-44px))] flex-col gap-0.5 overflow-y-auto overscroll-contain outline-none"
              >
                {models.length === 0 ? (
                  <p
                    role="presentation"
                    className="px-2.5 py-4 text-center text-xs text-muted-foreground"
                  >
                    {t('composer.noModels')}
                  </p>
                ) : (
                  models.map((item, idx) => {
                    const selected = item.id === model || item.name === model;
                    const isFlyoutTarget = flyoutModelId === item.id;
                    const itemEfforts = selectableEfforts(item);
                    const showChevron = hasFlyoutOptions(item);
                    const effectiveEffort = selected
                      ? ultracode
                        ? t('composer.ultracode')
                        : t(effortLabelKey(resolveModelEffort(item)))
                      : itemEfforts.length > 0
                        ? t(effortLabelKey(resolveModelEffort(item)))
                        : null;

                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          rowRefs.current[idx] = el;
                        }}
                        type="button"
                        role="menuitemradio"
                        aria-checked={selected}
                        aria-disabled={!item.available}
                        aria-haspopup={showChevron ? 'menu' : undefined}
                        aria-expanded={showChevron ? isFlyoutTarget : undefined}
                        data-model-id={item.id}
                        onMouseEnter={() => {
                          if (flyoutSide !== 'inline') {
                            openFlyoutFor(item);
                          }
                        }}
                        onFocus={() => {
                          if (flyoutSide !== 'inline') {
                            openFlyoutFor(item);
                          }
                        }}
                        onClick={() => {
                          const containerEl = contentRef.current;
                          const currentLayout = containerEl
                            ? computeFlyoutLayout(
                                containerEl.getBoundingClientRect().left,
                                containerEl.getBoundingClientRect().right,
                                window.innerWidth,
                              )
                            : flyoutSide;
                          if (
                            currentLayout === 'inline' &&
                            hasFlyoutOptions(item)
                          ) {
                            setFlyoutSide('inline');
                            setFlyoutModelId(item.id);
                            return;
                          }
                          if (!item.available) {
                            openFlyoutFor(item);
                            return;
                          }
                          selectModelWithOptions(item);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2 rounded-[6px] px-2.5 py-2 text-left text-sm transition-colors duration-[120ms] focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                          isFlyoutTarget || selected
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/70',
                          !item.available && 'text-muted-foreground',
                        )}
                      >
                        <span className="min-w-0 truncate font-medium">
                          {item.name}
                        </span>

                        {!item.available ? (
                          <span className="shrink-0 text-2xs font-medium text-destructive">
                            ({t('composer.unavailable')})
                          </span>
                        ) : (
                          effectiveEffort && (
                            <span className="shrink-0 text-xs text-muted-foreground">
                              {effectiveEffort}
                            </span>
                          )
                        )}

                        {showChevron && (
                          <ChevronRight
                            aria-hidden
                            className="ml-auto size-3.5 shrink-0 text-muted-foreground"
                          />
                        )}
                      </button>
                    );
                  })
                )}
              </div>

              {/* 右侧独立悬浮 Thinking effort 二级浮层（随悬浮/聚焦行动态垂直对齐，并受主菜单与视口上下边界 clamp，带透明桥接垫片防止对角线移入误关闭） */}
              {flyoutModel && flyoutSide !== 'inline' && (
                <div
                  ref={flyoutRef}
                  data-testid="thinking-effort-flyout"
                  data-flyout-side={flyoutSide}
                  data-flyout-model={flyoutModel.id}
                  onMouseEnter={clearCloseTimer}
                  style={{ top: `${flyoutTop}px` }}
                  className={cn(
                    'absolute z-50',
                    flyoutSide === 'right'
                      ? 'left-full pl-1.5'
                      : 'right-full pr-1.5',
                  )}
                >
                  <div
                    data-flyout-side={flyoutSide}
                    className="ello-enter-popover max-h-[min(320px,calc(100vh-110px))] w-[192px] overflow-y-auto rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
                  >
                    {!flyoutModel.available ? (
                      <div
                        role="alert"
                        className="flex flex-col gap-1.5 p-1.5 text-xs"
                      >
                        <div className="flex items-center gap-1 font-medium text-destructive">
                          <AlertCircle
                            aria-hidden
                            className="size-3.5 shrink-0"
                          />
                          <span>{t('composer.unavailable')}</span>
                        </div>
                        {flyoutModel.unavailableReason && (
                          <p className="text-2xs leading-snug text-muted-foreground">
                            {flyoutModel.unavailableReason}
                          </p>
                        )}
                        {flyoutModel.fallback_model && (
                          <button
                            ref={(el) => {
                              flyoutItemRefs.current = el ? [el] : [];
                            }}
                            type="button"
                            onClick={() => {
                              switchToFallback(flyoutModel);
                            }}
                            className="mt-1 inline-flex min-h-7 w-full items-center justify-center rounded-md bg-primary px-2 py-1 text-center text-2xs leading-tight font-medium text-primary-foreground transition-colors duration-[120ms] hover:bg-primary/90 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring"
                          >
                            {t('composer.switchFallback', {
                              model: flyoutModel.fallback_model,
                            })}
                          </button>
                        )}
                      </div>
                    ) : (
                      <>
                        <div className="flex items-center justify-between gap-2 px-2.5 pt-1 pb-1.5">
                          <span className="text-xs font-medium text-muted-foreground">
                            {t('composer.thinkingEffort')}
                          </span>
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <button
                                type="button"
                                tabIndex={-1}
                                aria-label={t('composer.thinkingEffortHint')}
                                className="inline-flex size-4 shrink-0 items-center justify-center rounded-full text-muted-foreground/80 transition-colors duration-[120ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <Info aria-hidden className="size-3.5" />
                              </button>
                            </TooltipTrigger>
                            <TooltipContent side="top" className="max-w-52">
                              {t('composer.thinkingEffortHint')}
                            </TooltipContent>
                          </Tooltip>
                        </div>

                        <div
                          role="menu"
                          aria-label={t('composer.thinkingEffort')}
                          onKeyDown={handleFlyoutKeyDown}
                          className="flex flex-col gap-0.5"
                        >
                          {(() => {
                            flyoutItemRefs.current = [];
                            let refIdx = 0;
                            const isSameModel =
                              flyoutModel.id === model ||
                              flyoutModel.name === model;
                            const flyoutActiveEffort =
                              resolveModelEffort(flyoutModel);

                            return (
                              <>
                                {flyoutEfforts.map((level) => {
                                  const checked =
                                    level === flyoutActiveEffort &&
                                    !(isSameModel && ultracode);
                                  const slot = refIdx++;
                                  return (
                                    <button
                                      key={level}
                                      ref={(el) => {
                                        flyoutItemRefs.current[slot] = el;
                                      }}
                                      type="button"
                                      role="menuitemradio"
                                      aria-checked={checked}
                                      data-effort-level={level}
                                      onClick={() => {
                                        selectModelWithOptions(flyoutModel, {
                                          effort: level,
                                          ultracode: false,
                                        });
                                      }}
                                      className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-2 text-left text-sm font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                                    >
                                      <span>{t(effortLabelKey(level))}</span>
                                      {checked && (
                                        <Check
                                          aria-hidden
                                          className="size-4 shrink-0 text-foreground"
                                        />
                                      )}
                                    </button>
                                  );
                                })}

                                {(flyoutModel.fast ||
                                  flyoutModel.ultracode) && (
                                  <div
                                    role="separator"
                                    className="my-1 border-t border-border"
                                  />
                                )}

                                {flyoutModel.fast &&
                                  (() => {
                                    const checked = isSameModel && fast;
                                    const slot = refIdx++;
                                    return (
                                      <button
                                        key="flag-fast"
                                        ref={(el) => {
                                          flyoutItemRefs.current[slot] = el;
                                        }}
                                        type="button"
                                        role="menuitemcheckbox"
                                        aria-checked={checked}
                                        data-capability-flag="fast"
                                        onClick={() => {
                                          selectModelWithOptions(flyoutModel, {
                                            fast: isSameModel ? !fast : true,
                                          });
                                        }}
                                        className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                                      >
                                        <span className="flex items-center gap-1.5">
                                          <Zap
                                            aria-hidden
                                            className={cn(
                                              'size-3.5 shrink-0',
                                              checked
                                                ? 'text-foreground'
                                                : 'text-muted-foreground',
                                            )}
                                          />
                                          <span>{t('composer.fast')}</span>
                                        </span>
                                        {checked && (
                                          <Check
                                            aria-hidden
                                            className="size-3.5 shrink-0 text-foreground"
                                          />
                                        )}
                                      </button>
                                    );
                                  })()}

                                {flyoutModel.ultracode &&
                                  (() => {
                                    const checked = isSameModel && ultracode;
                                    const slot = refIdx++;
                                    return (
                                      <button
                                        key="flag-ultracode"
                                        ref={(el) => {
                                          flyoutItemRefs.current[slot] = el;
                                        }}
                                        type="button"
                                        role="menuitemcheckbox"
                                        aria-checked={checked}
                                        data-capability-flag="ultracode"
                                        onClick={() => {
                                          selectModelWithOptions(flyoutModel, {
                                            ultracode: isSameModel
                                              ? !ultracode
                                              : true,
                                          });
                                        }}
                                        className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                                      >
                                        <span>{t('composer.ultracode')}</span>
                                        {checked && (
                                          <Check
                                            aria-hidden
                                            className="size-3.5 shrink-0 text-foreground"
                                          />
                                        )}
                                      </button>
                                    );
                                  })()}
                              </>
                            );
                          })()}
                        </div>
                      </>
                    )}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
