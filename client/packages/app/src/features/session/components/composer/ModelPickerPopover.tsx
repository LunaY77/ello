import {
  AlertCircle,
  ArrowUpCircle,
  Check,
  ChevronDown,
  Cpu,
  Search,
  Star,
  Zap,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import { HarnessIcon } from '@/components/bot-avatar';
import { Kbd } from '@/components/ui/kbd';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, type HarnessId, type ReasoningEffort } from '@/lib/api';
import {
  CAPABILITY_EFFORT_LABELS,
  DEFAULT_HARNESS_CAPABILITIES,
  favoriteModelKey,
  formatContextWindow,
  listAllModelCapabilities,
  loadFavoriteModels,
  normalizeEffortForCapability,
  resolveModelCapability,
  saveFavoriteModels,
  type CapabilityEffortLevel,
  type HarnessCapabilitySchema,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface ModelSelection {
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  ultracode?: boolean;
  engine?: HarnessId;
}

export interface ModelPickerPopoverProps {
  /** 当前会话绑定的默认 Harness 引擎。 */
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  ultracode?: boolean;
  disabled?: boolean;
  /** 可选自定义能力目录（默认消费内置四引擎 Schema）。 */
  catalog?: Record<HarnessId, HarnessCapabilitySchema>;
  onChange: (next: ModelSelection) => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

type RailTab = 'favorites' | HarnessId;

/**
 * 动态三列模型与能力选择器（左栏 Favorites + Provider 轨｜中栏检索 + ⌘1–⌘9 + 不可用标注 + CLI 升级｜右栏 Schema 驱动能力面板）。
 */
export function ModelPickerPopover({
  engine,
  model,
  effort,
  fast,
  ultracode = false,
  disabled = false,
  catalog = DEFAULT_HARNESS_CAPABILITIES,
  onChange,
  defaultOpen = false,
}: ModelPickerPopoverProps) {
  const { t, pick } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const [rail, setRail] = useState<RailTab>(engine);
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(-1);
  const [favorites, setFavorites] = useState<string[]>(() =>
    loadFavoriteModels(),
  );
  const searchInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) {
      setRail(engine);
    }
  }, [engine, open]);

  const currentCapability = useMemo(
    () => resolveModelCapability(catalog, engine, model),
    [catalog, engine, model],
  );

  const visibleModels = useMemo<readonly ModelCapabilitySchema[]>(() => {
    const q = query.trim().toLowerCase();
    const sourceList: readonly ModelCapabilitySchema[] =
      rail === 'favorites'
        ? listAllModelCapabilities(catalog).filter((item) =>
            favorites.includes(favoriteModelKey(item.harness, item.name)),
          )
        : catalog[rail].models;

    if (!q) return sourceList;
    return sourceList.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.id.toLowerCase().includes(q) ||
        (item.routingGroup?.toLowerCase().includes(q) ?? false),
    );
  }, [catalog, favorites, query, rail]);

  const inspectedModel: ModelCapabilitySchema | null = useMemo(() => {
    if (activeIndex >= 0 && visibleModels[activeIndex]) {
      return visibleModels[activeIndex];
    }
    const matchingVisible = visibleModels.find((item) => item.name === model);
    return matchingVisible ?? currentCapability ?? visibleModels[0] ?? null;
  }, [activeIndex, currentCapability, model, visibleModels]);

  const activeHarnessSpec =
    rail === 'favorites' ? catalog[engine] : catalog[rail];

  const handleOpenChange = (nextOpen: boolean) => {
    setOpen(nextOpen);
    if (nextOpen) {
      setRail(engine);
      setActiveIndex(-1);
    } else {
      setQuery('');
      setActiveIndex(-1);
    }
  };

  const applyModelSelection = (target: ModelCapabilitySchema) => {
    if (!target.available) {
      // 不可用模型不静默切换；聚焦到右侧面板以便查看原因或一键切换备选模型。
      const idx = visibleModels.findIndex((item) => item.id === target.id);
      if (idx >= 0) setActiveIndex(idx);
      return;
    }
    const nextEffort = normalizeEffortForCapability(effort, target);
    const nextFast = target.fast ? fast : false;
    const nextUltracode = target.ultracode ? ultracode : false;
    onChange({
      model: target.name,
      effort: nextEffort,
      fast: nextFast,
      ultracode: nextUltracode,
      engine: target.harness,
    });
    handleOpenChange(false);
  };

  const toggleFavorite = (target: ModelCapabilitySchema) => {
    const favKey = favoriteModelKey(target.harness, target.name);
    const next = favorites.includes(favKey)
      ? favorites.filter((item) => item !== favKey)
      : [...favorites, favKey];
    setFavorites(next);
    saveFavoriteModels(next);
  };

  const handlePopoverKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const mod = event.metaKey || event.ctrlKey;
    // ⌘1–⌘9 快捷直选当前列表前 9 项
    if (mod && !event.shiftKey && !event.altKey) {
      const digit = Number(event.key);
      if (Number.isInteger(digit) && digit >= 1 && digit <= 9) {
        const picked = visibleModels[digit - 1];
        if (picked) {
          event.preventDefault();
          applyModelSelection(picked);
        }
        return;
      }
    }
    // ⇧⌘↑ / ⇧⌘↓ 切换左侧 Provider 轨
    if (
      mod &&
      event.shiftKey &&
      (event.key === 'ArrowUp' || event.key === 'ArrowDown')
    ) {
      event.preventDefault();
      const tabs: RailTab[] = ['favorites', ...HARNESS_ORDER];
      const curIdx = tabs.indexOf(rail);
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      const nextTab = tabs[(curIdx + delta + tabs.length) % tabs.length];
      if (nextTab) {
        setRail(nextTab);
        setActiveIndex(-1);
      }
    }
  };

  const handleSearchKeyDown = (
    event: React.KeyboardEvent<HTMLInputElement>,
  ) => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (visibleModels.length === 0) return;
      event.preventDefault();
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      setActiveIndex((prev) =>
        prev < 0
          ? event.key === 'ArrowDown'
            ? 0
            : visibleModels.length - 1
          : (prev + delta + visibleModels.length) % visibleModels.length,
      );
      return;
    }
    if (event.key === 'Enter') {
      const picked = visibleModels[activeIndex >= 0 ? activeIndex : 0] ?? null;
      if (picked) {
        event.preventDefault();
        applyModelSelection(picked);
      }
    }
  };

  const triggerUnavailable = currentCapability?.available === false;
  const inspectedFavKey = inspectedModel
    ? favoriteModelKey(inspectedModel.harness, inspectedModel.name)
    : null;
  const inspectedIsFavorite = inspectedFavKey
    ? favorites.includes(inspectedFavKey)
    : false;
  const inspectedEfforts: readonly CapabilityEffortLevel[] =
    inspectedModel?.effort_levels ?? [];

  const switchToFallback = () => {
    if (!inspectedModel?.fallback_model) return;
    const fallbackTarget = resolveModelCapability(
      catalog,
      inspectedModel.harness,
      inspectedModel.fallback_model,
    );
    if (fallbackTarget && fallbackTarget.available) {
      applyModelSelection(fallbackTarget);
    }
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className={cn(
            'ello-composer-model-trigger inline-flex h-7 max-w-[230px] min-w-0 shrink items-center gap-1 overflow-hidden rounded-md px-2 text-xs text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50',
            triggerUnavailable && 'text-destructive',
          )}
        >
          <span className="sr-only">{t('composer.model')}:</span>{' '}
          <span className="min-w-0 flex-1 truncate text-left font-medium">
            {model}
          </span>{' '}
          {triggerUnavailable ? (
            <span className="shrink-0 rounded-sm bg-destructive/12 px-1 py-0.25 text-2xs font-medium text-destructive">
              ({t('composer.unavailable')})
            </span>
          ) : (
            <span className="ello-composer-model-effort shrink-0 text-2xs text-muted-foreground">
              {ultracode
                ? t('composer.ultracode')
                : CAPABILITY_EFFORT_LABELS[effort]}
            </span>
          )}
          {fast && !triggerUnavailable && (
            <Zap
              aria-hidden
              className="size-3 shrink-0 fill-primary text-primary"
            />
          )}
          <ChevronDown
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        </button>
      </PopoverTrigger>

      <PopoverContent
        side="top"
        align="start"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          searchInputRef.current?.focus();
        }}
        onKeyDown={handlePopoverKeyDown}
        className="w-[540px] max-w-[calc(100vw-2rem)] overflow-hidden p-0"
      >
        <div className="grid h-[296px] grid-cols-[118px_minmax(0,1fr)_174px]">
          {/* Column 1: ★ Favorites & Harness Rail */}
          <div
            role="tablist"
            aria-label={t('settings.engines')}
            className="flex min-h-0 flex-col gap-0.5 overflow-y-auto border-r border-border bg-muted/35 p-1.5"
          >
            <button
              type="button"
              role="tab"
              aria-selected={rail === 'favorites'}
              onClick={() => {
                setRail('favorites');
                setActiveIndex(-1);
              }}
              className={cn(
                'flex items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                rail === 'favorites'
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:bg-accent/70 hover:text-foreground',
              )}
            >
              <Star
                aria-hidden
                className={cn(
                  'size-3.5 shrink-0',
                  rail === 'favorites' && 'fill-primary text-primary',
                )}
              />
              <span className="truncate">{t('composer.favorites')}</span>
            </button>

            <div className="my-1 border-t border-border" />

            {HARNESS_ORDER.map((id) => {
              const spec = catalog[id];
              const active = rail === id;
              return (
                <button
                  key={id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => {
                    setRail(id);
                    setActiveIndex(-1);
                  }}
                  className={cn(
                    'flex items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                    active
                      ? 'bg-card font-medium text-foreground shadow-sm'
                      : 'text-muted-foreground hover:bg-accent/70 hover:text-foreground',
                  )}
                >
                  <HarnessIcon engine={id} className="size-3.5 shrink-0" />
                  <span className="min-w-0 flex-1 truncate">{spec.short}</span>
                </button>
              );
            })}
          </div>

          {/* Column 2: Search + Model List (⌘1–⌘9) + CLI Upgrade Hint */}
          <div className="flex min-h-0 min-w-0 flex-col border-r border-border">
            <div className="flex items-center gap-1.5 border-b border-border px-2.5 py-2 transition-[box-shadow,background-color] duration-[120ms] focus-within:bg-accent/30 focus-within:ring-2 focus-within:ring-ring focus-within:ring-inset">
              <Search
                aria-hidden
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <input
                ref={searchInputRef}
                type="text"
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value);
                  setActiveIndex(-1);
                }}
                onKeyDown={handleSearchKeyDown}
                aria-label={
                  rail === 'favorites'
                    ? t('composer.searchFavorites')
                    : t('composer.searchModels', {
                        harness: activeHarnessSpec.short,
                      })
                }
                placeholder={
                  rail === 'favorites'
                    ? t('composer.searchFavorites')
                    : t('composer.searchModels', {
                        harness: activeHarnessSpec.short,
                      })
                }
                autoComplete="off"
                spellCheck={false}
                className="w-full bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
              />
            </div>

            <div
              role="listbox"
              aria-label={t('composer.model')}
              className="min-h-0 flex-1 overflow-y-auto p-1"
            >
              {visibleModels.length === 0 ? (
                <p
                  role="presentation"
                  className="px-2 py-5 text-center text-xs text-muted-foreground"
                >
                  {rail === 'favorites' && !query.trim()
                    ? t('composer.noFavorites')
                    : t('composer.noModels')}
                </p>
              ) : (
                visibleModels.map((item, idx) => {
                  const selected = item.name === model;
                  const highlighted =
                    idx === activeIndex ||
                    (activeIndex < 0 && inspectedModel?.id === item.id);
                  const isFav = favorites.includes(
                    favoriteModelKey(item.harness, item.name),
                  );
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      aria-disabled={!item.available}
                      onMouseEnter={() => {
                        setActiveIndex(idx);
                      }}
                      onClick={() => {
                        applyModelSelection(item);
                      }}
                      className={cn(
                        'flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs transition-colors duration-[120ms] focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                        highlighted && 'bg-accent',
                        !item.available
                          ? 'text-muted-foreground'
                          : selected
                            ? 'font-medium text-foreground'
                            : 'text-foreground/90 hover:bg-accent/70',
                      )}
                    >
                      <div className="flex min-w-0 flex-1 flex-col">
                        <span className="flex items-center gap-1">
                          {isFav && (
                            <Star
                              aria-hidden
                              className="size-3 shrink-0 fill-primary text-primary"
                            />
                          )}
                          <span className="truncate">{item.name}</span>
                          {!item.available && (
                            <span className="shrink-0 text-2xs font-medium text-destructive">
                              ({t('composer.unavailable')})
                            </span>
                          )}
                        </span>
                        {item.routingGroup && (
                          <span className="truncate text-2xs text-muted-foreground">
                            {item.routingGroup}
                          </span>
                        )}
                      </div>

                      {selected && item.available && (
                        <Check
                          aria-hidden
                          className="size-3.5 shrink-0 text-primary"
                        />
                      )}

                      {idx < 9 && (
                        <Kbd className="h-4 min-w-4 shrink-0 px-1 text-2xs">
                          ⌘{idx + 1}
                        </Kbd>
                      )}
                    </button>
                  );
                })
              )}
            </div>

            {rail !== 'favorites' && activeHarnessSpec.cli_upgrade_hint && (
              <div
                data-testid="cli-upgrade-hint"
                className="flex items-center justify-between gap-2 border-t border-border bg-muted/35 px-2.5 py-1.5 text-2xs text-muted-foreground"
              >
                <span className="flex min-w-0 items-center gap-1 truncate">
                  <ArrowUpCircle
                    aria-hidden
                    className="size-3 shrink-0 text-primary"
                  />
                  <span className="truncate">
                    {t('composer.cliUpgrade', {
                      version: activeHarnessSpec.cli_upgrade_hint.latestVersion,
                    })}
                  </span>
                </span>
                <code className="shrink-0 font-mono text-2xs text-foreground">
                  {activeHarnessSpec.cli_upgrade_hint.command}
                </code>
              </div>
            )}
          </div>

          {/* Column 3: Dynamic Schema-Driven Capabilities Panel */}
          <div className="flex min-h-0 flex-col gap-2.5 overflow-y-auto bg-card p-2.5">
            {inspectedModel ? (
              <>
                <div className="flex items-start justify-between gap-1.5">
                  <div className="min-w-0">
                    <p className="truncate text-xs font-semibold text-foreground">
                      {inspectedModel.name}
                    </p>
                    <p className="mt-0.5 flex items-center gap-1 font-mono text-2xs text-muted-foreground">
                      <Cpu aria-hidden className="size-3 shrink-0" />
                      <span>
                        {formatContextWindow(inspectedModel.contextWindow)}
                      </span>
                    </p>
                  </div>
                  <button
                    type="button"
                    aria-pressed={inspectedIsFavorite}
                    aria-label={
                      inspectedIsFavorite
                        ? t('composer.unstarModel')
                        : t('composer.starModel')
                    }
                    onClick={() => {
                      toggleFavorite(inspectedModel);
                    }}
                    className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <Star
                      aria-hidden
                      className={cn(
                        'size-3.5',
                        inspectedIsFavorite && 'fill-primary text-primary',
                      )}
                    />
                  </button>
                </div>

                {!inspectedModel.available && (
                  <div
                    role="alert"
                    className="rounded-lg border border-destructive/30 bg-destructive/10 p-2 text-2xs text-destructive"
                  >
                    <div className="flex items-center gap-1 font-medium">
                      <AlertCircle aria-hidden className="size-3 shrink-0" />
                      <span>{t('composer.unavailable')}</span>
                    </div>
                    {inspectedModel.unavailableReason && (
                      <p className="mt-1 leading-snug text-foreground/90">
                        {pick(inspectedModel.unavailableReason)}
                      </p>
                    )}
                    {inspectedModel.fallback_model && (
                      <button
                        type="button"
                        onClick={switchToFallback}
                        className="mt-1.5 inline-flex min-h-7 w-full items-center justify-center rounded-md bg-primary px-2 py-1 text-center text-2xs leading-tight font-medium text-primary-foreground transition-colors duration-[120ms] hover:bg-primary/90 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring"
                      >
                        {t('composer.switchFallback', {
                          model: inspectedModel.fallback_model,
                        })}
                      </button>
                    )}
                  </div>
                )}

                {inspectedEfforts.length > 0 && (
                  <div className="flex flex-col gap-1">
                    <span className="text-2xs font-medium text-muted-foreground">
                      {t('composer.effort')}
                    </span>
                    <div
                      role="group"
                      aria-label={t('composer.effort')}
                      className="flex flex-wrap gap-1"
                    >
                      {inspectedEfforts.map((level) => {
                        if (level === 'ultracode') return null;
                        const active = effort === level && !ultracode;
                        return (
                          <button
                            key={level}
                            type="button"
                            aria-pressed={active}
                            disabled={!inspectedModel.available}
                            onClick={() => {
                              onChange({
                                model: inspectedModel.name,
                                effort: level,
                                fast: inspectedModel.fast ? fast : false,
                                ultracode: false,
                                engine: inspectedModel.harness,
                              });
                            }}
                            className={cn(
                              'rounded-md border px-2 py-0.5 text-2xs font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50',
                              active
                                ? 'border-primary/40 bg-primary/12 text-primary'
                                : 'border-border bg-muted/50 text-muted-foreground hover:bg-accent hover:text-foreground',
                            )}
                          >
                            {CAPABILITY_EFFORT_LABELS[level]}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}

                {(inspectedModel.fast || inspectedModel.ultracode) && (
                  <div className="flex flex-col gap-1.5 border-t border-border pt-2">
                    {inspectedModel.fast && (
                      <button
                        type="button"
                        aria-pressed={fast}
                        disabled={!inspectedModel.available}
                        onClick={() => {
                          onChange({
                            model: inspectedModel.name,
                            effort: normalizeEffortForCapability(
                              effort,
                              inspectedModel,
                            ),
                            fast: !fast,
                            ultracode: inspectedModel.ultracode
                              ? ultracode
                              : false,
                            engine: inspectedModel.harness,
                          });
                        }}
                        className={cn(
                          'flex h-7 w-full items-center justify-between rounded-md border px-2 text-2xs font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50',
                          fast
                            ? 'border-primary/40 bg-primary/10 text-primary'
                            : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-foreground',
                        )}
                      >
                        <span className="flex items-center gap-1">
                          <Zap
                            aria-hidden
                            className={cn('size-3', fast && 'fill-current')}
                          />
                          <span>{t('composer.fast')}</span>
                        </span>
                        <span>
                          {fast
                            ? t('composer.toggleOn')
                            : t('composer.standardSpeed')}
                        </span>
                      </button>
                    )}

                    {inspectedModel.ultracode && (
                      <button
                        type="button"
                        aria-pressed={ultracode}
                        disabled={!inspectedModel.available}
                        onClick={() => {
                          onChange({
                            model: inspectedModel.name,
                            effort: normalizeEffortForCapability(
                              effort,
                              inspectedModel,
                            ),
                            fast: inspectedModel.fast ? fast : false,
                            ultracode: !ultracode,
                            engine: inspectedModel.harness,
                          });
                        }}
                        className={cn(
                          'flex w-full flex-col gap-0.5 rounded-md border px-2 py-1.5 text-left transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50',
                          ultracode
                            ? 'border-primary/40 bg-primary/10 text-primary'
                            : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-foreground',
                        )}
                      >
                        <span className="flex items-center justify-between text-2xs font-medium">
                          <span>{t('composer.ultracode')}</span>
                          <span>
                            {ultracode
                              ? t('composer.toggleOn')
                              : t('composer.toggleOff')}
                          </span>
                        </span>
                        <span className="text-2xs font-normal opacity-80">
                          {t('composer.ultracodeDesc')}
                        </span>
                      </button>
                    )}
                  </div>
                )}

                {inspectedModel.fallback_model && inspectedModel.available && (
                  <div className="mt-auto border-t border-border pt-2 text-2xs">
                    <span className="text-muted-foreground">
                      {t('composer.fallbackModel')}
                    </span>
                    <p className="mt-0.5 truncate font-mono text-foreground">
                      {inspectedModel.fallback_model}
                    </p>
                  </div>
                )}
              </>
            ) : (
              <p className="text-xs text-muted-foreground">
                {t('composer.noModels')}
              </p>
            )}
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
