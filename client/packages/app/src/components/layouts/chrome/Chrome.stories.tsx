import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';

import { AppSidebar } from './AppSidebar';
import { ChromeLocaleContext, useChromeI18n } from './chrome-i18n';
import {
  deriveSidebarVisualState,
  isImeComposingEvent,
  SETTINGS_NAV_GROUPS,
  type BotGroup,
  type NeedsYouItem,
  type QuotaSlotContext,
  type SettingsTabId,
  type SidebarBot,
  type SidebarMode,
  type SidebarNavItemId,
  type ThemeMode,
  type ZoomLevel,
} from './chrome-types';
import { SettingsNav } from './SettingsNav';
import { TopBar } from './TopBar';

import {
  ClaudeBrandIcon,
  getAvatarHueSync,
  NEUTRAL_AVATAR_HUE,
} from '@/components/bot-avatar';
import type { Locale } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const SAMPLE_NEEDS_YOU: readonly NeedsYouItem[] = [
  {
    id: 'ny-1',
    title: {
      zh: '连接器拆分放 12 月还是 1 月？',
      en: 'Ship connector split in Dec or Jan?',
    },
    botId: 'bot-lead',
    botName: '主控',
    botAvatar: 'preset:lead',
    waitingDuration: { zh: '40 分钟', en: '40m' },
    waitingMinutes: 40,
  },
  {
    id: 'ny-2',
    title: {
      zh: '连接器空状态选哪一版？',
      en: 'Which empty state for Connectors?',
    },
    botId: 'bot-designer',
    botName: '设计',
    botAvatar: 'preset:designer',
    waitingDuration: { zh: '26 分钟', en: '26m' },
    waitingMinutes: 26,
  },
  {
    id: 'ny-3',
    title: {
      zh: 'OneBot 默认用哪种连接？',
      en: 'Default OneBot transport mode?',
    },
    botId: 'bot-backend',
    botName: '后端',
    botAvatar: 'preset:backend',
    waitingDuration: { zh: '14 分钟', en: '14m' },
    waitingMinutes: 14,
  },
  {
    id: 'ny-4',
    title: {
      zh: '是否开启夜间自动巡检 PR 队列？',
      en: 'Enable overnight PR health patrol?',
    },
    botId: 'bot-ops',
    botName: '运维',
    botAvatar: 'preset:ops',
    waitingDuration: { zh: '8 分钟', en: '8m' },
    waitingMinutes: 8,
  },
  {
    id: 'ny-5',
    title: {
      zh: 'Storybook 暗色纸面确认定稿？',
      en: 'Approve dark paper surface token?',
    },
    botId: 'bot-frontend',
    botName: '前端',
    botAvatar: 'preset:frontend',
    waitingDuration: { zh: '3 分钟', en: '3m' },
    waitingMinutes: 3,
  },
  {
    id: 'ny-6',
    title: {
      zh: '文档站点是否切双语路由？',
      en: 'Switch docs site to bilingual routes?',
    },
    botId: 'bot-docs',
    botName: '文档',
    botAvatar: 'preset:studio',
    waitingDuration: { zh: '1 分钟', en: '1m' },
    waitingMinutes: 1,
  },
];

const SAMPLE_UNGROUPED_BOTS: readonly SidebarBot[] = [
  {
    id: 'bot-lead',
    name: '主控',
    avatar: 'preset:lead',
    lastSummary: {
      zh: '连接器拆分放哪个月？',
      en: 'Dec or Jan for connector split?',
    },
    lastActivityTime: { zh: '刚刚', en: 'now' },
    status: 'needs_you',
    pendingCount: 1,
    unread: true,
    unreadCount: 4,
    activeSessions: [
      {
        id: 'sess-lead-1',
        title: { zh: '连接器拆分评审', en: 'Connector split review' },
        status: 'needs_you',
        unread: true,
        active: true,
      },
      {
        id: 'sess-lead-2',
        title: { zh: '双端契约巡检', en: 'Dual-end contract check' },
        status: 'running',
        unread: true,
      },
      {
        id: 'sess-lead-3',
        title: { zh: '发布窗口同步', en: 'Release window sync' },
        status: 'running',
      },
    ],
    overflowCount: 2,
    totalLiveSessionCount: 5,
    runningSessionCount: 4,
    totalSessionCount: 14,
  },
  {
    id: 'bot-docs',
    name: '文档',
    avatar: 'preset:studio',
    lastSummary: {
      zh: 'API 文档初稿完成',
      en: 'API guide first draft done',
    },
    lastActivityTime: { zh: '12m', en: '12m' },
    status: 'idle',
  },
];

const SAMPLE_GROUPS: readonly BotGroup[] = [
  {
    id: 'grp-product',
    name: { zh: '产品研发', en: 'Product Engineering' },
    collapsed: false,
    bots: [
      {
        id: 'bot-frontend',
        name: '前端',
        avatar: 'preset:frontend',
        lastSummary: {
          zh: '写连接器页窄屏布局',
          en: 'Refining narrow layout for Connectors',
        },
        lastActivityTime: { zh: '2m', en: '2m' },
        status: 'running',
        pendingCount: 0,
        unreadCount: 2,
        activeSessions: [
          {
            id: 'sess-fe-1',
            title: { zh: '侧栏对齐检查', en: 'Sidebar axis audit' },
            status: 'running',
            delegatedFromBotName: '主控',
            unread: true,
          },
          {
            id: 'sess-fe-2',
            title: { zh: '启动器响应式调试', en: 'Launcher compact layout' },
            status: 'running',
          },
        ],
        overflowCount: 0,
        totalLiveSessionCount: 2,
        runningSessionCount: 2,
        totalSessionCount: 8,
      },
      {
        id: 'bot-backend',
        name: '后端',
        avatar: 'preset:backend',
        lastSummary: {
          zh: 'OneBot 默认用哪种连接？',
          en: 'Default OneBot transport mode?',
        },
        lastActivityTime: { zh: '4m', en: '4m' },
        status: 'needs_you',
        pendingCount: 1,
      },
      {
        id: 'bot-designer',
        name: '设计',
        avatar: 'preset:designer',
        lastSummary: {
          zh: '已定稿桌面壳层坐标规格',
          en: 'Finalized desktop chrome coordinate spec',
        },
        lastActivityTime: { zh: '18m', en: '18m' },
        status: 'needs_you',
        pendingCount: 1,
      },
    ],
  },
  {
    id: 'grp-ops',
    name: { zh: '质量与运维', en: 'QA & Operations' },
    collapsed: true,
    bots: [
      {
        id: 'bot-ops',
        name: '运维',
        avatar: 'preset:ops',
        lastSummary: {
          zh: '夜间 CI 巡检待确认',
          en: 'Overnight CI patrol awaiting sign-off',
        },
        lastActivityTime: { zh: '25m', en: '25m' },
        status: 'needs_you',
        pendingCount: 1,
      },
      {
        id: 'bot-qa',
        name: '验收',
        avatar: 'preset:acceptance',
        lastSummary: {
          zh: 'Electron 40 冒烟全绿',
          en: 'Electron 40 smoke suite green',
        },
        lastActivityTime: { zh: '1h', en: '1h' },
        status: 'idle',
      },
    ],
  },
];

const LONG_EN_NEEDS_YOU: readonly NeedsYouItem[] = [
  {
    id: 'en-ny-1',
    title:
      'Should we switch workspace synchronization queues before freezing the Q1 release candidate?',
    botId: 'en-lead',
    botName: 'Principal Architecture Coordinator',
    botAvatar: 'preset:lead',
    waitingDuration: '52m',
    waitingMinutes: 52,
  },
  {
    id: 'en-ny-2',
    title:
      'Confirm rate-limit fallback strategy for multi-region inference providers under peak traffic',
    botId: 'en-be',
    botName: 'Distributed Systems Specialist',
    botAvatar: 'preset:backend',
    waitingDuration: '19m',
    waitingMinutes: 19,
  },
];

const LONG_EN_BOTS: readonly SidebarBot[] = [
  {
    id: 'en-lead',
    name: 'Principal Architecture Coordinator',
    avatar: 'preset:lead',
    lastSummary:
      'Reviewing cross-platform Electron 40 titlebar alignment & OKLCH floor contrast matrix',
    lastActivityTime: 'just now',
    status: 'needs_you',
    pendingCount: 1,
    unread: true,
  },
];

const LONG_EN_GROUPS: readonly BotGroup[] = [
  {
    id: 'en-grp-1',
    name: 'Cross-Platform Desktop Infrastructure & Release Engineering',
    collapsed: false,
    bots: [
      {
        id: 'en-be',
        name: 'Distributed Systems Specialist',
        avatar: 'preset:backend',
        lastSummary:
          'Benchmarking SQLite WAL writer pool contention under concurrent SSE fan-out',
        lastActivityTime: '3m',
        status: 'running',
        pendingCount: 1,
      },
    ],
  },
  {
    id: 'en-grp-2',
    name: 'Autonomous Quality Assurance & Accessibility Verification',
    collapsed: true,
    bots: [
      {
        id: 'en-qa',
        name: 'Accessibility Verification Guardian',
        avatar: 'preset:acceptance',
        lastSummary: 'All 94 Storybook suites verified in light and dark modes',
        lastActivityTime: '41m',
        status: 'needs_you',
        pendingCount: 2,
      },
      {
        id: 'en-ops',
        name: 'Infrastructure Steward',
        avatar: 'preset:ops',
        lastSummary: 'Worktree cleanup completed',
        lastActivityTime: '2h',
        status: 'idle',
      },
    ],
  },
];

/** Storybook 专用：仅在当前 story 子树隔离覆盖语言，不写入全局 prefs/localStorage。 */
function LocaleSeed({
  locale,
  children,
}: {
  locale: Locale;
  children: ReactNode;
}) {
  return (
    <ChromeLocaleContext.Provider value={locale}>
      {children}
    </ChromeLocaleContext.Provider>
  );
}

/** 模拟左下角多供应商额度插槽（同时演示 72px 收起态微瓦片与 272px 展开态摘要行）。 */
function QuotaSlotStub({ collapsed }: QuotaSlotContext) {
  const { pick } = useChromeI18n();
  if (collapsed) {
    return (
      <button
        type="button"
        aria-label={pick({
          zh: 'Claude 剩余额度 64%',
          en: 'Claude quota 64% remaining',
        })}
        className="ello-press-subtle mx-auto flex h-[36px] w-[52px] flex-col items-center justify-center gap-[4px] rounded-[var(--radius-md)] text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground"
      >
        <span className="text-2xs leading-none font-medium tabular-nums">
          64%
        </span>
        <span className="h-[3px] w-[30px] overflow-hidden rounded-full bg-foreground/[0.09]">
          <span className="block h-full w-[64%] rounded-full bg-muted-foreground" />
        </span>
      </button>
    );
  }
  return (
    <button
      type="button"
      className="ello-press-subtle flex h-[32px] w-full items-center gap-[7px] rounded-[var(--radius-md)] px-[9px] text-xs text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground"
    >
      <ClaudeBrandIcon className="size-[13px] shrink-0 text-foreground" />
      <span className="font-medium whitespace-nowrap text-foreground">
        Claude
      </span>
      <span className="ml-auto text-2xs whitespace-nowrap tabular-nums">
        {pick({ zh: '剩余 64%', en: '64% left' })}
      </span>
      <span className="h-[4px] w-[28px] shrink-0 overflow-hidden rounded-full bg-foreground/[0.09]">
        <span className="block h-full w-[64%] rounded-full bg-muted-foreground" />
      </span>
      <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
        +2
      </span>
    </button>
  );
}

/** 模拟 macOS Electron hiddenInset 红绿灯（严格落位于 x: 12..64px, y: 16..28px）。 */
function MacTrafficLightsOverlay({ visible }: { visible: boolean }) {
  if (!visible) return null;
  return (
    <div
      aria-hidden="true"
      data-testid="story-mac-traffic-lights"
      className="pointer-events-none absolute top-[16px] left-[12px] z-[30] flex items-center gap-[8px]"
    >
      <span className="size-[12px] rounded-full bg-destructive ring-1 ring-foreground/15 ring-inset" />
      <span className="size-[12px] rounded-full bg-warning-dot ring-1 ring-foreground/15 ring-inset" />
      <span className="size-[12px] rounded-full bg-success ring-1 ring-foreground/15 ring-inset" />
    </div>
  );
}

function WindowFrame({
  botAvatar,
  botSeed,
  showTrafficLights = true,
  width = 1040,
  height = 680,
  children,
}: {
  botAvatar?: string | null;
  botSeed?: string | null;
  showTrafficLights?: boolean;
  width?: number;
  height?: number;
  children: ReactNode;
}) {
  const hueInfo =
    botAvatar || botSeed
      ? (getAvatarHueSync(botAvatar, botSeed) ?? NEUTRAL_AVATAR_HUE)
      : NEUTRAL_AVATAR_HUE;

  const floorVars = {
    '--bot-hue': String(hueInfo.hue),
    '--bot-chroma': String(hueInfo.chroma),
  } as CSSProperties;

  return (
    <div
      data-bot-floor=""
      style={{ ...floorVars, width: `${width}px`, height: `${height}px` }}
      className="relative flex max-w-full overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor text-foreground shadow-lg transition-colors duration-[220ms]"
    >
      <MacTrafficLightsOverlay visible={showTrafficLights} />
      {children}
    </div>
  );
}

interface HistoryEntry {
  zoomLevel: ZoomLevel;
  botId: string;
  sessionTitle: { zh: string; en: string };
}

/** 完整交互式壳层联动演示（含推开侧栏、悬停展开、三态切换、Bot 底色动态联动、历史栈与 13 项设置目录）。 */
function InteractiveChromeShowcaseInner({
  storyLocale,
  onToggleLocale,
}: {
  storyLocale: Locale;
  onToggleLocale: () => void;
}) {
  const { pick } = useChromeI18n();
  const [pinned, setPinned] = useState(true);
  const [hoverPeek, setHoverPeek] = useState(false);
  // 与侧栏同步派生视觉三态，杜绝经由 useEffect 回传造成的单帧双 Toggle 按钮闪烁。
  const visualState = deriveSidebarVisualState(pinned, hoverPeek);
  const [mode, setMode] = useState<SidebarMode>('workspace');
  const [activeNavId, setActiveNavId] = useState<SidebarNavItemId | null>(null);
  const [activeSettingsTab, setActiveSettingsTab] =
    useState<SettingsTabId>('general');
  const [groups, setGroups] = useState<readonly BotGroup[]>(SAMPLE_GROUPS);
  const [hasMacLights, setHasMacLights] = useState(true);
  const [dndEnabled, setDndEnabled] = useState(false);
  const [sessionMenuOpen, setSessionMenuOpen] = useState(false);
  const [themeMode, setThemeMode] = useState<ThemeMode>(() =>
    typeof document !== 'undefined' &&
    document.documentElement.classList.contains('dark')
      ? 'dark'
      : 'light',
  );

  // 同步 Storybook 顶栏主题工具切换，确保底栏太阳/月亮图标与实时主题一致。
  useEffect(() => {
    if (typeof document === 'undefined') return;
    const root = document.documentElement;
    const sync = () => {
      setThemeMode(root.classList.contains('dark') ? 'dark' : 'light');
    };
    const observer = new MutationObserver(sync);
    observer.observe(root, { attributes: true, attributeFilter: ['class'] });
    return () => {
      observer.disconnect();
    };
  }, []);

  const handlePinnedChange = useCallback((next: boolean) => {
    setPinned(next);
    setHoverPeek(false);
  }, []);

  const allBots = useMemo(
    () => [...SAMPLE_UNGROUPED_BOTS, ...groups.flatMap((group) => group.bots)],
    [groups],
  );

  const [history, setHistory] = useState<HistoryEntry[]>([
    {
      zoomLevel: 'session',
      botId: 'bot-lead',
      sessionTitle: { zh: '主对话', en: 'Home Chat' },
    },
  ]);
  const [historyIndex, setHistoryIndex] = useState(0);

  const currentEntry = history[historyIndex] ?? history[0];
  const activeBot =
    allBots.find((bot) => bot.id === currentEntry?.botId) ?? allBots[0];

  const pushEntry = useCallback(
    (entry: HistoryEntry) => {
      setHistory((prev) => [...prev.slice(0, historyIndex + 1), entry]);
      setHistoryIndex((prev) => prev + 1);
      setActiveNavId(null);
      setMode('workspace');
    },
    [historyIndex],
  );

  const navigateZoom = useCallback(
    (targetZoom: ZoomLevel) => {
      const targetBotId = activeBot?.id ?? 'bot-lead';
      const targetSessionTitle = currentEntry?.sessionTitle ?? {
        zh: '主对话',
        en: 'Home Chat',
      };
      if (
        mode === 'workspace' &&
        currentEntry?.zoomLevel === targetZoom &&
        currentEntry.botId === targetBotId
      ) {
        return;
      }
      pushEntry({
        zoomLevel: targetZoom,
        botId: targetBotId,
        sessionTitle: targetSessionTitle,
      });
    },
    [activeBot?.id, currentEntry, mode, pushEntry],
  );

  // Storybook 交互快捷键：支持 ⌘⇧H 直达所有 Bot、⌘⇧L 直达当前 Bot 会话、⌘↑/⌘↓ 浏览态变焦、⌘B 切侧栏与 ⌘[/⌘] 历史前进后退。
  useEffect(() => {
    const isEditableTarget = (target: EventTarget | null): boolean => {
      if (!(target instanceof HTMLElement)) return false;
      const tag = target.tagName;
      if (
        tag === 'INPUT' ||
        tag === 'TEXTAREA' ||
        tag === 'SELECT' ||
        target.isContentEditable
      ) {
        return true;
      }
      const role = target.getAttribute('role');
      return role === 'textbox' || role === 'combobox' || role === 'searchbox';
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.repeat || isImeComposingEvent(event)) return;
      const mod = event.metaKey || event.ctrlKey;
      if (!mod || event.altKey) return;

      const lowerKey = event.key.toLowerCase();
      if (event.shiftKey && lowerKey === 'h') {
        event.preventDefault();
        navigateZoom('all-bots');
        return;
      }
      if (event.shiftKey && lowerKey === 'l') {
        event.preventDefault();
        navigateZoom('bot-sessions');
        return;
      }

      if (isEditableTarget(event.target)) return;

      if (
        !event.shiftKey &&
        event.key === 'ArrowUp' &&
        mode === 'workspace' &&
        !sessionMenuOpen
      ) {
        const zoom = currentEntry?.zoomLevel ?? 'session';
        if (zoom === 'session') {
          event.preventDefault();
          navigateZoom('bot-sessions');
        } else if (zoom === 'bot-sessions') {
          event.preventDefault();
          navigateZoom('all-bots');
        }
        return;
      }
      if (
        !event.shiftKey &&
        event.key === 'ArrowDown' &&
        mode === 'workspace' &&
        !sessionMenuOpen
      ) {
        const zoom = currentEntry?.zoomLevel ?? 'session';
        if (zoom === 'all-bots') {
          event.preventDefault();
          navigateZoom('bot-sessions');
        } else if (zoom === 'bot-sessions') {
          event.preventDefault();
          navigateZoom('session');
        }
        return;
      }
      if (!event.shiftKey && lowerKey === 'b' && mode === 'workspace') {
        event.preventDefault();
        handlePinnedChange(!pinned);
        return;
      }
      if (!event.shiftKey && event.key === '[' && mode === 'workspace') {
        if (historyIndex > 0) {
          event.preventDefault();
          setHistoryIndex((prev) => Math.max(0, prev - 1));
        }
        return;
      }
      if (!event.shiftKey && event.key === ']' && mode === 'workspace') {
        if (historyIndex < history.length - 1) {
          event.preventDefault();
          setHistoryIndex((prev) => Math.min(history.length - 1, prev + 1));
        }
      }
    };

    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [
    currentEntry?.zoomLevel,
    handlePinnedChange,
    history.length,
    historyIndex,
    mode,
    navigateZoom,
    pinned,
    sessionMenuOpen,
  ]);

  const handleToggleGroup = useCallback((groupId: string) => {
    setGroups((prev) =>
      prev.map((group) =>
        group.id === groupId
          ? { ...group, collapsed: !group.collapsed }
          : group,
      ),
    );
  }, []);

  const activeSettingsSection = useMemo(() => {
    for (const group of SETTINGS_NAV_GROUPS) {
      const hit = group.items.find((item) => item.id === activeSettingsTab);
      if (hit) return hit;
    }
    return SETTINGS_NAV_GROUPS[0]?.items[0];
  }, [activeSettingsTab]);

  const botFloorHue =
    currentEntry?.zoomLevel === 'all-bots' || mode === 'settings'
      ? null
      : activeBot;

  return (
    <WindowFrame
      botAvatar={botFloorHue?.avatar}
      botSeed={botFloorHue?.id}
      showTrafficLights={hasMacLights}
      width={1060}
      height={680}
    >
      {mode === 'settings' ? (
        <SettingsNav
          activeTab={activeSettingsTab}
          onSelectTab={setActiveSettingsTab}
          onBack={() => {
            setMode('workspace');
          }}
          simulateMacTrafficLights={hasMacLights}
        />
      ) : (
        <AppSidebar
          pinned={pinned}
          onPinnedChange={handlePinnedChange}
          hoverPeek={hoverPeek}
          onHoverPeekChange={setHoverPeek}
          activeNavId={activeNavId}
          onSelectNav={(id) => {
            setActiveNavId(id);
          }}
          needsYouItems={SAMPLE_NEEDS_YOU}
          onSelectNeedsYou={(item) => {
            pushEntry({
              zoomLevel: 'session',
              botId: item.botId,
              sessionTitle:
                typeof item.title === 'string'
                  ? { zh: item.title, en: item.title }
                  : item.title,
            });
          }}
          onViewAllNeedsYou={() => {
            setActiveNavId('tasks');
          }}
          ungroupedBots={SAMPLE_UNGROUPED_BOTS}
          groups={groups}
          activeBotId={activeBot?.id ?? null}
          onSelectBot={(bot) => {
            pushEntry({
              zoomLevel: 'session',
              botId: bot.id,
              sessionTitle: { zh: '主对话', en: 'Home Chat' },
            });
          }}
          onToggleGroup={handleToggleGroup}
          onCreateBot={() => {}}
          onCreateGroup={() => {}}
          quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
          host={{
            id: 'local',
            label: { zh: '本机', en: 'This Mac' },
            status: 'online',
          }}
          dndEnabled={dndEnabled}
          onToggleDnd={() => {
            setDndEnabled((prev) => !prev);
          }}
          themeMode={themeMode}
          onToggleTheme={() => {
            const root = document.documentElement;
            const nextDark = !root.classList.contains('dark');
            root.classList.toggle('dark', nextDark);
            root.style.colorScheme = nextDark ? 'dark' : 'light';
            setThemeMode(nextDark ? 'dark' : 'light');
          }}
          onOpenSettings={() => {
            setMode('settings');
          }}
          simulateMacTrafficLights={hasMacLights}
          isMac
        />
      )}

      <div
        className={cn(
          'flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]',
          mode === 'settings' && 'pt-[10px]',
        )}
      >
        {mode === 'workspace' ? (
          <TopBar
            sidebarVisualState={visualState}
            sidebarMode={mode}
            onToggleSidebar={() => {
              handlePinnedChange(!pinned);
            }}
            canGoBack={historyIndex > 0}
            canGoForward={historyIndex < history.length - 1}
            onGoBack={() => {
              setHistoryIndex((prev) => Math.max(0, prev - 1));
            }}
            onGoForward={() => {
              setHistoryIndex((prev) => Math.min(history.length - 1, prev + 1));
            }}
            zoomLevel={currentEntry?.zoomLevel ?? 'session'}
            activeBot={
              activeBot
                ? {
                    id: activeBot.id,
                    name: activeBot.name,
                    avatar: activeBot.avatar,
                    sessionCount: 10,
                  }
                : null
            }
            activeSession={
              currentEntry
                ? {
                    id: 'sess-home',
                    title: currentEntry.sessionTitle,
                    source: { zh: '飞书', en: 'Feishu' },
                  }
                : null
            }
            onSelectAllBots={() => {
              navigateZoom('all-bots');
            }}
            onSelectBotSessions={() => {
              navigateZoom('bot-sessions');
            }}
            sessionMenuOpen={sessionMenuOpen}
            onOpenSessionMenu={() => {
              setSessionMenuOpen((prev) => !prev);
            }}
            backgroundProcessCount={2}
            onOpenBackgroundProcesses={() => {}}
            onNewSession={() => {
              pushEntry({
                zoomLevel: 'session',
                botId: activeBot?.id ?? 'bot-lead',
                sessionTitle: { zh: '新建会话', en: 'New Session' },
              });
            }}
            isMac
          />
        ) : null}

        <main className="flex min-h-0 flex-1 flex-col gap-4 overflow-auto rounded-paper bg-paper p-5 shadow-paper-lift">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
            <div>
              <h2 className="text-base font-semibold text-foreground">
                {mode === 'settings'
                  ? pick(
                      activeSettingsSection?.label ?? {
                        zh: '设置',
                        en: 'Settings',
                      },
                    )
                  : pick({
                      zh: '桌面主外壳交互演示',
                      en: 'Desktop AppShell Interactive Preview',
                    })}
              </h2>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={onToggleLocale}
                className="ello-press h-[28px] rounded-[var(--radius-sm)] border border-border bg-paper-inset px-2.5 text-xs font-medium text-foreground hover:bg-foreground/[0.06]"
              >
                {storyLocale === 'zh-CN' ? 'Switch to EN' : '切换中文'}
              </button>
              <button
                type="button"
                onClick={() => {
                  setHasMacLights((prev) => !prev);
                }}
                className="ello-press h-[28px] rounded-[var(--radius-sm)] border border-border bg-paper-inset px-2.5 text-xs font-medium text-foreground hover:bg-foreground/[0.06]"
              >
                {hasMacLights
                  ? pick({
                      zh: '模拟全屏 / 非 macOS',
                      en: 'Simulate Fullscreen',
                    })
                  : pick({ zh: '显示 macOS 红绿灯', en: 'Show macOS Lights' })}
              </button>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="rounded-[var(--radius-lg)] border border-border bg-card p-3.5 text-xs">
              <div className="mb-1.5 font-semibold text-foreground">
                {pick({ zh: '当前壳层状态', en: 'Live Chrome State' })}
              </div>
              <dl className="space-y-1 text-muted-foreground">
                <div className="flex justify-between gap-2">
                  <dt>{pick({ zh: '侧栏状态', en: 'Sidebar state' })}</dt>
                  <dd className="font-mono text-foreground">{visualState}</dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt>{pick({ zh: '变焦层级', en: 'Zoom level' })}</dt>
                  <dd className="font-mono text-foreground">
                    {currentEntry?.zoomLevel}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt>{pick({ zh: '当前 Bot', en: 'Active Bot' })}</dt>
                  <dd className="font-medium text-foreground">
                    {activeBot?.name}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt>{pick({ zh: '历史栈深度', en: 'History index' })}</dt>
                  <dd className="font-mono text-foreground tabular-nums">
                    {historyIndex + 1} / {history.length}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt>{pick({ zh: '变焦快捷键', en: 'Zoom shortcuts' })}</dt>
                  <dd className="font-mono text-foreground">
                    ⌘⇧H · ⌘⇧L · ⌘↑/↓
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-[var(--radius-lg)] border border-border bg-card p-3.5 text-xs">
              <div className="mb-1.5 font-semibold text-foreground">
                {pick({
                  zh: '切换 Bot 验证 [data-bot-floor] OKLCH 底板染色',
                  en: 'Switch Bots for [data-bot-floor] OKLCH Tint',
                })}
              </div>
              <div className="flex flex-wrap gap-1.5">
                {allBots.map((bot) => {
                  const isCurrent = activeBot?.id === bot.id;
                  return (
                    <button
                      key={bot.id}
                      type="button"
                      onClick={() => {
                        pushEntry({
                          zoomLevel: 'session',
                          botId: bot.id,
                          sessionTitle: { zh: '主对话', en: 'Home Chat' },
                        });
                      }}
                      className={cn(
                        'ello-press h-[26px] rounded-[var(--radius-sm)] px-2.5 text-xs font-medium transition-colors',
                        isCurrent
                          ? 'bg-foreground text-background'
                          : 'bg-paper-inset text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {bot.name}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </main>
      </div>
    </WindowFrame>
  );
}

function InteractiveChromeShowcase() {
  const [storyLocale, setStoryLocale] = useState<Locale>('zh-CN');
  return (
    <ChromeLocaleContext.Provider value={storyLocale}>
      <InteractiveChromeShowcaseInner
        storyLocale={storyLocale}
        onToggleLocale={() => {
          setStoryLocale((prev) => (prev === 'zh-CN' ? 'en' : 'zh-CN'));
        }}
      />
    </ChromeLocaleContext.Provider>
  );
}

const meta = {
  title: 'Chrome/AppShell',
  component: AppSidebar,
  parameters: {
    layout: 'padded',
  },
} satisfies Meta<typeof AppSidebar>;

export default meta;
type Story = StoryObj<typeof meta>;

export const InteractiveShell: Story = {
  render: () => <InteractiveChromeShowcase />,
};

export const Collapsed72Mac: Story = {
  render: () => (
    <WindowFrame
      botAvatar="preset:lead"
      showTrafficLights
      width={920}
      height={660}
    >
      <AppSidebar
        pinned={false}
        hoverPeek={false}
        needsYouItems={SAMPLE_NEEDS_YOU.slice(0, 4)}
        ungroupedBots={SAMPLE_UNGROUPED_BOTS}
        groups={SAMPLE_GROUPS}
        activeBotId="bot-lead"
        quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
        host={{
          id: 'local',
          label: { zh: '本机', en: 'This Mac' },
          status: 'online',
        }}
        simulateMacTrafficLights
        isMac
      />
      <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
        <TopBar
          sidebarVisualState="collapsed"
          canGoBack
          canGoForward={false}
          zoomLevel="session"
          activeBot={{
            id: 'bot-lead',
            name: '主控',
            avatar: 'preset:lead',
            sessionCount: 10,
          }}
          activeSession={{
            id: 'sess-1',
            title: { zh: '主对话', en: 'Home Chat' },
            source: { zh: '飞书', en: 'Feishu' },
          }}
          backgroundProcessCount={2}
          isMac
        />
        <main className="flex flex-1 flex-col gap-3 rounded-paper bg-paper p-5 shadow-paper-lift">
          <div className="rounded-[var(--radius-lg)] border border-border bg-card p-4 text-xs text-muted-foreground">
            <div className="mb-1.5 font-semibold text-foreground">
              Collapsed 72px · macOS Traffic Lights (12..64px)
            </div>
            <div>
              x = 36px axis · 30px avatars at x: 21..51px · Toggle Sidebar at x:
              76..104px
            </div>
          </div>
        </main>
      </div>
    </WindowFrame>
  ),
};

export const Collapsed72Fullscreen: Story = {
  render: () => (
    <WindowFrame
      botAvatar="preset:frontend"
      showTrafficLights={false}
      width={920}
      height={640}
    >
      <AppSidebar
        pinned={false}
        hoverPeek={false}
        needsYouItems={SAMPLE_NEEDS_YOU.slice(0, 3)}
        ungroupedBots={SAMPLE_UNGROUPED_BOTS}
        groups={SAMPLE_GROUPS}
        activeBotId="bot-frontend"
        quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
        host={{
          id: 'local',
          label: { zh: '本机', en: 'This Mac' },
          status: 'online',
        }}
        simulateMacTrafficLights={false}
        isMac={false}
      />
      <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
        <TopBar
          sidebarVisualState="collapsed"
          canGoBack
          canGoForward
          zoomLevel="bot-sessions"
          activeBot={{
            id: 'bot-frontend',
            name: '前端',
            avatar: 'preset:frontend',
            sessionCount: 6,
          }}
          backgroundProcessCount={1}
          isMac={false}
        />
        <main className="flex flex-1 flex-col rounded-paper bg-paper p-5 text-sm text-muted-foreground shadow-paper-lift">
          Fullscreen / Windows / Linux: Toggle Sidebar placement remains
          identical across platforms.
        </main>
      </div>
    </WindowFrame>
  ),
};

export const HoverPeek272: Story = {
  render: () => (
    <WindowFrame
      botAvatar="preset:designer"
      showTrafficLights
      width={960}
      height={660}
    >
      <AppSidebar
        pinned={false}
        hoverPeek
        needsYouItems={SAMPLE_NEEDS_YOU.slice(0, 3)}
        ungroupedBots={SAMPLE_UNGROUPED_BOTS}
        groups={SAMPLE_GROUPS}
        activeBotId="bot-designer"
        quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
        host={{
          id: 'local',
          label: { zh: '本机', en: 'This Mac' },
          status: 'online',
        }}
        simulateMacTrafficLights
        isMac
      />
      <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
        <TopBar
          sidebarVisualState="hover-peek"
          canGoBack
          canGoForward
          zoomLevel="session"
          activeBot={{
            id: 'bot-designer',
            name: '设计',
            avatar: 'preset:designer',
            sessionCount: 8,
          }}
          activeSession={{
            id: 'sess-design',
            title: { zh: '桌面壳层规范评审', en: 'Desktop Chrome Spec Review' },
          }}
          isMac
        />
        <main className="flex flex-1 flex-col rounded-paper bg-paper p-5 text-sm text-muted-foreground shadow-paper-lift">
          Hover-peek 272px: hollow PanelLeft icon at sidebar top-right (right:
          10px), hairline right border, zero duplicate button in TopBar.
        </main>
      </div>
    </WindowFrame>
  ),
};

export const PinnedExpanded272: Story = {
  render: () => {
    // 折叠态「质量与运维」排在「产品研发」上方，确保 740px 画布首屏直接呈现折叠分组头像栈与待处理数。
    const pinnedGroups: readonly BotGroup[] = [
      ...SAMPLE_GROUPS.filter((group) => group.id === 'grp-ops'),
      ...SAMPLE_GROUPS.filter((group) => group.id !== 'grp-ops').map((group) =>
        group.id === 'grp-product'
          ? { ...group, bots: group.bots.slice(0, 2) }
          : group,
      ),
    ];
    return (
      <WindowFrame
        botAvatar="preset:lead"
        showTrafficLights
        width={1040}
        height={740}
      >
        <AppSidebar
          pinned
          activeNavId={null}
          needsYouItems={SAMPLE_NEEDS_YOU}
          ungroupedBots={SAMPLE_UNGROUPED_BOTS}
          groups={pinnedGroups}
          activeBotId="bot-lead"
          quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
          host={{
            id: 'local',
            label: { zh: '本机', en: 'This Mac' },
            status: 'online',
          }}
          simulateMacTrafficLights
          isMac
        />
        <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
          <TopBar
            sidebarVisualState="pinned"
            canGoBack
            canGoForward
            zoomLevel="session"
            activeBot={{
              id: 'bot-lead',
              name: '主控',
              avatar: 'preset:lead',
              sessionCount: 10,
            }}
            activeSession={{
              id: 'sess-main',
              title: { zh: '主对话', en: 'Home Chat' },
              source: { zh: '定时任务', en: 'Schedule' },
            }}
            backgroundProcessCount={2}
            isMac
          />
          <main className="flex flex-1 flex-col rounded-paper bg-paper p-5 text-sm text-muted-foreground shadow-paper-lift">
            Pinned 272px: filled left-pane icon at sidebar top-right, max 4
            Needs You rows + overflow trigger, collapsed QA group preserves
            avatar stack &amp; pending count.
          </main>
        </div>
      </WindowFrame>
    );
  },
};

export const SettingsDirectory: Story = {
  render: () => {
    function SettingsDemo() {
      const { pick } = useChromeI18n();
      const [tab, setTab] = useState<SettingsTabId>('usage');
      return (
        <WindowFrame showTrafficLights width={920} height={680}>
          <SettingsNav
            activeTab={tab}
            onSelectTab={setTab}
            onBack={() => {}}
            simulateMacTrafficLights
          />
          <div className="flex min-w-0 flex-1 flex-col py-[10px] pr-[10px]">
            <main className="flex flex-1 flex-col gap-3 rounded-paper bg-paper p-6 shadow-paper-lift">
              <h2 className="text-lg font-semibold text-foreground">
                {pick(
                  SETTINGS_NAV_GROUPS.flatMap((g) => g.items).find(
                    (i) => i.id === tab,
                  )?.label ?? { zh: '设置', en: 'Settings' },
                )}
              </h2>
              <p className="text-sm text-muted-foreground">
                {pick({
                  zh: '单条 272px 侧栏 · 顶部保留 44px 红绿灯安全带 · 13 项分组设置目录。',
                  en: 'Single 272px lane · 44px macOS safe band · 13 grouped sections.',
                })}
              </p>
            </main>
          </div>
        </WindowFrame>
      );
    }
    return <SettingsDemo />;
  },
};

export const SettingsDirectorySearchFiltered: Story = {
  render: () => (
    <WindowFrame showTrafficLights={false} width={880} height={600}>
      <SettingsNav
        activeTab="usage"
        defaultSearchQuery="usage"
        onSelectTab={() => {}}
        onBack={() => {}}
        simulateMacTrafficLights={false}
      />
      <div className="flex min-w-0 flex-1 flex-col py-[10px] pr-[10px]">
        <main className="flex flex-1 flex-col gap-2 rounded-paper bg-paper p-6 text-sm text-muted-foreground shadow-paper-lift">
          Cross-tab search hides empty groups; non-macOS/fullscreen mode
          compacts top safe band to 12px.
        </main>
      </div>
    </WindowFrame>
  ),
};

export const EmptyWorkspace: Story = {
  render: () => (
    <WindowFrame showTrafficLights width={920} height={620}>
      <AppSidebar
        pinned
        needsYouItems={[]}
        ungroupedBots={[]}
        groups={[]}
        host={{
          id: 'local',
          label: { zh: '本机', en: 'This Mac' },
          status: 'online',
        }}
        onCreateBot={() => {}}
        onCreateGroup={() => {}}
        simulateMacTrafficLights
        isMac
      />
      <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="all-bots"
          backgroundProcessCount={0}
          isMac
        />
        <main className="flex flex-1 items-center justify-center rounded-paper bg-paper p-6 text-sm text-muted-foreground shadow-paper-lift">
          0 Needs You (section completely omitted) · 0 Bot groups · disabled
          back/forward navigation
        </main>
      </div>
    </WindowFrame>
  ),
};

export const LongEnglishOverflow: Story = {
  render: () => (
    <LocaleSeed locale="en">
      <WindowFrame
        botAvatar="preset:backend"
        showTrafficLights
        width={720}
        height={660}
      >
        <AppSidebar
          pinned
          needsYouItems={LONG_EN_NEEDS_YOU}
          ungroupedBots={LONG_EN_BOTS}
          groups={LONG_EN_GROUPS}
          activeBotId="en-lead"
          quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
          host={{
            id: 'remote-prod',
            label: 'Production Mac Studio Cluster (us-west-2)',
            status: 'reconnecting',
          }}
          dndEnabled
          simulateMacTrafficLights
          isMac
        />
        <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
          <TopBar
            sidebarVisualState="pinned"
            canGoBack
            canGoForward={false}
            zoomLevel="session"
            activeBot={{
              id: 'en-lead',
              name: 'Principal Architecture Coordinator',
              avatar: 'preset:lead',
              sessionCount: 42,
            }}
            activeSession={{
              id: 'en-sess',
              title:
                'Cross-Region Database Failover Verification & Rollback Checklist',
              source: 'GitHub Actions Workflow',
            }}
            backgroundProcessCount={3}
            isMac
          />
          <main className="flex flex-1 flex-col rounded-paper bg-paper p-5 text-sm text-muted-foreground shadow-paper-lift">
            720px minimum window width with long English strings: clean ellipsis
            truncation, zero overlap, zero horizontal overflow.
          </main>
        </div>
      </WindowFrame>
    </LocaleSeed>
  ),
};

export const ActiveSummaryAndCollapsedBots: Story = {
  render: () => {
    const collapsedDemoBots: readonly SidebarBot[] = [
      ...SAMPLE_UNGROUPED_BOTS,
      {
        id: 'bot-collapsed-alert',
        name: '后端',
        avatar: 'preset:backend',
        status: 'needs_you',
        pendingCount: 1,
        unreadCount: 3,
        collapsed: true,
        activeSessions: [
          {
            id: 'sess-be-1',
            title: { zh: 'OneBot 连接器拆分', en: 'OneBot connector split' },
            status: 'needs_you',
          },
          {
            id: 'sess-be-2',
            title: { zh: 'SQLite WAL 压测', en: 'SQLite WAL benchmark' },
            status: 'running',
          },
        ],
        overflowCount: 1,
        totalLiveSessionCount: 3,
        runningSessionCount: 2,
        totalSessionCount: 11,
      },
      {
        id: 'bot-collapsed-running',
        name: '前端',
        avatar: 'preset:frontend',
        status: 'running',
        unreadCount: 2,
        collapsed: true,
        activeSessions: [
          {
            id: 'sess-fe-c1',
            title: { zh: 'Storybook 无障碍巡检', en: 'Storybook a11y sweep' },
            status: 'running',
          },
          {
            id: 'sess-fe-c2',
            title: { zh: '顶栏收口联调', en: 'Top bar launcher wiring' },
            status: 'running',
          },
        ],
        overflowCount: 0,
        totalLiveSessionCount: 2,
        runningSessionCount: 2,
        totalSessionCount: 7,
      },
    ];

    return (
      <WindowFrame
        botAvatar="preset:lead"
        showTrafficLights
        width={1020}
        height={680}
      >
        <AppSidebar
          pinned
          needsYouItems={SAMPLE_NEEDS_YOU.slice(0, 2)}
          ungroupedBots={collapsedDemoBots}
          groups={[]}
          activeBotId="bot-lead"
          quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
          host={{
            id: 'local',
            label: { zh: '本机', en: 'This Mac' },
            status: 'reconnecting',
          }}
          simulateMacTrafficLights
          isMac
        />
        <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
          <TopBar
            sidebarVisualState="pinned"
            canGoBack
            canGoForward={false}
            zoomLevel="session"
            activeBot={{
              id: 'bot-lead',
              name: '主控',
              avatar: 'preset:lead',
              sessionCount: 14,
            }}
            activeSession={{
              id: 'sess-lead-1',
              title: { zh: '连接器拆分评审', en: 'Connector split review' },
              source: { zh: '飞书', en: 'Feishu' },
            }}
            backgroundProcessCount={1}
            connectionStatus="reconnecting"
            isMac
          />
          <main className="flex flex-1 flex-col gap-3 rounded-paper bg-paper p-5 text-sm text-muted-foreground shadow-paper-lift">
            Expanded live tree with single-line pending launcher, denoised 6px
            semantic dots, bot accent rail, and footer theme switch.
          </main>
        </div>
      </WindowFrame>
    );
  },
};

export const DetachedFloatingRail: Story = {
  render: () => (
    <WindowFrame
      botAvatar="preset:lead"
      showTrafficLights
      width={1180}
      height={680}
    >
      <AppSidebar
        pinned={false}
        hoverPeek
        needsYouItems={SAMPLE_NEEDS_YOU}
        ungroupedBots={SAMPLE_UNGROUPED_BOTS}
        groups={SAMPLE_GROUPS}
        activeBotId="bot-lead"
        themeMode="dark"
        quotaSlot={(ctx) => <QuotaSlotStub {...ctx} />}
        host={{
          id: 'local',
          label: { zh: '本机服务', en: 'Local service' },
          status: 'online',
        }}
        simulateMacTrafficLights
        isMac
      />
      <div className="flex min-w-0 flex-1 flex-col pr-[10px] pb-[10px]">
        <TopBar
          sidebarVisualState="hover-peek"
          canGoBack
          canGoForward={false}
          zoomLevel="all-bots"
          backgroundProcessCount={2}
          isMac
        />
        <main className="flex flex-1 flex-col gap-3 rounded-paper bg-paper p-6 text-sm text-muted-foreground shadow-paper-lift">
          56px compact rail with 8px breathing gap and detached 260px solid
          floating card at left: 64px (0px horizontal shift on main stage).
        </main>
      </div>
    </WindowFrame>
  ),
};
