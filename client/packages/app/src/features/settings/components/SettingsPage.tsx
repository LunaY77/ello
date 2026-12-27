import { ArrowLeft, Search, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { matchesSettingsQuery } from '../model/settings-search';
import {
  ACTIVE_SETTINGS_TABS,
  resolveCanonicalSettingsTab,
  type ActiveSettingsTab,
} from '../model/settings-tabs';

import { AppearanceSection } from './AppearanceSection';
import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { GeneralSection } from './GeneralSection';
import { NotificationsSection } from './NotificationsSection';
import { SettingsSearchProvider } from './SettingsParts';
import { TerminalSection } from './TerminalSection';
import { WorkspacesSection } from './WorkspacesSection';

import { useMacTrafficLightInset } from '@/components/layouts';
import {
  SETTINGS_NAV_GROUPS,
  SettingsNav,
  type SettingsTabId,
} from '@/components/layouts/chrome';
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
import { paths } from '@/config/paths';
import { LiveUsageSection } from '@/features/usage';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { navigateTo } from '@/lib/navigation';
import {
  getOverlaysActions,
  getOverlaysState,
  type SettingsTab,
  useSettingsTab,
} from '@/store/overlays';
import { getPrefsState } from '@/store/prefs';
import { cn } from '@/utils/cn';

/** 供跨分区全文搜索匹配的补充关键词表（与 `SETTINGS_NAV_GROUPS` 8 项分区 1:1 对齐）。 */
const EXTRA_TAB_SEARCH_KEYWORDS: Record<ActiveSettingsTab, string> = {
  general:
    'sendKeyMode enter cmd-enter 发送 消息快捷键 shortcuts 快捷键 keyboard keymap kbd permission 权限 ask accept_edits smart_auto full_access co-authored-by strip git 署名 continue restart 重启 续跑 keep_awake quit_hold about version update release 关于 版本 更新',
  appearance:
    'appearance 外观 语言 theme 主题 light 浅色 dark 深色 system 跟随系统 language locale 简体中文 English font size zoom 字号 缩放 bot floor tint 底色 微光',
  terminal:
    'terminal 终端 shell zsh custom 自定义 font 字体 size 字号 line height 行高 cursor 光标 bar block underline blink 闪烁 scroll copy select paste 剪贴板 右键 option meta webgl gpu ghostty bold ansi scrollback 回滚 缓冲',
  workspaces:
    'workspaces 工作目录 local repo 本地仓库 project projects git worktree branch 分支',
  engines:
    'engines 引擎 models 模型 catalog 目录 skills 技能 context 上下文 vision effort reasoning 推理 claude codex antigravity harness probe 探测',
  notifications:
    'notifications 通知 suppress focused 前台 静默 dnd 免打扰 mute 静音 permission 权限',
  usage:
    'usage 用量 quota 额度 token tokens cost 成本 billing 账单 cache 缓存 limits 限额 provider claude codex antigravity',
  connections:
    'connection connections 连接 status 服务状态 health 健康 wal db observability langfuse 诊断 server url token 地址 令牌 host 主机',
};

function renderSection(
  tab: ActiveSettingsTab,
  options?: {
    embeddedInShell?: boolean;
    defaultDiagnosticsExpanded?: boolean;
    defaultSkillsExpanded?: boolean;
  },
) {
  switch (tab) {
    case 'general':
      return <GeneralSection />;
    case 'appearance':
      return <AppearanceSection />;
    case 'terminal':
      return <TerminalSection />;
    case 'workspaces':
      return <WorkspacesSection />;
    case 'engines':
      return (
        <EnginesSection
          defaultSkillsExpanded={options?.defaultSkillsExpanded}
        />
      );
    case 'notifications':
      return <NotificationsSection />;
    case 'usage':
      return (
        <LiveUsageSection
          embeddedInShell={options?.embeddedInShell ?? true}
          className="min-h-0 flex-1"
        />
      );
    case 'connections':
      return (
        <ConnectionSection
          defaultDiagnosticsExpanded={options?.defaultDiagnosticsExpanded}
        />
      );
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
  /** 供 Storybook / 单测模拟容器宽度（如 720 / 960 / 1280 / 1600）。 */
  viewportWidthOverride?: number;
  /** 供 Storybook 模拟 macOS 红绿灯安全区状态。 */
  simulateMacTrafficLights?: boolean;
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

/**
 * 全页设置外壳：
 * - 宽屏（`>= 960px`）：复用单轨 `272px` `SettingsNav`（8 项分组分区）立于 `--floor` 底板之上，右侧承接圆角 `--paper` 纸面；
 * - 窄屏（`< 960px`）：切换至顶部 `44px` 紧凑返回 + 分区下拉 + 搜索条，避免挤压内容区；
 * - 设置子路径别名（`search`、`shortcuts`、`models`、`agents`、`status`）自动无感重定向至对应分区；
 * - `/settings/usage` 直接铺满纸面渲染宽屏 `LiveUsageSection`（`max-w-[960px]`），其余分区保持 `max-w-[720px]` 舒适读宽。
 */
export function SettingsPage({
  activeTab: controlledTab,
  onTabChange,
  onBack,
  initialSearchQuery = '',
  viewportWidthOverride,
  simulateMacTrafficLights,
}: SettingsPageProps) {
  const { pick } = useI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const storeTab = useSettingsTab();
  const rawTab = controlledTab ?? storeTab;
  const activeTab = resolveCanonicalSettingsTab(rawTab);

  // 记录由子路径别名触发的一次性展开意图（例如 /settings/status 展开诊断、/settings/agents 展开技能目录）
  const [autoExpandDiagnostics, setAutoExpandDiagnostics] = useState(
    () => rawTab === 'status',
  );
  const [autoExpandSkills, setAutoExpandSkills] = useState(
    () => rawTab === 'agents',
  );

  useEffect(() => {
    if (rawTab === 'status') {
      setAutoExpandDiagnostics(true);
    }
    if (rawTab === 'agents') {
      setAutoExpandSkills(true);
    }
    if (rawTab !== activeTab) {
      getOverlaysActions().setSettingsTab(activeTab);
      if (onTabChange) {
        onTabChange(activeTab);
      } else {
        navigateTo(paths.settings.getHref(activeTab), true);
      }
    }
  }, [activeTab, onTabChange, rawTab]);

  const [searchQuery, setSearchQuery] = useState(initialSearchQuery);
  const [narrowSelectOpen, setNarrowSelectOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const narrowSearchInputRef = useRef<HTMLInputElement>(null);
  const [measuredWidth, setMeasuredWidth] = useState<number>(() =>
    typeof viewportWidthOverride === 'number'
      ? viewportWidthOverride
      : typeof window !== 'undefined'
        ? window.innerWidth
        : 1280,
  );

  const effectiveWidth =
    typeof viewportWidthOverride === 'number'
      ? viewportWidthOverride
      : measuredWidth;
  const isNarrow = effectiveWidth < 960;
  const isCompactPadding = effectiveWidth < 768;

  useNativeBrowserOcclusion(isNarrow && narrowSelectOpen);

  useEffect(() => {
    if (!isNarrow && narrowSelectOpen) {
      setNarrowSelectOpen(false);
    }
  }, [isNarrow, narrowSelectOpen]);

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

  const handleSelectTab = useCallback(
    (nextTab: SettingsTabId) => {
      const canonical = resolveCanonicalSettingsTab(nextTab);
      if (searchQuery.trim().length > 0) {
        setSearchQuery('');
      }
      if (canonical !== 'connections') {
        setAutoExpandDiagnostics(false);
      }
      if (canonical !== 'engines') {
        setAutoExpandSkills(false);
      }
      getOverlaysActions().setSettingsTab(canonical);
      if (onTabChange) {
        onTabChange(canonical);
      } else {
        navigateTo(paths.settings.getHref(canonical), true);
      }
    },
    [onTabChange, searchQuery],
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

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      if (hasOpenOverlayLayer()) return;
      if (searchQuery.trim().length > 0) {
        event.preventDefault();
        event.stopPropagation();
        setSearchQuery('');
        return;
      }
      event.preventDefault();
      handleBackToApp();
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => {
      window.removeEventListener('keydown', onKeyDown, true);
    };
  }, [handleBackToApp, searchQuery]);

  const trimmedQuery = searchQuery.trim();

  const searchHits = useMemo(() => {
    if (!trimmedQuery) return null;
    const hits: Array<{ tab: ActiveSettingsTab; sectionMatched: boolean }> = [];
    for (const group of SETTINGS_NAV_GROUPS) {
      for (const item of group.items) {
        const tab = resolveCanonicalSettingsTab(item.id);
        const label = pick(item.label);
        const sectionMatched = matchesSettingsQuery(
          trimmedQuery,
          label,
          item.label.zh,
          item.label.en,
          tab,
        );
        const bodyMatched = matchesSettingsQuery(
          trimmedQuery,
          label,
          item.keywords,
          EXTRA_TAB_SEARCH_KEYWORDS[tab],
        );
        if (sectionMatched || bodyMatched) {
          hits.push({ tab, sectionMatched });
        }
      }
    }
    return hits;
  }, [pick, trimmedQuery]);

  const narrowSearchBox = (
    <div className="relative flex h-7 items-center rounded-[var(--radius-sm)] border border-foreground/[0.08] bg-foreground/[0.05] px-2 transition-colors focus-within:border-ring">
      <Search
        aria-hidden="true"
        className="mr-1.5 size-3.5 shrink-0 text-muted-foreground"
      />
      <input
        ref={narrowSearchInputRef}
        type="search"
        value={searchQuery}
        aria-label={pick({ zh: '搜索设置', en: 'Search settings' })}
        placeholder={pick({ zh: '搜索设置…', en: 'Search settings…' })}
        onChange={(event) => {
          setSearchQuery(event.target.value);
        }}
        className="h-full min-w-0 flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground [&::-webkit-search-cancel-button]:hidden"
      />
      {searchQuery.length > 0 ? (
        <button
          type="button"
          aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
          onClick={() => {
            setSearchQuery('');
            narrowSearchInputRef.current?.focus();
          }}
          className="ml-1 inline-flex size-4 items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground hover:text-foreground"
        >
          <X aria-hidden="true" className="size-3" />
        </button>
      ) : null}
    </div>
  );

  const isFullBleedUsage = !trimmedQuery && activeTab === 'usage';

  return (
    <div
      ref={containerRef}
      data-testid="settings-page"
      data-layout={isNarrow ? 'narrow' : 'wide'}
      className="flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden bg-floor text-foreground"
    >
      {isNarrow ? (
        <header
          data-testid="settings-narrow-bar"
          data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
          className={cn(
            'app-drag-region flex h-[44px] shrink-0 items-center gap-2 pr-3 select-none',
            hasMacTrafficLights ? 'pl-[76px]' : 'pl-3',
          )}
        >
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="settings-back-btn"
            onClick={handleBackToApp}
            className="app-no-drag -ml-1 h-7 shrink-0 gap-1.5 px-2 text-xs font-medium text-foreground"
          >
            <ArrowLeft aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '返回', en: 'Back' })}</span>
          </Button>
          <div className="app-no-drag shrink-0">
            <Select
              open={narrowSelectOpen}
              onOpenChange={setNarrowSelectOpen}
              value={activeTab}
              onValueChange={(value) => {
                const matched = ACTIVE_SETTINGS_TABS.find(
                  (item) => item === value,
                );
                if (matched) {
                  handleSelectTab(matched);
                }
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={pick({
                  zh: '选择设置分区',
                  en: 'Settings section',
                })}
                className="w-[152px] shrink-0 bg-paper"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SETTINGS_NAV_GROUPS.map((group) => (
                  <SelectGroup key={group.id}>
                    <SelectLabel>{pick(group.label)}</SelectLabel>
                    {group.items.map((item) => (
                      <SelectItem key={item.id} value={item.id}>
                        {pick(item.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="app-no-drag min-w-0 flex-1">{narrowSearchBox}</div>
        </header>
      ) : null}

      <div className="flex min-h-0 flex-1 overflow-hidden">
        {!isNarrow ? (
          <SettingsNav
            activeTab={activeTab}
            onSelectTab={handleSelectTab}
            onBack={handleBackToApp}
            searchQuery={searchQuery}
            onSearchQueryChange={setSearchQuery}
            simulateMacTrafficLights={simulateMacTrafficLights}
          />
        ) : null}

        <div
          className={cn(
            'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden',
            isNarrow ? 'px-[10px] pb-[10px]' : 'py-[10px] pr-[10px]',
          )}
        >
          <div
            data-testid="settings-content"
            className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]"
          >
            {isFullBleedUsage ? (
              <LiveUsageSection embeddedInShell className="min-h-0 flex-1" />
            ) : (
              <div
                className={cn(
                  'min-h-0 flex-1 overflow-y-auto py-7',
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
                            <div
                              data-testid={`settings-search-section-${hit.tab}`}
                            >
                              {renderSection(hit.tab, {
                                embeddedInShell: false,
                              })}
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
                        <p className="text-sm font-medium text-foreground">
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
                            narrowSearchInputRef.current?.focus();
                          }}
                        >
                          {pick({ zh: '清空搜索', en: 'Clear search' })}
                        </Button>
                      </div>
                    )
                  ) : (
                    <SettingsSearchProvider query="" sectionMatched={false}>
                      {renderSection(activeTab, {
                        defaultDiagnosticsExpanded: autoExpandDiagnostics,
                        defaultSkillsExpanded: autoExpandSkills,
                      })}
                    </SettingsSearchProvider>
                  )}
                </div>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
