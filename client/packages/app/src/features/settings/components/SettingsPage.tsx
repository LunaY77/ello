import {
  Activity,
  ArrowLeft,
  Bell,
  Bot,
  Cpu,
  FolderGit2,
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
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
} from 'react';

import { matchesSettingsQuery } from '../model/settings-search';

import { AgentsSection } from './AgentsSection';
import { AppearanceSection } from './AppearanceSection';
import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { GeneralSection } from './GeneralSection';
import { ModelsSection } from './ModelsSection';
import { NotificationsSection } from './NotificationsSection';
import { SearchSection } from './SearchSection';
import { SettingsSearchProvider } from './SettingsParts';
import { ShortcutsSection } from './ShortcutsSection';
import { StatusSection } from './StatusSection';
import { TerminalSection } from './TerminalSection';
import { WorkspacesSection } from './WorkspacesSection';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { env } from '@/config/env';
import { paths } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import { navigateTo } from '@/lib/navigation';
import { useHealth } from '@/store/connection';
import {
  getOverlaysActions,
  getOverlaysState,
  SETTINGS_TABS,
  type SettingsTab,
  useSettingsTab,
} from '@/store/overlays';
import { getPrefsState } from '@/store/prefs';
import { cn } from '@/utils/cn';

const TAB_ICONS: Record<SettingsTab, ComponentType<{ className?: string }>> = {
  general: SlidersHorizontal,
  appearance: Sun,
  terminal: Terminal,
  workspaces: FolderGit2,
  shortcuts: Keyboard,
  search: Globe,
  engines: Cpu,
  models: Layers,
  agents: Bot,
  notifications: Bell,
  connections: Plug,
  status: Activity,
};

const WORKSPACE_TABS: readonly SettingsTab[] = [
  'general',
  'appearance',
  'terminal',
  'workspaces',
  'shortcuts',
  'search',
  'engines',
];

const SERVICE_TABS: readonly SettingsTab[] = [
  'models',
  'agents',
  'notifications',
  'connections',
  'status',
];

/** 各分区的跨组搜索索引（分区名 + 行标题 + 副文案关键词）。 */
const TAB_SEARCH_KEYWORDS: Record<SettingsTab, string> = {
  general:
    'general 通用 sendKeyMode enter cmd-enter steer queue 发送 消息快捷键 permission 权限 ask accept_edits smart_auto full_access notifications 系统通知 suppress focused 前台 静默 co-authored-by strip git 署名 continue restart 重启 续跑',
  appearance:
    'appearance 外观 语言 theme 主题 light 浅色 dark 深色 system 跟随系统 language locale 简体中文 English font size zoom 字号 缩放',
  terminal:
    'terminal 终端 shell zsh custom 自定义 font 字体 size 字号 line height 行高 cursor 光标 bar block underline blink 闪烁 scroll copy select paste 剪贴板 右键 option meta webgl gpu bold ansi scrollback 回滚 缓冲',
  workspaces:
    'workspaces 工作目录 local repo 本地仓库 project projects git worktree branch 分支 default 默认',
  shortcuts:
    'shortcuts 快捷键 keyboard keymap kbd 键位 composer 输入框 global 全局 send newline esc',
  search: 'search 联网搜索 web grounding gemini deepseek api key 连通性 测试',
  engines: 'engines 引擎管理 claude codex antigravity harness probe 探测',
  models: 'models 模型配置 catalog 上下文 vision effort',
  agents: 'agents bot bots skills 技能 角色',
  notifications: 'notifications 通知 dnd 免打扰 mute 静音 permission 权限',
  connections: 'connection connections 连接 server url token 地址 令牌',
  status: 'status 服务状态 health 健康 wal db observability 诊断',
};

function renderSection(tab: SettingsTab) {
  switch (tab) {
    case 'general':
      return <GeneralSection />;
    case 'appearance':
      return <AppearanceSection />;
    case 'terminal':
      return <TerminalSection />;
    case 'workspaces':
      return <WorkspacesSection />;
    case 'shortcuts':
      return <ShortcutsSection />;
    case 'search':
      return <SearchSection />;
    case 'engines':
      return <EnginesSection />;
    case 'models':
      return <ModelsSection />;
    case 'agents':
      return <AgentsSection />;
    case 'notifications':
      return <NotificationsSection />;
    case 'connections':
      return <ConnectionSection />;
    case 'status':
      return <StatusSection />;
  }
}

export interface SettingsPageProps {
  /** 可选覆盖当前分区（路由 `/settings/:tab?` 或 Storybook 传入）。 */
  activeTab?: SettingsTab;
  /** 可选分区切换回调；未传时默认通过路由切换 `/settings/:tab`。 */
  onTabChange?: (tab: SettingsTab) => void;
  /** 可选返回应用回调；未传时默认返回先前工作区路径。 */
  onBack?: () => void;
  /** 初始搜索词（供 Storybook 展示空组隐藏 / 零匹配态）。 */
  initialSearchQuery?: string;
  /** 供 Storybook / 单测模拟容器宽度（如 720 / 960 / 1280）。 */
  viewportWidthOverride?: number;
}

function hasOpenOverlayLayer(): boolean {
  if (typeof document === 'undefined') return false;
  const roleMatches = document.body.querySelectorAll(
    '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]',
  );
  for (const el of roleMatches) {
    if (el.getAttribute('aria-hidden') === 'true') continue;
    if (el.getAttribute('data-state') === 'closed') continue;
    return true;
  }
  const poppers = document.body.querySelectorAll(
    '[data-radix-popper-content-wrapper]',
  );
  for (const wrapper of poppers) {
    if (wrapper.querySelector('[data-slot="tooltip-content"]')) continue;
    const closed = wrapper.querySelector('[data-state="closed"]');
    const open = wrapper.querySelector('[data-state="open"]');
    if (open || !closed) {
      return true;
    }
  }
  return false;
}

/** C29 · 全页 Settings 框架：单层 36px PageHeader 返回槽位 + 280px 左导航/窄屏 Select + 居中 720px 内容列。 */
export function SettingsPage({
  activeTab: controlledTab,
  onTabChange,
  onBack,
  initialSearchQuery = '',
  viewportWidthOverride,
}: SettingsPageProps) {
  const { t, pick } = useI18n();
  const storeTab = useSettingsTab();
  const activeTab = controlledTab ?? storeTab;
  const version = useHealth()?.version ?? null;

  const [searchQuery, setSearchQuery] = useState(initialSearchQuery);
  const containerRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const [measuredWidth, setMeasuredWidth] = useState<number>(() =>
    typeof viewportWidthOverride === 'number'
      ? viewportWidthOverride
      : typeof window !== 'undefined'
        ? window.innerWidth
        : 1280,
  );

  useEffect(() => {
    if (typeof viewportWidthOverride === 'number') {
      setMeasuredWidth(viewportWidthOverride);
      return undefined;
    }
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const { width, height } = entry.contentRect;
      if (width === 0 || height === 0) return;
      setMeasuredWidth(width);
    });
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, [viewportWidthOverride]);

  const effectiveWidth =
    typeof viewportWidthOverride === 'number'
      ? viewportWidthOverride
      : measuredWidth;
  const isNarrow = effectiveWidth < 960;
  const isCompactPadding = effectiveWidth < 768;

  const tabLabels: Record<SettingsTab, string> = useMemo(
    () => ({
      general: t('settings.general'),
      appearance: t('settings.appearance'),
      terminal: t('panel.tabTerminal'),
      workspaces: pick({ zh: '工作目录', en: 'Workspaces' }),
      shortcuts: pick({ zh: '快捷键', en: 'Shortcuts' }),
      search: t('settings.search'),
      engines: t('settings.engines'),
      models: pick({ zh: '模型配置', en: 'Models' }),
      agents: pick({ zh: 'Bots 与技能', en: 'Bots & Skills' }),
      notifications: pick({ zh: '通知', en: 'Notifications' }),
      connections: pick({ zh: '连接', en: 'Connection' }),
      status: pick({ zh: '服务状态', en: 'Status' }),
    }),
    [pick, t],
  );

  const handleSelectTab = useCallback(
    (nextTab: SettingsTab) => {
      getOverlaysActions().setSettingsTab(nextTab);
      if (onTabChange) {
        onTabChange(nextTab);
      } else {
        navigateTo(paths.settings.getHref(nextTab), true);
      }
    },
    [onTabChange],
  );

  const handleBackToApp = useCallback(() => {
    if (onBack) {
      onBack();
      return;
    }
    const prev = getOverlaysState().previousWorkspaceRoute;
    const fallback = getPrefsState().lastActiveRoute;
    const target =
      prev && !prev.startsWith('/settings')
        ? prev
        : fallback && !fallback.startsWith('/settings')
          ? fallback
          : paths.root.getHref();
    navigateTo(target);
  }, [onBack]);

  // Esc 安全层级：先放行打开的浮层 → 再清空搜索框 → 均静息时返回应用
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      if (hasOpenOverlayLayer()) return;
      if (searchQuery.trim().length > 0) {
        event.preventDefault();
        setSearchQuery('');
        return;
      }
      event.preventDefault();
      handleBackToApp();
    };
    window.addEventListener('keydown', onKeyDown, { capture: true });
    return () => {
      window.removeEventListener('keydown', onKeyDown, { capture: true });
    };
  }, [handleBackToApp, searchQuery]);

  const trimmedQuery = searchQuery.trim();

  const searchHits = useMemo(() => {
    if (!trimmedQuery) return null;
    const hits: Array<{ tab: SettingsTab; sectionMatched: boolean }> = [];
    for (const tab of [...WORKSPACE_TABS, ...SERVICE_TABS]) {
      const label = tabLabels[tab];
      const sectionMatched = matchesSettingsQuery(trimmedQuery, label, tab);
      const bodyMatched = matchesSettingsQuery(
        trimmedQuery,
        label,
        TAB_SEARCH_KEYWORDS[tab],
      );
      if (sectionMatched || bodyMatched) {
        hits.push({ tab, sectionMatched });
      }
    }
    return hits;
  }, [tabLabels, trimmedQuery]);

  const matchedTabSet = useMemo(
    () => (searchHits ? new Set(searchHits.map((hit) => hit.tab)) : null),
    [searchHits],
  );

  const renderNavItem = (tab: SettingsTab) => {
    const Icon = TAB_ICONS[tab];
    const isActive = !trimmedQuery && activeTab === tab;
    const isSearchHit = matchedTabSet !== null && matchedTabSet.has(tab);
    return (
      <button
        key={tab}
        type="button"
        role="tab"
        aria-selected={isActive}
        data-testid={`settings-nav-${tab}`}
        onClick={() => {
          if (trimmedQuery) {
            setSearchQuery('');
          }
          handleSelectTab(tab);
        }}
        className={cn(
          'flex h-7 w-full items-center gap-2 rounded-[6px] px-2 text-left text-[12px] transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
          isActive || isSearchHit
            ? 'bg-accent font-medium text-foreground'
            : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
        )}
      >
        <Icon aria-hidden="true" className="size-3.5 shrink-0 opacity-80" />
        <span className="truncate">{tabLabels[tab]}</span>
      </button>
    );
  };

  const searchBox = (
    <div className="relative flex h-7 items-center rounded-[6px] border border-border bg-background/70 px-2 transition-colors focus-within:border-[var(--ring)] focus-within:ring-1 focus-within:ring-ring hover:border-[var(--input)]">
      <Search
        aria-hidden="true"
        className="mr-1.5 size-3.5 shrink-0 text-muted-foreground"
      />
      <input
        ref={searchInputRef}
        type="search"
        value={searchQuery}
        aria-label={pick({ zh: '搜索设置', en: 'Search settings' })}
        placeholder={pick({ zh: '搜索设置…', en: 'Search settings…' })}
        onChange={(event) => {
          setSearchQuery(event.target.value);
        }}
        className="h-full min-w-0 flex-1 bg-transparent text-[12px] text-foreground outline-none placeholder:text-muted-foreground [&::-webkit-search-cancel-button]:hidden"
      />
      {searchQuery.length > 0 && (
        <button
          type="button"
          aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
          onClick={() => {
            setSearchQuery('');
            searchInputRef.current?.focus();
          }}
          className="ml-1 inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground"
        >
          <X aria-hidden="true" className="size-3" />
        </button>
      )}
    </div>
  );

  return (
    <div
      ref={containerRef}
      data-testid="settings-page"
      data-layout={isNarrow ? 'narrow' : 'wide'}
      className="flex h-full min-h-0 flex-1 flex-col bg-background"
    >
      <PageHeader>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          data-testid="settings-back-btn"
          onClick={handleBackToApp}
          className="app-no-drag -ml-1 h-7 gap-1.5 px-2 text-[12px] font-medium text-foreground"
        >
          <ArrowLeft aria-hidden="true" className="size-3.5" />
          <span>{pick({ zh: '返回应用', en: 'Back to app' })}</span>
        </Button>
      </PageHeader>

      {isNarrow && (
        <div
          data-testid="settings-narrow-bar"
          className="flex shrink-0 items-center gap-2 border-b border-border bg-sidebar/70 px-5 py-2"
        >
          <Select
            value={activeTab}
            onValueChange={(value) => {
              const matched = SETTINGS_TABS.find((item) => item === value);
              if (matched) {
                if (trimmedQuery) setSearchQuery('');
                handleSelectTab(matched);
              }
            }}
          >
            <SelectTrigger
              size="sm"
              aria-label={pick({ zh: '选择设置分区', en: 'Settings section' })}
              className="w-[172px] shrink-0"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectLabel>WORKSPACE</SelectLabel>
                {WORKSPACE_TABS.map((tab) => (
                  <SelectItem key={tab} value={tab}>
                    {tabLabels[tab]}
                  </SelectItem>
                ))}
              </SelectGroup>
              <SelectGroup>
                <SelectLabel>SERVICES</SelectLabel>
                {SERVICE_TABS.map((tab) => (
                  <SelectItem key={tab} value={tab}>
                    {tabLabels[tab]}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <div className="min-w-0 flex-1">{searchBox}</div>
        </div>
      )}

      <div className="flex min-h-0 flex-1">
        {!isNarrow && (
          <aside
            data-testid="settings-sidebar"
            className="flex w-[280px] shrink-0 flex-col gap-3 border-r border-border bg-sidebar p-3"
          >
            {searchBox}
            <nav
              role="tablist"
              aria-orientation="vertical"
              aria-label={t('nav.settings')}
              className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto"
            >
              <div className="flex flex-col gap-0.5">
                <div className="px-2 pt-1 pb-0.5 text-[10px] font-medium tracking-wider text-muted-foreground uppercase">
                  WORKSPACE
                </div>
                {WORKSPACE_TABS.map(renderNavItem)}
              </div>

              <div className="flex flex-col gap-0.5">
                <div className="px-2 pt-1 pb-0.5 text-[10px] font-medium tracking-wider text-muted-foreground uppercase">
                  SERVICES
                </div>
                {SERVICE_TABS.map(renderNavItem)}
              </div>
            </nav>

            <div className="border-t border-border/70 px-2 pt-2 text-[11px] text-muted-foreground">
              Ello App {env.appVersion}
              {version && ` · ${pick({ zh: '服务', en: 'Server' })} ${version}`}
            </div>
          </aside>
        )}

        <div
          data-testid="settings-content"
          className={cn(
            'min-w-0 flex-1 overflow-y-auto bg-background py-7',
            isCompactPadding ? 'px-5' : 'px-8',
          )}
        >
          <div className="mx-auto w-full max-w-[720px]">
            {trimmedQuery ? (
              searchHits && searchHits.length > 0 ? (
                <div className="flex flex-col gap-8">
                  {searchHits.map((hit) => (
                    <SettingsSearchProvider
                      key={hit.tab}
                      query={trimmedQuery}
                      sectionMatched={hit.sectionMatched}
                    >
                      <div data-testid={`settings-search-section-${hit.tab}`}>
                        {renderSection(hit.tab)}
                      </div>
                    </SettingsSearchProvider>
                  ))}
                </div>
              ) : (
                <div
                  data-testid="settings-search-empty"
                  className="flex flex-col items-center justify-center gap-3 py-20 text-center"
                >
                  <Search
                    aria-hidden="true"
                    className="size-7 text-muted-foreground/50"
                  />
                  <p className="text-[13px] font-medium text-foreground">
                    {pick({
                      zh: '未找到匹配设置',
                      en: 'No matching settings found',
                    })}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setSearchQuery('');
                      searchInputRef.current?.focus();
                    }}
                  >
                    {pick({ zh: '清空搜索', en: 'Clear search' })}
                  </Button>
                </div>
              )
            ) : (
              <SettingsSearchProvider query="" sectionMatched={false}>
                {renderSection(activeTab)}
              </SettingsSearchProvider>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
