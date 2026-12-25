import {
  Activity,
  ArrowLeft,
  BarChart3,
  Bell,
  Bot,
  Cpu,
  Folder,
  Globe,
  Keyboard,
  Layers,
  Plug,
  Search,
  SlidersHorizontal,
  Sun,
  Terminal,
  X,
} from 'lucide-react';
import {
  useCallback,
  useMemo,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';

import { useChromeI18n } from './chrome-i18n';
import {
  filterSettingsGroups,
  isImeComposingEvent,
  SETTINGS_NAV_GROUPS,
  type SettingsNavProps,
  type SettingsTabId,
} from './chrome-types';

import { useMacTrafficLightInset } from '@/components/layouts/use-mac-traffic-lights';
import { cn } from '@/utils/cn';

const SETTINGS_TAB_ICONS: Record<
  SettingsTabId,
  ComponentType<{ className?: string }>
> = {
  general: SlidersHorizontal,
  appearance: Sun,
  terminal: Terminal,
  workspaces: Folder,
  shortcuts: Keyboard,
  search: Globe,
  engines: Cpu,
  usage: BarChart3,
  models: Layers,
  agents: Bot,
  notifications: Bell,
  connections: Plug,
  status: Activity,
};

const CANONICAL_SETTINGS_TAB_MAP: Partial<
  Record<SettingsTabId, SettingsTabId>
> = {
  shortcuts: 'general',
  search: 'general',
  models: 'engines',
  agents: 'engines',
  status: 'connections',
};

function resolveHighlightedTab(tab: SettingsTabId): SettingsTabId {
  return CANONICAL_SETTINGS_TAB_MAP[tab] ?? tab;
}

/**
 * 单条 `272px` 设置目录侧栏（复用同一左侧栏轨道，隐藏 `Toggle Sidebar`）：
 * - macOS 窗口态（`hasMacTrafficLights === true`）：顶部保留 `44px` 红绿灯拖拽安全带，`← 设置` 固定从 `y = 44px` 起排；
 * - macOS 全屏 / Win / Linux（`hasMacTrafficLights === false`）：顶部拖拽带收缩为 `12px` 紧凑上边距；
 * - 内置跨 Tab 搜索框与 8 项分组分区目录（工作台 5 项、服务与用量 3 项）。
 */
export function SettingsNav({
  activeTab,
  onSelectTab,
  onBack,
  searchQuery: controlledQuery,
  defaultSearchQuery = '',
  onSearchQueryChange,
  simulateMacTrafficLights,
  ariaLabel,
  testIdPrefix = 'chrome',
  className,
}: SettingsNavProps) {
  const { pick } = useChromeI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const highlightedTab = resolveHighlightedTab(activeTab);

  const [uncontrolledQuery, setUncontrolledQuery] =
    useState(defaultSearchQuery);
  const query = controlledQuery ?? uncontrolledQuery;

  const updateQuery = useCallback(
    (next: string) => {
      if (controlledQuery === undefined) {
        setUncontrolledQuery(next);
      }
      onSearchQueryChange?.(next);
    },
    [controlledQuery, onSearchQueryChange],
  );

  const filteredGroups = useMemo(
    () => filterSettingsGroups(SETTINGS_NAV_GROUPS, query),
    [query],
  );

  const handleSearchKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLInputElement>) => {
      if (event.key !== 'Escape') return;
      if (isImeComposingEvent(event) || event.repeat) {
        return;
      }
      event.preventDefault();
      event.stopPropagation();
      if (query.length > 0) {
        updateQuery('');
      } else {
        onBack();
      }
    },
    [onBack, query, updateQuery],
  );

  const settingsTitle = pick({ zh: '设置', en: 'Settings' });
  const backSrPrefix = pick({ zh: '返回，退出', en: 'Back from ' });
  const searchPlaceholder = pick({
    zh: '搜索设置…',
    en: 'Search settings…',
  });
  const clearSearchLabel = pick({ zh: '清空搜索', en: 'Clear search' });
  const emptySearchLabel = pick({
    zh: '未找到匹配的设置项',
    en: 'No matching settings',
  });
  const navAriaLabel =
    ariaLabel ?? pick({ zh: '设置目录', en: 'Settings directory' });

  return (
    <aside
      data-testid={`${testIdPrefix}-settings-nav`}
      data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
      aria-label={navAriaLabel}
      className={cn(
        'relative z-[var(--z-sidebar)] flex h-full w-[272px] shrink-0 flex-col overflow-hidden bg-transparent select-none',
        className,
      )}
    >
      {/* 顶部安全带：macOS 窗口态严格保留 44px 避让红绿灯；全屏/非 macOS 收缩为 12px */}
      <div
        data-testid={`${testIdPrefix}-settings-top-band`}
        className={cn(
          'app-drag-region shrink-0',
          hasMacTrafficLights ? 'h-[44px]' : 'h-[12px]',
        )}
      />

      <div className="flex min-h-0 flex-1 flex-col gap-[2px] overflow-x-hidden overflow-y-auto px-[8px] pb-[10px]">
        {/* 返回行：← 设置（固定从 y = 44px 起排） */}
        <button
          type="button"
          data-testid={`${testIdPrefix}-settings-back`}
          onClick={onBack}
          className="ello-press-subtle flex h-[34px] w-full shrink-0 items-center gap-[8px] rounded-[var(--radius-md)] px-[10px] text-left text-sm font-semibold text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.05]"
        >
          <ArrowLeft
            aria-hidden="true"
            className="size-[15px] shrink-0 stroke-[1.9]"
          />
          <span className="sr-only">{backSrPrefix}</span>
          <span className="truncate">{settingsTitle}</span>
        </button>

        {/* 跨 Tab 搜索框 */}
        <div className="mx-[2px] mt-[4px] mb-[8px] flex h-[30px] shrink-0 items-center gap-[7px] rounded-[var(--radius-sm)] border border-foreground/[0.08] bg-foreground/[0.05] px-[9px] transition-colors focus-within:border-ring">
          <Search
            aria-hidden="true"
            className="size-[13px] shrink-0 text-muted-foreground"
          />
          <input
            type="text"
            data-testid={`${testIdPrefix}-settings-search`}
            value={query}
            onChange={(event) => {
              updateQuery(event.target.value);
            }}
            onKeyDown={handleSearchKeyDown}
            placeholder={searchPlaceholder}
            aria-label={searchPlaceholder}
            className="min-w-0 flex-1 bg-transparent text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
          {query.length > 0 ? (
            <button
              type="button"
              data-testid={`${testIdPrefix}-settings-search-clear`}
              aria-label={clearSearchLabel}
              onClick={() => {
                updateQuery('');
              }}
              className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground transition-colors hover:bg-foreground/[0.08] hover:text-foreground"
            >
              <X aria-hidden="true" className="size-[12px]" />
            </button>
          ) : null}
        </div>

        {/* 8 项分组目录 */}
        <nav
          aria-label={pick({ zh: '设置分区', en: 'Settings sections' })}
          className="flex flex-col gap-[2px]"
        >
          {filteredGroups.length === 0 ? (
            <div
              data-testid={`${testIdPrefix}-settings-empty`}
              className="flex flex-col items-center gap-2 rounded-[var(--radius-md)] px-3 py-6 text-center text-xs text-muted-foreground"
            >
              <span>{emptySearchLabel}</span>
              <button
                type="button"
                onClick={() => {
                  updateQuery('');
                }}
                className="ello-press rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 py-1 text-2xs font-medium text-foreground hover:bg-foreground/[0.05]"
              >
                {clearSearchLabel}
              </button>
            </div>
          ) : (
            filteredGroups.map((group) => (
              <div
                key={group.id}
                data-testid={`${testIdPrefix}-settings-group-${group.id}`}
                className="flex flex-col gap-[1px]"
              >
                <div className="px-[10px] pt-[8px] pb-[3px] text-2xs font-medium text-muted-foreground">
                  {pick(group.label)}
                </div>
                {group.items.map((item) => {
                  const Icon = SETTINGS_TAB_ICONS[item.id];
                  const isActive = highlightedTab === item.id;
                  const label = pick(item.label);
                  return (
                    <button
                      key={item.id}
                      type="button"
                      data-testid={`${testIdPrefix}-settings-item-${item.id}`}
                      aria-current={isActive ? 'page' : undefined}
                      onClick={() => {
                        onSelectTab(item.id);
                      }}
                      className={cn(
                        'ello-press-subtle flex h-[30px] w-full items-center gap-[9px] rounded-[var(--radius-sm)] px-[10px] text-left text-xs transition-colors duration-[120ms]',
                        isActive
                          ? 'bg-foreground/[0.085] font-medium text-foreground'
                          : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                      )}
                    >
                      <Icon
                        aria-hidden="true"
                        className="size-[14px] shrink-0 stroke-[1.8]"
                      />
                      <span className="truncate">{label}</span>
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </nav>
      </div>
    </aside>
  );
}
