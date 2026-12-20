import { act, fireEvent, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation, useNavigate } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AppRail } from './AppRail';
import { AppShell } from './AppShell';
import { computeShellLayout } from './layout-math';
import { PageHeader } from './PageHeader';
import { TabBar } from './TabBar';

import { isMac } from '@/lib/platform';
import {
  getNavHistoryActions,
  resetNavHistoryState,
} from '@/store/nav-history';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchActions, type MainTab } from '@/store/workbench';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('layout-math (4-tier responsive breakpoints & lossless clamping)', () => {
  it('enforces <768px narrow tier with sheets', () => {
    const res = computeShellLayout({
      viewportWidth: 720,
      prefSidebarWidth: 252,
      prefSidebarCollapsed: false,
      prefRightPanelWidth: 440,
      prefRightPanelOpen: true,
      hasRightPanel: true,
      rpMax: false,
      lastActiveSide: 'left',
    });
    expect(res.tier).toBe('narrow');
    expect(res.narrow).toBe(true);
    expect(res.effectiveSidebarCollapsed).toBe(true);
    expect(res.effectiveRightPanelOpen).toBe(false);
  });

  it('enforces strict left/right mutual exclusion in 768-1023px', () => {
    const leftWins = computeShellLayout({
      viewportWidth: 900,
      prefSidebarWidth: 252,
      prefSidebarCollapsed: false,
      prefRightPanelWidth: 440,
      prefRightPanelOpen: true,
      hasRightPanel: true,
      rpMax: false,
      lastActiveSide: 'left',
    });
    expect(leftWins.tier).toBe('compact');
    expect(leftWins.effectiveSidebarCollapsed).toBe(false);
    expect(leftWins.effectiveSidebarWidth).toBe(240);
    expect(leftWins.effectiveRightPanelOpen).toBe(false);

    const rightWins = computeShellLayout({
      viewportWidth: 900,
      prefSidebarWidth: 252,
      prefSidebarCollapsed: false,
      prefRightPanelWidth: 440,
      prefRightPanelOpen: true,
      hasRightPanel: true,
      rpMax: false,
      lastActiveSide: 'right',
    });
    expect(rightWins.effectiveSidebarCollapsed).toBe(true);
    expect(rightWins.effectiveRightPanelOpen).toBe(true);
    expect(rightWins.effectiveRightPanelWidth).toBe(380);
  });

  it('allows 4 columns in 1024-1279px and >=1280px while protecting Composer >= 360/380px', () => {
    const medium = computeShellLayout({
      viewportWidth: 1024,
      prefSidebarWidth: 260,
      prefSidebarCollapsed: false,
      prefRightPanelWidth: 440,
      prefRightPanelOpen: true,
      hasRightPanel: true,
      rpMax: false,
      lastActiveSide: 'left',
    });
    expect(medium.tier).toBe('medium');
    expect(medium.effectiveSidebarCollapsed).toBe(false);
    expect(medium.effectiveRightPanelOpen).toBe(true);
    const remainingMain =
      1024 -
      40 -
      2 -
      medium.effectiveSidebarWidth -
      medium.effectiveRightPanelWidth;
    expect(remainingMain).toBeGreaterThanOrEqual(360);

    const wide = computeShellLayout({
      viewportWidth: 1440,
      prefSidebarWidth: 252,
      prefSidebarCollapsed: false,
      prefRightPanelWidth: 440,
      prefRightPanelOpen: true,
      hasRightPanel: true,
      rpMax: false,
      lastActiveSide: 'left',
    });
    expect(wide.tier).toBe('wide');
    expect(wide.effectiveSidebarWidth).toBe(252);
    expect(wide.effectiveRightPanelWidth).toBe(440);
    expect(wide.halfSplitRightWidth).toBe(573);
  });
});

describe('AppRail (C05)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getPrefsActions().setDnd({
      enabled: false,
      untilIso: null,
      allowP0Bypass: true,
    });
    getOverlaysActions().openDialog(null);
  });

  it('derives active highlight from route, respects DND P0 bypass, caps at 99+, and supports roving tabIndex', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <AppRail
        route={{ kind: 'mission-control', sessionId: null, botId: null }}
        pendingNeedsYouCount={128}
      />,
    );

    const tasksBtn = screen.getByTestId('rail-tasks');
    expect(tasksBtn).toHaveAttribute('aria-current', 'page');
    expect(tasksBtn).toHaveAttribute('aria-label', '任务 · 99+ 项待处理');
    expect(screen.getByTestId('rail-tasks-dot')).toBeInTheDocument();

    // Roving tabIndex via ArrowDown
    tasksBtn.focus();
    await user.keyboard('{ArrowDown}');
    expect(document.activeElement).toBe(screen.getByTestId('rail-automations'));

    // More -> Skills navigates to full-page /settings/agents?view=skills
    await user.click(screen.getByTestId('rail-more'));
    await user.click(await screen.findByRole('button', { name: /Skills/ }));
    expect(getOverlaysState().dialog).toBeNull();
    expect(getOverlaysState().settingsTab).toBe('agents');
    expect(window.location.hash).toBe('#/settings/agents?view=skills');
  });

  it('routes rail-bots directly to recent bot/session or /new without bouncing to non-bot routes', async () => {
    const user = userEvent.setup();
    const navigated: string[] = [];
    getPrefsActions().setLastActiveRoute('/connectors');

    const { rerender } = renderWithProviders(
      <AppRail
        route={{ kind: 'connectors', sessionId: null, botId: null }}
        onNavigate={(href) => {
          navigated.push(href);
        }}
      />,
    );

    await user.click(screen.getByTestId('rail-bots'));
    expect(navigated.at(-1)).toBe('/new');

    getPrefsActions().setLastActiveRoute('/b/dev-lead');
    rerender(
      <AppRail
        route={{ kind: 'connectors', sessionId: null, botId: null }}
        onNavigate={(href) => {
          navigated.push(href);
        }}
      />,
    );
    await user.click(screen.getByTestId('rail-bots'));
    expect(navigated.at(-1)).toBe('/b/dev-lead');
  });

  it('hides warm amber dot when DND is enabled and allowP0Bypass is false', () => {
    getPrefsActions().setDnd({ enabled: true, allowP0Bypass: false });
    renderWithProviders(
      <AppRail
        route={{ kind: 'home', sessionId: null, botId: null }}
        pendingNeedsYouCount={5}
      />,
    );
    expect(screen.queryByTestId('rail-tasks-dot')).toBeNull();
  });

  it('switches language and theme from bottom account popover', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <AppRail route={{ kind: 'home', sessionId: null, botId: null }} />,
    );
    await user.click(screen.getByTestId('rail-account'));
    await user.click(await screen.findByRole('radio', { name: '深色' }));
    expect(getPrefsState().theme).toBe('dark');
    await user.click(screen.getByRole('radio', { name: 'EN' }));
    expect(getPrefsState().locale).toBe('en');
  });
});

describe('TabBar (C06)', () => {
  it('selects tabs, closes via button or middle-click, and triggers + new tab', async () => {
    const user = userEvent.setup();
    const tabs: MainTab[] = [
      { id: 'bot:1', kind: 'bot', botId: '1', title: '@dev-lead' },
      { id: 'session:2', kind: 'session', sessionId: '2', title: 'PR Review' },
    ];
    const onSelect = vi.fn();
    const onClose = vi.fn();
    const onNew = vi.fn();

    renderWithProviders(
      <TabBar
        tabs={tabs}
        activeTabId="bot:1"
        onSelectTab={onSelect}
        onCloseTab={onClose}
        onNewTab={onNew}
      />,
    );

    const secondTab = screen.getByRole('button', { name: 'PR Review' });
    await user.click(secondTab);
    expect(onSelect).toHaveBeenCalledWith(tabs[1]);

    // Middle click closes tab
    fireEvent(
      secondTab,
      new MouseEvent('auxclick', { bubbles: true, button: 1 }),
    );
    expect(onClose).toHaveBeenCalledWith('session:2');

    await user.click(screen.getByTestId('main-tab-new'));
    expect(onNew).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('main-tab-drag-spacer')).toBeInTheDocument();
  });
});

describe('AppShell (C05–C06 geometry invariants)', () => {
  beforeEach(() => {
    resetNavHistoryState();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setSidebarCollapsed(false);
    getPrefsActions().setSidebarWidth(252);
    getPrefsActions().setRightPanelOpen(false);
    getWorkbenchActions().setRpMax(false);
  });

  it('gates macOS traffic light pl-[76px] strictly and switches collapsed left zone to bg-background without border-r', () => {
    const first = renderWithProviders(
      <AppShell
        simulateMacTrafficLights
        viewportWidthOverride={1280}
        sidebar={() => <div>sidebar</div>}
      >
        <div>main</div>
      </AppShell>,
    );

    const leftZone = screen.getByTestId('top-chrome-left');
    expect(leftZone.className).toContain('pl-[76px]');
    expect(leftZone.className).toContain('bg-sidebar');
    expect(leftZone.className).toContain('border-r');
    expect(leftZone.style.width).toBe('calc(293px)');
    first.unmount();

    getPrefsActions().setSidebarCollapsed(true);
    renderWithProviders(
      <AppShell
        simulateMacTrafficLights={false}
        viewportWidthOverride={1280}
        sidebar={() => <div>sidebar</div>}
      >
        <div>main</div>
      </AppShell>,
    );

    const collapsedLeft = screen.getByTestId('top-chrome-left');
    expect(collapsedLeft.className).toContain('pl-2.5');
    expect(collapsedLeft.className).toContain('bg-background');
    expect(collapsedLeft.className).not.toContain('border-r');
  });

  it('keeps Bots pane w-0 inert on non-Bots route and portals PageHeader into single 36px Top Chrome', () => {
    renderWithProviders(
      <AppShell
        isBotsRoute={false}
        viewportWidthOverride={1280}
        sidebar={() => <div>sidebar</div>}
        nonBotsContent={
          <div>
            <PageHeader>
              <h1>Tasks</h1>
            </PageHeader>
            <div>tasks body</div>
          </div>
        }
      >
        <div>bots body</div>
      </AppShell>,
    );

    const botsPane = screen.getByTestId('bots-workspace-pane');
    expect(botsPane).toHaveAttribute('data-pane-active', 'false');
    expect(botsPane.className).toContain('w-0');
    expect(botsPane.inert).toBe(true);

    const headerSlot = screen.getByTestId('top-chrome-page-header-slot');
    expect(headerSlot).toHaveTextContent('Tasks');
    // Strictly one <main> landmark in DOM even when Bots pane is kept alive
    expect(document.querySelectorAll('main')).toHaveLength(1);
  });

  it('localizes skip link and sidebar controls in EN locale', () => {
    getPrefsActions().setLocale('en');
    renderWithProviders(
      <AppShell viewportWidthOverride={1280} sidebar={() => <div>sidebar</div>}>
        <div>main</div>
      </AppShell>,
    );
    expect(screen.getByText('Skip to composer')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Collapse sidebar' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Previous view' }),
    ).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Next view' })).toBeDisabled();
    expect(document.querySelectorAll('main')).toHaveLength(1);
  });

  it('renders top-left Orca-style back/forward buttons beside sidebar toggle, navigates route history without duplicating entries, and respects input guards', async () => {
    const user = userEvent.setup();

    function RoutedShellHarness() {
      const location = useLocation();
      const navigate = useNavigate();
      const isBots =
        location.pathname === '/' ||
        location.pathname.startsWith('/b/') ||
        location.pathname.startsWith('/s/');

      return (
        <AppShell
          isBotsRoute={isBots}
          simulateMacTrafficLights
          viewportWidthOverride={1280}
          sidebar={() => (
            <div>
              <button
                type="button"
                onClick={() => {
                  void navigate('/b/dev-lead');
                }}
              >
                go-bot
              </button>
              <button
                type="button"
                onClick={() => {
                  void navigate('/mission-control');
                }}
              >
                go-tasks
              </button>
              <button
                type="button"
                onClick={() => {
                  void navigate('/settings/agents?view=skills');
                }}
              >
                go-settings
              </button>
            </div>
          )}
          nonBotsContent={
            <div data-testid="non-bots-path">
              {location.pathname}
              {location.search}
            </div>
          }
        >
          <div>
            <div data-testid="current-path">
              {location.pathname}
              {location.search}
            </div>
            <input aria-label="draft-input" />
          </div>
        </AppShell>
      );
    }

    renderWithProviders(<RoutedShellHarness />, { route: '/b/home' });

    const backBtn = screen.getByTestId('top-chrome-nav-back');
    const forwardBtn = screen.getByTestId('top-chrome-nav-forward');
    expect(backBtn).toHaveAccessibleName('上一页');
    expect(forwardBtn).toHaveAccessibleName('下一页');
    expect(backBtn).toBeDisabled();
    expect(forwardBtn).toBeDisabled();
    expect(backBtn.className).toContain('app-no-drag');
    expect(forwardBtn.className).toContain('app-no-drag');
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/home');

    // 正常导航入栈：/b/home -> /b/dev-lead -> /mission-control
    await user.click(screen.getByRole('button', { name: 'go-bot' }));
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/dev-lead');
    expect(backBtn).toBeEnabled();
    expect(forwardBtn).toBeDisabled();

    await user.click(screen.getByRole('button', { name: 'go-tasks' }));
    expect(screen.getByTestId('non-bots-path')).toHaveTextContent(
      '/mission-control',
    );

    // 非 Bots 路由顶栏依然保留后退/前进按钮，点击后退返回 /b/dev-lead
    const nonBotsBackBtn = screen.getByTestId('top-chrome-nav-back');
    const nonBotsForwardBtn = screen.getByTestId('top-chrome-nav-forward');
    expect(nonBotsBackBtn).toBeEnabled();
    expect(nonBotsForwardBtn).toBeDisabled();
    await user.click(nonBotsBackBtn);
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/dev-lead');
    expect(screen.getByTestId('top-chrome-nav-back')).toBeEnabled();
    expect(screen.getByTestId('top-chrome-nav-forward')).toBeEnabled();

    // 在输入框内触发导航快捷键不得误抢路由
    const input = screen.getByLabelText('draft-input');
    input.focus();
    fireEvent.keyDown(input, {
      key: '[',
      code: 'BracketLeft',
      metaKey: true,
    });
    fireEvent.keyDown(input, {
      key: 'ArrowLeft',
      code: 'ArrowLeft',
      altKey: true,
    });
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/dev-lead');

    // 在输入框外按历史导航快捷键（macOS ⌘[ / ⌘]，非 macOS Alt+Left / Alt+Right）可精准后退与前进
    const isMacEnv = isMac();
    fireEvent.keyDown(window, {
      key: isMacEnv ? '[' : 'ArrowLeft',
      code: isMacEnv ? 'BracketLeft' : 'ArrowLeft',
      metaKey: isMacEnv,
      altKey: !isMacEnv,
    });
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/home');
    expect(screen.getByTestId('top-chrome-nav-back')).toBeDisabled();
    expect(screen.getByTestId('top-chrome-nav-forward')).toBeEnabled();

    fireEvent.keyDown(window, {
      key: isMacEnv ? ']' : 'ArrowRight',
      code: isMacEnv ? 'BracketRight' : 'ArrowRight',
      metaKey: isMacEnv,
      altKey: !isMacEnv,
    });
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/dev-lead');

    // 点击前进返回 /mission-control，且前进后仍不产生重复条目
    await user.click(screen.getByTestId('top-chrome-nav-forward'));
    expect(screen.getByTestId('non-bots-path')).toHaveTextContent(
      '/mission-control',
    );
    expect(screen.getByTestId('top-chrome-nav-forward')).toBeDisabled();

    // 连退两次精确回到初始 /b/home 并禁用后退按钮
    await user.click(screen.getByTestId('top-chrome-nav-back'));
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/dev-lead');
    await user.click(screen.getByTestId('top-chrome-nav-back'));
    expect(screen.getByTestId('current-path')).toHaveTextContent('/b/home');
    expect(screen.getByTestId('top-chrome-nav-back')).toBeDisabled();
    expect(screen.getByTestId('top-chrome-nav-forward')).toBeEnabled();

    // 从历史中间节点跳往新路径时截断前方栈
    await user.click(screen.getByRole('button', { name: 'go-settings' }));
    expect(screen.getByTestId('non-bots-path')).toHaveTextContent(
      '/settings/agents?view=skills',
    );
    expect(screen.getByTestId('top-chrome-nav-back')).toBeEnabled();
    expect(screen.getByTestId('top-chrome-nav-forward')).toBeDisabled();
  });

  it('skips deleted Bots/Sessions on back/forward, handles mouse side buttons, and maximizes on collapsed top-left double-click', async () => {
    const user = userEvent.setup();
    const windowTitlebarDoubleClick = vi
      .fn()
      .mockResolvedValue({ action: 'zoom' });
    const prevDesktop = (window as { elloDesktop?: unknown }).elloDesktop;
    (window as { elloDesktop?: unknown }).elloDesktop = {
      isElectron: true,
      windowTitlebarDoubleClick,
    };

    try {
      function LiveCatalogHarness() {
        const location = useLocation();
        const navigate = useNavigate();
        const isBots =
          location.pathname.startsWith('/b/') ||
          location.pathname.startsWith('/s/');
        return (
          <AppShell
            isBotsRoute={isBots}
            viewportWidthOverride={1280}
            sidebar={() => (
              <div>
                <button
                  type="button"
                  onClick={() => {
                    void navigate('/s/dead-sess');
                  }}
                >
                  go-dead-sess
                </button>
                <button
                  type="button"
                  onClick={() => {
                    void navigate('/mission-control');
                  }}
                >
                  go-mc
                </button>
              </div>
            )}
            nonBotsContent={
              <div data-testid="non-bots-loc">{location.pathname}</div>
            }
          >
            <div data-testid="bots-loc">{location.pathname}</div>
          </AppShell>
        );
      }

      renderWithProviders(<LiveCatalogHarness />, { route: '/b/live-bot' });
      await user.click(screen.getByRole('button', { name: 'go-dead-sess' }));
      await user.click(screen.getByRole('button', { name: 'go-mc' }));
      expect(screen.getByTestId('non-bots-loc')).toHaveTextContent(
        '/mission-control',
      );

      // Mark /s/dead-sess as deleted; mouse button 3 (Back) jumps straight to /b/live-bot
      getNavHistoryActions().setLiveCatalog({
        validBotIds: new Set(['live-bot']),
        validSessionIds: new Set(),
      });
      fireEvent(
        window,
        new MouseEvent('mouseup', { bubbles: true, button: 3 }),
      );
      expect(screen.getByTestId('bots-loc')).toHaveTextContent('/b/live-bot');

      // Mouse button 4 (Forward) skips /s/dead-sess and lands on /mission-control
      fireEvent(
        window,
        new MouseEvent('mouseup', { bubbles: true, button: 4 }),
      );
      expect(screen.getByTestId('non-bots-loc')).toHaveTextContent(
        '/mission-control',
      );

      // Collapsed Bots top-left zone double-click invokes desktop windowTitlebarDoubleClick
      fireEvent(
        window,
        new MouseEvent('mouseup', { bubbles: true, button: 3 }),
      );
      act(() => {
        getPrefsActions().setSidebarCollapsed(true);
      });
      fireEvent.doubleClick(screen.getByTestId('top-chrome-left'));
      expect(windowTitlebarDoubleClick).toHaveBeenCalledTimes(1);
    } finally {
      (window as { elloDesktop?: unknown }).elloDesktop = prevDesktop;
    }
  });
});
