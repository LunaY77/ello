import {
  BarChart3,
  CalendarClock,
  Check,
  Ellipsis,
  Keyboard,
  Layers,
  ListTodo,
  Monitor,
  Moon,
  Plug,
  Settings,
  Sparkles,
  Sun,
} from 'lucide-react';
import {
  useCallback,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';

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
import { isBotsWorkspaceRoute, paths, type Route } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { shortcutText } from '@/lib/keymap';
import { navigateTo } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { getOverlaysActions } from '@/store/overlays';
import {
  getPrefsState,
  type Theme,
  useDndPrefs,
  useIsDndActive,
  usePrefsActions,
  useTheme,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface AppRailProps {
  route: Route | null;
  /** 未处理的 Needs you 数量（由路由层注入，保持共享层不依赖 features）。 */
  pendingNeedsYouCount?: number;
  /** 账户圆标首字母/缩写（缺省 'E'）。 */
  accountInitial?: string;
  /** 导航回调（可选，供 Storybook/测试拦截）。 */
  onNavigate?: (href: string) => void;
}

type RailItemId = 'bots' | 'tasks' | 'automations' | 'connectors' | 'more';

const RAIL_ORDER: readonly RailItemId[] = [
  'bots',
  'tasks',
  'automations',
  'connectors',
  'more',
];

function deriveActiveRailId(route: Route | null): RailItemId {
  if (!route || isBotsWorkspaceRoute(route.kind)) return 'bots';
  switch (route.kind) {
    case 'mission-control':
      return 'tasks';
    case 'workflows':
      return 'automations';
    case 'connectors':
      return 'connectors';
    default:
      return 'bots';
  }
}

function formatNeedsYouCount(count: number): string {
  return count > 99 ? '99+' : String(count);
}

/**
 * C05 · 40px 同色静默 AppRail：
 * 与 Sidebar 完全同色（bg-sidebar），5 枚主功能栈 + 底部账户/设置圆标，
 * 高亮 100% 由路由派生（不持久化 railSection），支持 Roving tabIndex。
 */
export function AppRail({
  route,
  pendingNeedsYouCount = 0,
  accountInitial = 'E',
  onNavigate,
}: AppRailProps) {
  const { locale, setLocale, t, pick } = useI18n();
  const theme = useTheme();
  const setTheme = usePrefsActions().setTheme;
  const dnd = useDndPrefs();
  const dndActive = useIsDndActive();

  const [moreOpen, setMoreOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);

  // 左侧轨弹出层打开期间避让 Electron 原生浏览器 WebContentsView
  useNativeBrowserOcclusion(moreOpen || accountOpen);

  const activeId = deriveActiveRailId(route);
  const [focusedId, setFocusedId] = useState<RailItemId | null>(null);
  const rovingId = focusedId ?? activeId;

  const buttonRefs = useRef<
    Partial<Record<RailItemId, HTMLButtonElement | null>>
  >({});

  const showNeedsYouDot =
    pendingNeedsYouCount > 0 && (!dndActive || dnd.allowP0Bypass);
  const cappedCount = formatNeedsYouCount(pendingNeedsYouCount);

  const go = useCallback(
    (href: string) => {
      if (onNavigate) {
        onNavigate(href);
      } else {
        navigateTo(href);
      }
    },
    [onNavigate],
  );

  const handleToolbarKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLDivElement>) => {
      const currentIndex = RAIL_ORDER.indexOf(rovingId);
      if (currentIndex < 0) return;

      let nextIndex: number | null = null;
      if (event.key === 'ArrowDown') {
        nextIndex = (currentIndex + 1) % RAIL_ORDER.length;
      } else if (event.key === 'ArrowUp') {
        nextIndex = (currentIndex - 1 + RAIL_ORDER.length) % RAIL_ORDER.length;
      } else if (event.key === 'Home') {
        nextIndex = 0;
      } else if (event.key === 'End') {
        nextIndex = RAIL_ORDER.length - 1;
      }

      if (nextIndex !== null) {
        event.preventDefault();
        const nextId = RAIL_ORDER[nextIndex];
        if (nextId) {
          setFocusedId(nextId);
          buttonRefs.current[nextId]?.focus();
        }
      }
    },
    [rovingId],
  );

  const tasksLabel =
    pendingNeedsYouCount > 0
      ? pick({
          zh: `任务 · ${cappedCount} 项待处理`,
          en: `Tasks · ${cappedCount} need you`,
        })
      : pick({ zh: '任务', en: 'Tasks' });

  const navBtnClass = (isActive: boolean) =>
    cn(
      'relative inline-flex size-7 items-center justify-center rounded-[6px] transition-[background-color,color,transform] duration-150 focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]',
      isActive
        ? 'bg-foreground/10 text-foreground'
        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
    );

  const themeOptions: readonly {
    id: Theme;
    label: string;
    icon: typeof Sun;
  }[] = [
    { id: 'light', label: pick({ zh: '浅色', en: 'Light' }), icon: Sun },
    { id: 'dark', label: pick({ zh: '深色', en: 'Dark' }), icon: Moon },
    { id: 'system', label: pick({ zh: '系统', en: 'System' }), icon: Monitor },
  ];

  return (
    <nav
      data-landmark="app-rail"
      aria-label={pick({ zh: '主导航', en: 'Primary navigation' })}
      className="flex w-10 shrink-0 flex-col items-center border-r border-border bg-sidebar py-1.5 select-none"
    >
      <div
        role="toolbar"
        aria-orientation="vertical"
        aria-label={pick({ zh: '主导航', en: 'Primary navigation' })}
        onKeyDown={handleToolbarKeyDown}
        className="flex flex-col items-center gap-1"
      >
        {/* 1. Bots */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              ref={(el) => {
                buttonRefs.current.bots = el;
              }}
              type="button"
              data-testid="rail-bots"
              tabIndex={rovingId === 'bots' ? 0 : -1}
              aria-label={t('nav.bots')}
              aria-current={activeId === 'bots' ? 'page' : undefined}
              onFocus={() => {
                setFocusedId('bots');
              }}
              onClick={(event) => {
                event.currentTarget.blur();
                if (activeId === 'bots') {
                  go(paths.root.getHref());
                  return;
                }
                const saved = getPrefsState().lastActiveRoute;
                const target =
                  saved && /^\/(b|s)\/[^/?#]+/.test(saved)
                    ? saved
                    : paths.root.getHref();
                go(target);
              }}
              className={navBtnClass(activeId === 'bots')}
            >
              <Layers aria-hidden className="size-4" strokeWidth={1.75} />
            </button>
          </TooltipTrigger>
          <TooltipContent side="right">{t('nav.bots')}</TooltipContent>
        </Tooltip>

        {/* 2. Tasks (/mission-control) + warm amber Needs you dot */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              ref={(el) => {
                buttonRefs.current.tasks = el;
              }}
              type="button"
              data-testid="rail-tasks"
              tabIndex={rovingId === 'tasks' ? 0 : -1}
              aria-label={tasksLabel}
              aria-current={activeId === 'tasks' ? 'page' : undefined}
              onFocus={() => {
                setFocusedId('tasks');
              }}
              onClick={(event) => {
                event.currentTarget.blur();
                go(paths.missionControl.getHref());
              }}
              className={navBtnClass(activeId === 'tasks')}
            >
              <ListTodo aria-hidden className="size-4" strokeWidth={1.75} />
              {showNeedsYouDot && (
                <span
                  aria-hidden
                  data-testid="rail-tasks-dot"
                  className="pointer-events-none absolute top-[2px] right-[2px] size-1.5 rounded-full bg-[var(--warning-dot)]"
                />
              )}
            </button>
          </TooltipTrigger>
          <TooltipContent side="right">{tasksLabel}</TooltipContent>
        </Tooltip>

        {/* 3. Automations (/workflows) */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              ref={(el) => {
                buttonRefs.current.automations = el;
              }}
              type="button"
              data-testid="rail-automations"
              tabIndex={rovingId === 'automations' ? 0 : -1}
              aria-label={pick({ zh: '自动化', en: 'Automations' })}
              aria-current={activeId === 'automations' ? 'page' : undefined}
              onFocus={() => {
                setFocusedId('automations');
              }}
              onClick={(event) => {
                event.currentTarget.blur();
                go(paths.workflows.getHref());
              }}
              className={navBtnClass(activeId === 'automations')}
            >
              <CalendarClock
                aria-hidden
                className="size-4"
                strokeWidth={1.75}
              />
            </button>
          </TooltipTrigger>
          <TooltipContent side="right">
            {pick({ zh: '自动化', en: 'Automations' })}
          </TooltipContent>
        </Tooltip>

        {/* 4. Connectors (/connectors) */}
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              ref={(el) => {
                buttonRefs.current.connectors = el;
              }}
              type="button"
              data-testid="rail-connectors"
              tabIndex={rovingId === 'connectors' ? 0 : -1}
              aria-label={t('nav.connectors')}
              aria-current={activeId === 'connectors' ? 'page' : undefined}
              onFocus={() => {
                setFocusedId('connectors');
              }}
              onClick={(event) => {
                event.currentTarget.blur();
                go(paths.connectors.getHref());
              }}
              className={navBtnClass(activeId === 'connectors')}
            >
              <Plug aria-hidden className="size-4" strokeWidth={1.75} />
            </button>
          </TooltipTrigger>
          <TooltipContent side="right">{t('nav.connectors')}</TooltipContent>
        </Tooltip>

        {/* 5. More (Popover: Usage, Shortcuts, Skills) */}
        <Popover open={moreOpen} onOpenChange={setMoreOpen}>
          <Tooltip>
            <TooltipTrigger asChild>
              <PopoverTrigger asChild>
                <button
                  ref={(el) => {
                    buttonRefs.current.more = el;
                  }}
                  type="button"
                  data-testid="rail-more"
                  tabIndex={rovingId === 'more' ? 0 : -1}
                  aria-label={pick({ zh: '更多', en: 'More' })}
                  aria-expanded={moreOpen}
                  onFocus={() => {
                    setFocusedId('more');
                  }}
                  className={navBtnClass(moreOpen)}
                >
                  <Ellipsis aria-hidden className="size-4" strokeWidth={1.75} />
                </button>
              </PopoverTrigger>
            </TooltipTrigger>
            <TooltipContent side="right">
              {pick({ zh: '更多', en: 'More' })}
            </TooltipContent>
          </Tooltip>
          <PopoverContent
            side="right"
            align="start"
            sideOffset={6}
            className="w-48 p-1"
          >
            <button
              type="button"
              onClick={() => {
                setMoreOpen(false);
                getOverlaysActions().openDialog('usage');
              }}
              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent"
            >
              <span className="flex items-center gap-2">
                <BarChart3
                  aria-hidden
                  className="size-3.5 text-muted-foreground"
                />
                <span>{t('nav.usage')}</span>
              </span>
              <span className="font-mono text-2xs text-muted-foreground">
                {shortcutText('app.usage')}
              </span>
            </button>
            <button
              type="button"
              onClick={() => {
                setMoreOpen(false);
                getOverlaysActions().openDialog('shortcuts');
              }}
              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent"
            >
              <span className="flex items-center gap-2">
                <Keyboard
                  aria-hidden
                  className="size-3.5 text-muted-foreground"
                />
                <span>{pick({ zh: '快捷键', en: 'Shortcuts' })}</span>
              </span>
              <span className="font-mono text-2xs text-muted-foreground">
                {shortcutText('app.shortcuts')}
              </span>
            </button>
            <button
              type="button"
              onClick={() => {
                setMoreOpen(false);
                getOverlaysActions().openSettings('agents');
                navigateTo(
                  `${paths.settings.getHref('agents')}?view=skills`,
                  true,
                );
              }}
              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent"
            >
              <span className="flex items-center gap-2">
                <Sparkles
                  aria-hidden
                  className="size-3.5 text-muted-foreground"
                />
                <span>{pick({ zh: 'Skills 技能', en: 'Skills' })}</span>
              </span>
            </button>
          </PopoverContent>
        </Popover>
      </div>

      {/* Bottom Account / Settings Popover */}
      <div className="mt-auto pb-0.5">
        <Popover open={accountOpen} onOpenChange={setAccountOpen}>
          <Tooltip>
            <TooltipTrigger asChild>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  data-testid="rail-account"
                  aria-label={pick({
                    zh: '账户与设置',
                    en: 'Account & settings',
                  })}
                  aria-expanded={accountOpen}
                  className="inline-flex size-7 items-center justify-center rounded-full border border-border bg-secondary text-[11px] font-medium text-foreground transition-[background-color,transform] duration-150 hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
                >
                  {accountInitial}
                </button>
              </PopoverTrigger>
            </TooltipTrigger>
            <TooltipContent side="right">
              {pick({ zh: '账户与设置', en: 'Account & settings' })}
            </TooltipContent>
          </Tooltip>
          <PopoverContent
            side="right"
            align="end"
            sideOffset={6}
            className="w-56 p-1.5"
          >
            {/* Theme 3-way */}
            <div className="px-1.5 pt-1 pb-1.5">
              <div className="mb-1 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '外观主题', en: 'Theme' })}
              </div>
              <div
                role="radiogroup"
                aria-label={pick({ zh: '外观主题', en: 'Theme' })}
                className="grid grid-cols-3 gap-0.5 rounded-[6px] border border-border bg-muted/50 p-0.5"
              >
                {themeOptions.map((opt) => {
                  const Icon = opt.icon;
                  const active = theme === opt.id;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      role="radio"
                      aria-checked={active}
                      onClick={() => {
                        setTheme(opt.id);
                      }}
                      className={cn(
                        'inline-flex items-center justify-center gap-1 rounded-[4px] py-1 text-2xs font-medium transition-colors',
                        active
                          ? 'bg-background text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      <Icon aria-hidden className="size-3" />
                      <span>{opt.label}</span>
                    </button>
                  );
                })}
              </div>
            </div>

            {/* Language */}
            <div className="border-t border-border px-1.5 py-1.5">
              <div className="mb-1 text-2xs font-medium text-muted-foreground">
                {t('settings.language')}
              </div>
              <div
                role="radiogroup"
                aria-label={t('settings.language')}
                className="grid grid-cols-2 gap-0.5 rounded-[6px] border border-border bg-muted/50 p-0.5"
              >
                {(
                  [
                    { id: 'zh-CN', label: '中文' },
                    { id: 'en', label: 'EN' },
                  ] as const
                ).map((item) => {
                  const active = locale === item.id;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="radio"
                      aria-checked={active}
                      onClick={() => {
                        setLocale(item.id);
                      }}
                      className={cn(
                        'inline-flex items-center justify-center gap-1 rounded-[4px] py-1 text-2xs font-medium transition-colors',
                        active
                          ? 'bg-background text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {active && <Check aria-hidden className="size-2.5" />}
                      <span>{item.label}</span>
                    </button>
                  );
                })}
              </div>
            </div>

            {/* Settings & Shortcuts */}
            <div className="border-t border-border pt-1">
              <button
                type="button"
                onClick={() => {
                  setAccountOpen(false);
                  getOverlaysActions().openSettings();
                }}
                className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent"
              >
                <span className="flex items-center gap-2">
                  <Settings
                    aria-hidden
                    className="size-3.5 text-muted-foreground"
                  />
                  <span>{pick({ zh: '设置…', en: 'Settings…' })}</span>
                </span>
                {isDesktop() && (
                  <span className="font-mono text-2xs text-muted-foreground">
                    {shortcutText('app.settings')}
                  </span>
                )}
              </button>
              <button
                type="button"
                onClick={() => {
                  setAccountOpen(false);
                  getOverlaysActions().openDialog('shortcuts');
                }}
                className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent"
              >
                <span className="flex items-center gap-2">
                  <Keyboard
                    aria-hidden
                    className="size-3.5 text-muted-foreground"
                  />
                  <span>{pick({ zh: '快捷键', en: 'Shortcuts' })}</span>
                </span>
                <span className="font-mono text-2xs text-muted-foreground">
                  {shortcutText('app.shortcuts')}
                </span>
              </button>
            </div>
          </PopoverContent>
        </Popover>
      </div>
    </nav>
  );
}
