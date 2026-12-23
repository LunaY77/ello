import { Check, ChevronsUpDown, Search, X } from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import {
  filterAndGroupHarnesses,
  filterAndGroupModels,
  isImeComposingKeyEvent,
} from './bot-config-helpers';
import type {
  BotConfigHarnessOption,
  BotConfigModelOption,
} from './bot-config-types';
import { BotConfigBrandIcon } from './BotConfigBrandIcons';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/** 共享悬浮弹层五阶中性表面类名（L3 `--popover` + 暗色提亮与细腻内高光，严禁硬编码颜色字面量）。 */
const POPOVER_SURFACE_CLASS =
  'bg-popover dark:bg-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))] ring-1 ring-foreground/[0.09] dark:ring-foreground/[0.11] shadow-[var(--shadow-lg)]';

const POPOVER_HIGHLIGHT_ROW_CLASS =
  'bg-[color-mix(in_srgb,var(--foreground)_7.5%,var(--popover))] dark:bg-[color-mix(in_srgb,var(--foreground)_10%,var(--popover))]';

export interface HarnessCommandPickerProps {
  readonly harnesses: readonly BotConfigHarnessOption[];
  readonly selectedHarnessId: string;
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly onSelect: (harnessId: string) => void;
  readonly autoFocusOnOpen?: boolean;
  readonly triggerId?: string;
}

/**
 * 带品牌 SVG 图标的可扩展执行引擎选择弹层（460px 触发条 + Command-Palette 搜索分组弹层）：
 * - 轻松容纳 9–15+ 执行引擎（`已安装就绪` / `其他可用引擎` 分组）；
 * - 完整支持 `↑↓ / Enter / Esc` 键盘导航、IME `isComposing` 守卫、点击外部关闭与焦点归还；
 * - 展开/收起对称调用 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`。
 */
export function HarnessCommandPicker({
  harnesses,
  selectedHarnessId,
  open,
  onOpenChange,
  onSelect,
  autoFocusOnOpen = true,
  triggerId,
}: HarnessCommandPickerProps) {
  const { pick } = useRedesignI18n();
  const uid = useId();
  const anchorRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const prevOpenRef = useRef(open);

  const [query, setQuery] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(0);

  useNativeBrowserOcclusion(open);

  const grouped = useMemo(
    () => filterAndGroupHarnesses(harnesses, query),
    [harnesses, query],
  );

  const selectedHarness = useMemo(
    () =>
      harnesses.find((h) => h.id === selectedHarnessId) ?? harnesses[0] ?? null,
    [harnesses, selectedHarnessId],
  );

  // 每次打开重置搜索与高亮并自动聚焦搜索框（基于最终分组渲染序查找索引）；关闭后如焦点仍在弹层内则归还至触发按钮
  useEffect(() => {
    if (open && !prevOpenRef.current) {
      setQuery('');
      const initialFlat = filterAndGroupHarnesses(harnesses, '').flat;
      const initialIdx = Math.max(
        0,
        initialFlat.findIndex((h) => h.id === selectedHarnessId),
      );
      setHighlightedIndex(initialIdx);
      if (autoFocusOnOpen) {
        searchInputRef.current?.focus();
      }
    } else if (!open && prevOpenRef.current) {
      if (anchorRef.current?.contains(document.activeElement)) {
        triggerRef.current?.focus();
      }
    }
    prevOpenRef.current = open;
  }, [open, harnesses, selectedHarnessId, autoFocusOnOpen]);

  // 点击外部或按 Escape 关闭弹层（含 WebKit keyCode === 229 IME 守卫与 !event.repeat）
  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (
        anchorRef.current &&
        event.target instanceof Node &&
        !anchorRef.current.contains(event.target)
      ) {
        onOpenChange(false);
      }
    };
    const handleDocKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.target === searchInputRef.current) return;
      if (isImeComposingKeyEvent(event)) return;
      if (event.key === 'Escape' && !event.repeat) {
        event.preventDefault();
        onOpenChange(false);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleDocKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleDocKeyDown);
    };
  }, [open, onOpenChange]);

  const effectiveHighlight =
    grouped.flat.length === 0
      ? -1
      : Math.min(highlightedIndex, grouped.flat.length - 1);

  const listboxId = `${uid}-harness-listbox`;
  const installedHeadingId = `${uid}-harness-installed`;
  const availableHeadingId = `${uid}-harness-available`;
  const activeOptionId =
    effectiveHighlight >= 0
      ? `${uid}-harness-opt-${effectiveHighlight}`
      : undefined;

  // 键盘上下导航时滚动高亮项进入可见区域（兼容 jsdom 环境）
  const scrollHighlightIntoView = (nextIdx: number) => {
    const el = document.getElementById(`${uid}-harness-opt-${nextIdx}`);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' });
    }
  };

  const formatHarnessBadge = (h: BotConfigHarnessOption): string => {
    if (!h.installed) {
      return pick({ zh: '未安装', en: 'Not installed' });
    }
    if (h.builtIn) {
      return pick({ zh: '内置就绪', en: 'Built-in' });
    }
    if (h.cliVersion) {
      return pick({
        zh: `就绪 · ${h.cliVersion}`,
        en: `Ready · ${h.cliVersion}`,
      });
    }
    return pick({ zh: '就绪', en: 'Ready' });
  };

  const handleSelectOption = (option: BotConfigHarnessOption) => {
    if (!option.installed) return;
    onSelect(option.id);
    onOpenChange(false);
    triggerRef.current?.focus();
  };

  const handleSearchKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposingKeyEvent(event)) {
      event.stopPropagation();
      return;
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      if (grouped.flat.length > 0) {
        const nextIdx = (effectiveHighlight + 1) % grouped.flat.length;
        setHighlightedIndex(nextIdx);
        scrollHighlightIntoView(nextIdx);
      }
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      if (grouped.flat.length > 0) {
        const nextIdx =
          (effectiveHighlight - 1 + grouped.flat.length) % grouped.flat.length;
        setHighlightedIndex(nextIdx);
        scrollHighlightIntoView(nextIdx);
      }
    } else if (event.key === 'Enter' && !event.repeat) {
      event.preventDefault();
      const target = grouped.flat[effectiveHighlight];
      if (target && target.installed) {
        handleSelectOption(target);
      }
    } else if (event.key === 'Escape' && !event.repeat) {
      event.preventDefault();
      onOpenChange(false);
      triggerRef.current?.focus();
    }
  };

  return (
    <div
      ref={anchorRef}
      data-testid="harness-picker-anchor"
      className="relative w-full max-w-[460px]"
    >
      <button
        ref={triggerRef}
        id={triggerId}
        type="button"
        data-testid="harness-picker-trigger"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? listboxId : undefined}
        onClick={() => {
          onOpenChange(!open);
        }}
        className={cn(
          'ello-press-subtle flex h-[44px] w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-lg)] border bg-paper pr-3 pl-[9px] text-left transition-[border-color,background-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
          open
            ? 'border-ring shadow-[0_0_0_2px_color-mix(in_srgb,var(--ring)_14%,transparent)]'
            : 'border-border pointer-hover:hover:border-input pointer-hover:hover:bg-[color-mix(in_srgb,var(--foreground)_1.5%,var(--paper))]',
        )}
      >
        <span className="inline-grid size-[26px] shrink-0 place-items-center rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset text-foreground">
          <BotConfigBrandIcon
            kind={selectedHarness?.iconKind ?? selectedHarness?.id ?? 'native'}
            size={15}
          />
        </span>
        <span className="min-w-0 flex-1 truncate text-sm font-semibold tracking-[-0.01em] text-foreground">
          {selectedHarness?.name ?? selectedHarnessId}
        </span>
        {selectedHarness ? (
          <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-2xs font-medium whitespace-nowrap text-muted-foreground">
            <span
              aria-hidden="true"
              className={cn(
                'size-1.5 shrink-0 rounded-full',
                selectedHarness.installed
                  ? 'bg-success'
                  : 'border border-muted-foreground bg-transparent',
              )}
            />
            <span>{formatHarnessBadge(selectedHarness)}</span>
          </span>
        ) : null}
        <ChevronsUpDown
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      </button>

      {open ? (
        <div
          role="dialog"
          aria-label={pick({
            zh: '选择执行引擎',
            en: 'Execution engine selector',
          })}
          data-testid="harness-picker-popover"
          data-placement="bottom"
          className={cn(
            'ello-enter-popover absolute top-[calc(100%+6px)] right-0 z-50 flex max-h-[432px] w-full max-w-[460px] flex-col overflow-hidden rounded-[var(--radius-xl)]',
            POPOVER_SURFACE_CLASS,
          )}
        >
          <div className="flex h-10 flex-none items-center gap-2 border-b border-border-subtle px-3">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              ref={searchInputRef}
              type="text"
              data-testid="harness-search-input"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setHighlightedIndex(0);
              }}
              onKeyDown={handleSearchKeyDown}
              placeholder={pick({
                zh: `搜索 ${grouped.totalCount} 个执行引擎…`,
                en: `Search ${grouped.totalCount} execution engines…`,
              })}
              aria-label={pick({
                zh: '搜索执行引擎',
                en: 'Search execution engines',
              })}
              aria-activedescendant={activeOptionId}
              autoComplete="off"
              spellCheck={false}
              className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
            />
            <span className="shrink-0 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-px font-mono text-2xs text-muted-foreground">
              {grouped.flat.length}
            </span>
          </div>

          <div className="relative flex min-h-0 flex-1 flex-col">
            <div
              id={listboxId}
              role="listbox"
              aria-label={pick({
                zh: '执行引擎列表',
                en: 'Execution engine list',
              })}
              className="max-h-[356px] min-h-0 flex-1 overflow-y-auto px-1.5 pt-1.5 pb-4"
            >
              {grouped.flat.length === 0 ? (
                <div className="px-4 py-8 text-center text-xs text-muted-foreground">
                  {pick({
                    zh: '未找到匹配的执行引擎',
                    en: 'No matching execution engine',
                  })}
                </div>
              ) : (
                <>
                  {grouped.installed.length > 0 ? (
                    <div role="group" aria-labelledby={installedHeadingId}>
                      <div
                        id={installedHeadingId}
                        role="presentation"
                        className="flex items-center justify-between px-2 pt-0.5 pb-1 text-2xs font-medium text-muted-foreground select-none"
                      >
                        <span>
                          {pick({ zh: '已安装就绪', en: 'Installed & ready' })}
                        </span>
                        <span className="font-mono text-2xs">
                          {grouped.installed.length}
                        </span>
                      </div>
                      {grouped.installed.map((h, idx) => {
                        const isSelected = h.id === selectedHarnessId;
                        const isHighlighted = idx === effectiveHighlight;
                        return (
                          <button
                            key={h.id}
                            id={`${uid}-harness-opt-${idx}`}
                            type="button"
                            role="option"
                            aria-selected={isSelected}
                            data-testid={`harness-option-${h.id}`}
                            onMouseEnter={() => {
                              setHighlightedIndex(idx);
                            }}
                            onClick={() => {
                              handleSelectOption(h);
                            }}
                            className={cn(
                              'flex h-[38px] w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] px-2 text-left transition-[background-color] duration-[90ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                              isHighlighted && POPOVER_HIGHLIGHT_ROW_CLASS,
                            )}
                          >
                            <span className="inline-grid size-6 shrink-0 place-items-center rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset text-foreground">
                              <BotConfigBrandIcon
                                kind={h.iconKind ?? h.id}
                                size={14}
                              />
                            </span>
                            <span
                              className={cn(
                                'min-w-0 flex-1 truncate text-sm text-foreground',
                                isSelected ? 'font-semibold' : 'font-medium',
                              )}
                            >
                              {h.name}
                            </span>
                            <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-2xs text-muted-foreground">
                              <span
                                aria-hidden="true"
                                className="size-1.5 shrink-0 rounded-full bg-success"
                              />
                              <span>{formatHarnessBadge(h)}</span>
                            </span>
                            <span
                              aria-hidden="true"
                              className="inline-grid size-3.5 shrink-0 place-items-center text-foreground"
                            >
                              {isSelected ? (
                                <Check className="size-3.5 stroke-[2.4]" />
                              ) : null}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  ) : null}

                  {grouped.available.length > 0 ? (
                    <div role="group" aria-labelledby={availableHeadingId}>
                      <div
                        id={availableHeadingId}
                        role="presentation"
                        className="flex items-center justify-between px-2 pt-2.5 pb-1 text-2xs font-medium text-muted-foreground select-none"
                      >
                        <span>
                          {pick({
                            zh: '其他可用引擎',
                            en: 'Other available engines',
                          })}
                        </span>
                        <span className="font-mono text-2xs">
                          {grouped.available.length}
                        </span>
                      </div>
                      {grouped.available.map((h, offset) => {
                        const flatIdx = grouped.installed.length + offset;
                        const isHighlighted = flatIdx === effectiveHighlight;
                        return (
                          <button
                            key={h.id}
                            id={`${uid}-harness-opt-${flatIdx}`}
                            type="button"
                            role="option"
                            aria-selected={false}
                            aria-disabled="true"
                            disabled
                            data-testid={`harness-option-${h.id}`}
                            onMouseEnter={() => {
                              setHighlightedIndex(flatIdx);
                            }}
                            className={cn(
                              'flex h-[38px] w-full cursor-not-allowed items-center gap-2.5 rounded-[var(--radius-md)] px-2 text-left transition-[background-color] duration-[90ms] ease-[var(--ease-hover)] outline-none',
                              isHighlighted && POPOVER_HIGHLIGHT_ROW_CLASS,
                            )}
                          >
                            <span className="inline-grid size-6 shrink-0 place-items-center rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset text-muted-foreground opacity-65">
                              <BotConfigBrandIcon
                                kind={h.iconKind ?? h.id}
                                size={14}
                              />
                            </span>
                            <span className="min-w-0 flex-1 truncate text-sm font-medium text-muted-foreground">
                              {h.name}
                            </span>
                            <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-2xs text-muted-foreground">
                              <span
                                aria-hidden="true"
                                className="size-1.5 shrink-0 rounded-full border border-muted-foreground bg-transparent"
                              />
                              <span>{formatHarnessBadge(h)}</span>
                            </span>
                            <span
                              aria-hidden="true"
                              className="inline-grid size-3.5 shrink-0 place-items-center"
                            />
                          </button>
                        );
                      })}
                    </div>
                  ) : null}
                </>
              )}
            </div>
            <div
              aria-hidden="true"
              className="pointer-events-none absolute right-0 bottom-0 left-0 h-[22px] bg-gradient-to-b from-transparent to-popover dark:to-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))]"
            />
          </div>

          <div className="flex h-8 flex-none items-center justify-between border-t border-border-subtle bg-[color-mix(in_srgb,var(--foreground)_2%,var(--popover))] px-3 text-2xs text-muted-foreground">
            <span>
              {pick({
                zh: `${grouped.readyCount} 个已就绪 · 共 ${grouped.totalCount} 个引擎`,
                en: `${grouped.readyCount} ready · ${grouped.totalCount} engines`,
              })}
            </span>
            <div className="hidden items-center gap-2.5 sm:flex">
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↑
                </kbd>
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↓
                </kbd>
                <span>{pick({ zh: '导航', en: 'Navigate' })}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↵
                </kbd>
                <span>{pick({ zh: '选择', en: 'Select' })}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  Esc
                </kbd>
                <span>{pick({ zh: '关闭', en: 'Close' })}</span>
              </span>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}

export interface ModelCommandPickerProps {
  readonly models: readonly BotConfigModelOption[];
  readonly selectedModelId: string | null;
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly onSelect: (modelId: string | null) => void;
  readonly allowClear?: boolean;
  readonly autoFocusOnOpen?: boolean;
  readonly triggerId?: string;
  readonly testIdPrefix?: string;
  readonly emptyTriggerLabel?: string;
}

/**
 * 38+ 模型可搜索分组 Command-Palette 选择器（460px 触发条 + 供应商分组弹层）：
 * - 实时过滤长模型 ID / 供应商 / 上下文窗口；
 * - 顶部「最近使用」+ 6 大供应商分组，唯一主勾选防重复高亮，右对齐等宽上下文规格（`200K`/`1M`）；
 * - 完整支持 `↑↓ / Enter / Esc`、IME `isComposing` 守卫、`allowClear`（用于备用回退模型留空）与 `useNativeBrowserOcclusion(open)`。
 */
export function ModelCommandPicker({
  models,
  selectedModelId,
  open,
  onOpenChange,
  onSelect,
  allowClear = false,
  autoFocusOnOpen = true,
  triggerId,
  testIdPrefix = 'model-picker',
  emptyTriggerLabel,
}: ModelCommandPickerProps) {
  const { pick } = useRedesignI18n();
  const uid = useId();
  const anchorRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const prevOpenRef = useRef(open);

  const [query, setQuery] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(0);

  useNativeBrowserOcclusion(open);

  const grouped = useMemo(
    () => filterAndGroupModels(models, query, selectedModelId),
    [models, query, selectedModelId],
  );

  const selectedModel = useMemo(
    () =>
      selectedModelId
        ? (models.find((m) => m.id === selectedModelId) ?? null)
        : null,
    [models, selectedModelId],
  );

  // 每次打开基于重置后的空 query 重新计算高亮索引，避免读取上次旧 query 的陈旧位置
  useEffect(() => {
    if (open && !prevOpenRef.current) {
      setQuery('');
      const freshGrouped = filterAndGroupModels(models, '', selectedModelId);
      setHighlightedIndex(
        freshGrouped.primarySelectedFlatIndex >= 0
          ? freshGrouped.primarySelectedFlatIndex
          : 0,
      );
      if (autoFocusOnOpen) {
        searchInputRef.current?.focus();
      }
    } else if (!open && prevOpenRef.current) {
      if (anchorRef.current?.contains(document.activeElement)) {
        triggerRef.current?.focus();
      }
    }
    prevOpenRef.current = open;
  }, [open, autoFocusOnOpen, models, selectedModelId]);

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (
        anchorRef.current &&
        event.target instanceof Node &&
        !anchorRef.current.contains(event.target)
      ) {
        onOpenChange(false);
      }
    };
    const handleDocKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.target === searchInputRef.current) return;
      if (isImeComposingKeyEvent(event)) return;
      if (event.key === 'Escape' && !event.repeat) {
        event.preventDefault();
        onOpenChange(false);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleDocKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleDocKeyDown);
    };
  }, [open, onOpenChange]);

  const effectiveHighlight =
    grouped.flat.length === 0
      ? -1
      : Math.min(highlightedIndex, grouped.flat.length - 1);

  const listboxId = `${uid}-model-listbox`;
  const activeOptionId =
    effectiveHighlight >= 0
      ? `${uid}-model-opt-${effectiveHighlight}`
      : undefined;

  const scrollHighlightIntoView = (nextIdx: number) => {
    const el = document.getElementById(`${uid}-model-opt-${nextIdx}`);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' });
    }
  };

  const handleSelectOption = (modelId: string | null) => {
    onSelect(modelId);
    onOpenChange(false);
    triggerRef.current?.focus();
  };

  const handleSearchKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposingKeyEvent(event)) {
      event.stopPropagation();
      return;
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      if (grouped.flat.length > 0) {
        const nextIdx = (effectiveHighlight + 1) % grouped.flat.length;
        setHighlightedIndex(nextIdx);
        scrollHighlightIntoView(nextIdx);
      }
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      if (grouped.flat.length > 0) {
        const nextIdx =
          (effectiveHighlight - 1 + grouped.flat.length) % grouped.flat.length;
        setHighlightedIndex(nextIdx);
        scrollHighlightIntoView(nextIdx);
      }
    } else if (event.key === 'Enter' && !event.repeat) {
      event.preventDefault();
      const target = grouped.flat[effectiveHighlight];
      if (target) {
        handleSelectOption(target.id);
      }
    } else if (event.key === 'Escape' && !event.repeat) {
      event.preventDefault();
      onOpenChange(false);
      triggerRef.current?.focus();
    }
  };

  let runningFlatIndex = 0;

  return (
    <div
      ref={anchorRef}
      data-testid={`${testIdPrefix}-anchor`}
      className="relative w-full max-w-[460px]"
    >
      <div className="flex w-full items-center gap-1.5">
        <button
          ref={triggerRef}
          id={triggerId}
          type="button"
          data-testid={`${testIdPrefix}-trigger`}
          aria-haspopup="listbox"
          aria-expanded={open}
          aria-controls={open ? listboxId : undefined}
          onClick={() => {
            onOpenChange(!open);
          }}
          className={cn(
            'ello-press-subtle flex h-9 min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border bg-paper pr-[11px] pl-[9px] text-left transition-[border-color,background-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
            open
              ? 'border-ring shadow-[0_0_0_2px_color-mix(in_srgb,var(--ring)_14%,transparent)]'
              : 'border-border pointer-hover:hover:border-input pointer-hover:hover:bg-[color-mix(in_srgb,var(--foreground)_1.5%,var(--paper))]',
          )}
        >
          {selectedModel ? (
            <>
              <span className="inline-grid size-5 shrink-0 place-items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset text-foreground">
                <BotConfigBrandIcon kind={selectedModel.iconKind} size={13} />
              </span>
              <span className="min-w-0 flex-1 truncate font-mono text-xs font-medium text-foreground">
                {selectedModel.id}
              </span>
              <span className="shrink-0 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-px font-mono text-2xs font-medium text-muted-foreground">
                {selectedModel.contextWindowLabel}
              </span>
            </>
          ) : (
            <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
              {emptyTriggerLabel ??
                pick({ zh: '未设置（留空）', en: 'None (optional)' })}
            </span>
          )}
          <ChevronsUpDown
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
        </button>

        {allowClear && selectedModelId ? (
          <button
            type="button"
            data-testid={`${testIdPrefix}-clear`}
            aria-label={pick({
              zh: '清空备用回退模型',
              en: 'Clear fallback model',
            })}
            onClick={() => {
              onSelect(null);
              onOpenChange(false);
              triggerRef.current?.focus();
            }}
            className="ello-press inline-grid size-9 shrink-0 cursor-pointer place-items-center rounded-[var(--radius-md)] border border-border bg-paper text-muted-foreground transition-[background-color,color,border-color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:border-input pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground"
          >
            <X className="size-3.5" />
          </button>
        ) : null}
      </div>

      {open ? (
        <div
          role="dialog"
          aria-label={pick({ zh: '选择模型', en: 'Model selector' })}
          data-testid={`${testIdPrefix}-popover`}
          data-placement="bottom"
          className={cn(
            'ello-enter-popover absolute top-[calc(100%+6px)] right-0 z-50 flex max-h-[432px] w-full max-w-[460px] flex-col overflow-hidden rounded-[var(--radius-xl)]',
            POPOVER_SURFACE_CLASS,
          )}
        >
          <div className="flex h-10 flex-none items-center gap-2 border-b border-border-subtle px-3">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              ref={searchInputRef}
              type="text"
              data-testid={`${testIdPrefix}-search-input`}
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setHighlightedIndex(0);
              }}
              onKeyDown={handleSearchKeyDown}
              placeholder={pick({
                zh: `搜索 ${models.length} 个可用模型…`,
                en: `Search ${models.length} available models…`,
              })}
              aria-label={pick({ zh: '搜索可用模型', en: 'Search models' })}
              aria-activedescendant={activeOptionId}
              autoComplete="off"
              spellCheck={false}
              className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
            />
            <span className="shrink-0 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-px font-mono text-2xs text-muted-foreground">
              {grouped.totalMatches}
            </span>
          </div>

          <div className="relative flex min-h-0 flex-1 flex-col">
            <div
              id={listboxId}
              role="listbox"
              aria-label={pick({ zh: '可用模型列表', en: 'Model list' })}
              className="max-h-[356px] min-h-0 flex-1 overflow-y-auto px-1.5 pt-1.5 pb-4"
            >
              {grouped.sections.length === 0 ? (
                <div className="px-4 py-8 text-center text-xs text-muted-foreground">
                  {pick({ zh: '未找到匹配的模型', en: 'No matching models' })}
                </div>
              ) : (
                grouped.sections.map((section, sIdx) => {
                  const groupHeadingId = `${uid}-mgrp-${sIdx}`;
                  const headingLabel =
                    section.labelKind === 'recent'
                      ? pick({ zh: '最近使用', en: 'Recently used' })
                      : section.providerLabel;

                  return (
                    <div
                      key={section.key}
                      role="group"
                      aria-labelledby={groupHeadingId}
                    >
                      <div
                        id={groupHeadingId}
                        role="presentation"
                        className={cn(
                          'flex items-center justify-between px-2 pb-1 text-2xs font-medium text-muted-foreground select-none',
                          sIdx === 0 ? 'pt-0.5' : 'pt-2',
                        )}
                      >
                        <span>{headingLabel}</span>
                        <span className="font-mono text-2xs">
                          {section.items.length}
                        </span>
                      </div>
                      {section.items.map((model) => {
                        const flatIdx = runningFlatIndex;
                        runningFlatIndex += 1;
                        const isSelected = model.id === selectedModelId;
                        const showPrimaryCheck =
                          flatIdx === grouped.primarySelectedFlatIndex;
                        const isHighlighted = flatIdx === effectiveHighlight;
                        return (
                          <button
                            key={`${section.key}-${model.id}`}
                            id={`${uid}-model-opt-${flatIdx}`}
                            type="button"
                            role="option"
                            aria-selected={showPrimaryCheck}
                            data-testid={`${testIdPrefix}-option-${section.labelKind === 'recent' ? 'recent' : 'provider'}-${model.id}`}
                            onMouseEnter={() => {
                              setHighlightedIndex(flatIdx);
                            }}
                            onClick={() => {
                              handleSelectOption(model.id);
                            }}
                            className={cn(
                              'flex h-[31px] w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left transition-[background-color] duration-[90ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                              isHighlighted && POPOVER_HIGHLIGHT_ROW_CLASS,
                            )}
                          >
                            <span
                              title={model.id}
                              className={cn(
                                'min-w-0 flex-1 truncate font-mono text-xs text-foreground',
                                isSelected ? 'font-semibold' : 'font-normal',
                              )}
                            >
                              {model.id}
                            </span>
                            {section.showProviderShort ? (
                              <span className="shrink-0 text-2xs text-muted-foreground">
                                {model.providerShort}
                              </span>
                            ) : null}
                            <span className="w-[40px] shrink-0 text-right font-mono text-2xs text-muted-foreground">
                              {model.contextWindowLabel}
                            </span>
                            <span
                              aria-hidden="true"
                              className="inline-grid size-3.5 shrink-0 place-items-center text-foreground"
                            >
                              {showPrimaryCheck ? (
                                <Check className="size-3.5 stroke-[2.4]" />
                              ) : null}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  );
                })
              )}
            </div>
            <div
              aria-hidden="true"
              className="pointer-events-none absolute right-0 bottom-0 left-0 h-[22px] bg-gradient-to-b from-transparent to-popover dark:to-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))]"
            />
          </div>

          <div className="flex h-8 flex-none items-center justify-between border-t border-border-subtle bg-[color-mix(in_srgb,var(--foreground)_2%,var(--popover))] px-3 text-2xs text-muted-foreground">
            <span>
              {pick({
                zh: `${models.length} 个模型 · ${grouped.providerCount} 个供应商`,
                en: `${models.length} models · ${grouped.providerCount} providers`,
              })}
            </span>
            <div className="hidden items-center gap-2.5 sm:flex">
              {allowClear && selectedModelId ? (
                <button
                  type="button"
                  onClick={() => {
                    handleSelectOption(null);
                  }}
                  className="cursor-pointer rounded-[var(--radius-xs)] px-1.5 py-0.5 text-2xs font-medium text-foreground pointer-hover:hover:bg-foreground/[0.06]"
                >
                  {pick({ zh: '留空', en: 'Clear' })}
                </button>
              ) : null}
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↑
                </kbd>
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↓
                </kbd>
                <span>{pick({ zh: '导航', en: 'Navigate' })}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  ↵
                </kbd>
                <span>{pick({ zh: '选择', en: 'Select' })}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex h-4 min-w-[17px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                  Esc
                </kbd>
                <span>{pick({ zh: '关闭', en: 'Close' })}</span>
              </span>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
