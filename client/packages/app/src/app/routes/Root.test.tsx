import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { createMemoryRouter, RouterProvider } from 'react-router';
import { toast } from 'sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import BotRoute from './Bot';
import IndexRoute from './Index';
import MissionControlRoute from './MissionControl';
import RootRoute from './Root';
import SessionRoute from './Session';
import {
  SessionActionDialogs,
  SessionTopBarMenuItems,
} from './SessionTopBarActions';
import { SessionWorkbench } from './SessionWorkbench';
import SettingsRoute from './Settings';

import { TooltipProvider } from '@/components/ui/tooltip';
import { paths } from '@/config/paths';
import { ConnectionProvider } from '@/features/connection';
import {
  acquirePtyEntry,
  destroyAllPtyEntries,
  getBrowserSessionSnapshot,
  hasPtyPoolEntry,
  resetBrowserSessionSnapshots,
  setBrowserSessionSnapshot,
  usePtyStore,
} from '@/features/workspace-panel';
import type {
  DesktopQuitHoldPromptEvent,
  ElloDesktopBridge,
} from '@/lib/desktop';
import { registerNavigator } from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import { getComposerDraftsActions } from '@/store/composer-drafts';
import { resetNavHistoryState } from '@/store/nav-history';
import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
} from '@/testing/RenderWithProviders';

describe('RootRoute outer tab close semantics for attached Agent PTY', () => {
  beforeEach(() => {
    destroyAllPtyEntries();
    resetBrowserSessionSnapshots();
    localStorage.clear();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setDnd({
      enabled: false,
      untilIso: null,
      allowP0Bypass: true,
    });
    resetOverlaysState();
    resetWorkbenchState();
    resetNavHistoryState();
  });

  afterEach(() => {
    delete window.elloDesktop;
    vi.restoreAllMocks();
  });

  it('preserves backend Agent PTY (never calls DELETE /v1/terminals/:id) when closing attached terminal tab via split pane ×', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const homeSessionId = backend.bots.find(
      (b) => b.id === botId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected devLead home_session_id');
    const attachedTermId = 'term_agent_live_343';

    const wb = getWorkbenchActions();
    wb.bindBotHomeSession(botId, homeSessionId);
    wb.openHomeTab(botId);
    const opened = wb.openToolTab(
      botId,
      {
        kind: 'terminal',
        title: 'Agent PTY',
        terminalId: attachedTermId,
      },
      'secondary',
    );
    wb.updateSpaceTab(botSpaceKey(botId), opened.id, {
      hasActiveProcess: true,
    });

    // Seed an active PTY pool entry bound to the attached backend terminal
    const poolKey = `${attachedTermId}:pane-1`;
    usePtyStore.getState().ensureSession(attachedTermId);
    acquirePtyEntry(poolKey, {
      cwd: '/workspace',
      branch: 'dev',
      wsUrl: null,
      connectPty: () =>
        Promise.resolve({
          wsUrl: 'ws://127.0.0.1:18421/ws/term',
          terminalId: attachedTermId,
        }),
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    await waitFor(() => {
      expect(hasPtyPoolEntry(poolKey)).toBe(true);
    });

    renderWithProviders(<RootRoute />, {
      route: `/s/${homeSessionId}`,
      shell: createTestShell(backend),
    });

    const closeBtn = await screen.findByTestId(`pane-tab-close-${opened.id}`);
    await user.click(closeBtn);

    await waitFor(() => {
      const allTabs = selectSpaceAllTabs(
        getWorkbenchState().spacesByKey[botSpaceKey(botId)],
      );
      expect(allTabs.some((t) => t.id === opened.id)).toBe(false);
    });

    // Must preserve backend Agent PTY without sending DELETE /v1/terminals/:id
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'DELETE' && r.path === `/v1/terminals/${attachedTermId}`,
      ),
    ).toBe(false);
  });

  it('stages split CodeBrowserPanel comments onto a draft sub-session instead of Home and persists them onto the new sub-session on first message submit', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const devLead = backend.bots.find((b) => b.id === botId);
    if (!devLead?.home_session_id) {
      throw new Error(
        'expected seeded devLead bot with existing home_session_id',
      );
    }
    const homeSessionId = devLead.home_session_id;
    const sampleFile = 'python/ello/agents/__init__.py';

    const wb = getWorkbenchActions();
    wb.openHomeTab(botId);
    const draftTab = wb.openDraftTab(botId, '新子会话', 'primary');
    getComposerDraftsActions().clearDraft(`draft:${draftTab.id}`);
    const openedFile = wb.openToolTab(
      botId,
      {
        kind: 'file',
        title: '__init__.py',
        filePath: sampleFile,
        worktreeId: SEED_WORKTREE_IDS.elloMain,
      },
      'secondary',
    );
    const spaceKey = botSpaceKey(botId);
    // 模拟极端情况：即使代码标签此前残留了 Home 的 sessionId，与草稿子会话配对时也绝不能错绑进 Home
    wb.updateSpaceTab(spaceKey, openedFile.id, {
      sessionId: homeSessionId,
    });

    renderWithProviders(
      <SessionWorkbench
        spaceKey={spaceKey}
        botId={botId}
        onCreateTab={() => {}}
      />,
      {
        route: `/s/${homeSessionId}`,
        shell: createTestShell(backend),
      },
    );

    const secondaryPane = screen.getByTestId('split-pane-g-2');
    const line14 = await waitFor(() => {
      const el = secondaryPane.querySelector<HTMLElement>(
        '.code-line[data-line="14"]',
      );
      if (!el) throw new Error('line 14 not mounted');
      return el;
    });

    // 1. 在右分屏添加代码批注：必须进入草稿暂存区，绝不向 Home 会话 POST /v1/code-comments
    fireEvent.pointerDown(line14, { button: 0 });
    fireEvent.pointerUp(window);
    await user.click(
      within(secondaryPane).getByRole('button', { name: '批注' }),
    );
    const commentEditor =
      within(secondaryPane).getByPlaceholderText('写下批注…');
    await user.type(commentEditor, '新子会话专属代码批注');
    await user.click(
      within(secondaryPane).getByRole('button', { name: '保存' }),
    );

    expect(
      await within(secondaryPane).findByText('新子会话专属代码批注'),
    ).toBeInTheDocument();
    expect(
      backend.requests.filter(
        (r) => r.method === 'POST' && r.path === '/v1/code-comments',
      ),
    ).toHaveLength(0);
    expect(
      backend.codeComments.some(
        (c) =>
          c.session_id === homeSessionId && c.body === '新子会话专属代码批注',
      ),
    ).toBe(false);

    // 2. 在左分屏新建子会话草稿发送首条消息：必须建新 project 会话并把批注落盘关联到新子会话
    const primaryPane = screen.getByTestId('split-pane-g-1');
    const sendBtn = await waitFor(() => {
      const btn = within(primaryPane).getByRole('button', { name: '发送' });
      expect(btn).toBeEnabled();
      return btn;
    });
    await user.click(sendBtn);

    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) => r.method === 'POST' && r.path === '/v1/code-comments',
        ),
      ).toBe(true);
    });

    const createSessionReq = backend.requests.find(
      (r) => r.method === 'POST' && r.path === '/v1/sessions',
    );
    expect(createSessionReq?.body).toMatchObject({
      bot_id: botId,
      session_kind: 'project',
    });

    const createdComment = backend.codeComments.find(
      (c) => c.body === '新子会话专属代码批注',
    );
    expect(createdComment).toBeDefined();
    expect(createdComment?.session_id).not.toBe(homeSessionId);

    const sendMsgReq = backend.requests.find(
      (r) =>
        r.method === 'POST' &&
        r.path === `/v1/sessions/${createdComment?.session_id}/messages`,
    );
    const sendMsgBody = sendMsgReq?.body as
      { parts?: Array<{ type?: string; comment_ids?: string[] }> } | undefined;
    expect(sendMsgBody?.parts).toContainEqual({
      type: 'code_comment_batch',
      comment_ids: [createdComment?.id],
    });
  });

  it('syncs Electron unread badge on change and resets to zero on unmount, handles onQuitHoldPrompt toast, and closes active tab via overlays store', async () => {
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    backend.addSession({
      id: 'sess-unread-badge',
      bot_id: botId,
      title: 'Unread badge session',
      unread_count: 3,
      muted: false,
    });
    backend.inbox = [
      {
        id: 'inb_badge_needs_you',
        bot_id: botId,
        session_id: 'sess-unread-badge',
        run_id: null,
        kind: 'cmd',
        state: 'pending',
        title: 'Approve command',
        summary: 'ls -la',
        payload: { command: 'ls -la' },
        revision: 1,
        created_at: '2026-12-20T08:00:00.000Z',
      },
    ];

    let quitHoldCb: ((payload: DesktopQuitHoldPromptEvent) => void) | null =
      null;
    const quitHoldUnsub = vi.fn(() => {
      quitHoldCb = null;
    });
    const setUnreadBadge = vi.fn<
      NonNullable<ElloDesktopBridge['setUnreadBadge']>
    >((req) =>
      Promise.resolve({
        ok: true as const,
        count: req.count,
        hasNeedsYou: Boolean(req.hasNeedsYou),
        badgeText:
          req.count > 0 ? String(req.count) : req.hasNeedsYou ? '•' : '',
        windowTitle: 'Ello',
      }),
    );
    const setKeepAwake = vi.fn((enabled: boolean) =>
      Promise.resolve({ enabled }),
    );
    const setQuitHold = vi.fn((enabled: boolean) =>
      Promise.resolve({ enabled }),
    );
    const onQuitHoldPrompt = vi.fn(
      (cb: (payload: DesktopQuitHoldPromptEvent) => void) => {
        quitHoldCb = cb;
        return quitHoldUnsub;
      },
    );

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      setUnreadBadge,
      setKeepAwake,
      setQuitHold,
      onQuitHoldPrompt,
    } as unknown as ElloDesktopBridge;

    const toastInfoSpy = vi.spyOn(toast, 'info');

    const homeSessionId = backend.bots.find(
      (b) => b.id === botId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected devLead home_session_id');
    const wb = getWorkbenchActions();
    wb.bindBotHomeSession(botId, homeSessionId);
    wb.openHomeTab(botId);

    const { unmount } = renderWithProviders(<RootRoute />, {
      route: `/s/${homeSessionId}`,
      shell: createTestShell(backend),
    });

    await waitFor(() => {
      expect(setUnreadBadge).toHaveBeenCalledWith(
        expect.objectContaining({
          hasNeedsYou: true,
        }),
      );
    });
    const lastCallBeforeUnmount = setUnreadBadge.mock.calls.at(-1)?.[0] as
      { count: number; hasNeedsYou: boolean } | undefined;
    expect(lastCallBeforeUnmount?.count).toBeGreaterThanOrEqual(1);
    expect(lastCallBeforeUnmount?.hasNeedsYou).toBe(true);

    // 限时免打扰已过期时 useIsDndActive() 为 false，不应误压制 P0 hasNeedsYou；真正生效且禁止穿透时压制为 false
    act(() => {
      getPrefsActions().setDnd({
        enabled: true,
        untilIso: '2020-01-01T00:00:00.000Z',
        allowP0Bypass: false,
      });
    });
    expect(
      (
        setUnreadBadge.mock.calls.at(-1)?.[0] as
          { hasNeedsYou: boolean } | undefined
      )?.hasNeedsYou,
    ).toBe(true);

    act(() => {
      getPrefsActions().setDnd({
        enabled: true,
        untilIso: null,
        allowP0Bypass: false,
      });
    });
    await waitFor(() => {
      expect(setUnreadBadge).toHaveBeenLastCalledWith(
        expect.objectContaining({ hasNeedsYou: false }),
      );
    });

    act(() => {
      getPrefsActions().setDnd({
        enabled: false,
        untilIso: null,
        allowP0Bypass: true,
      });
    });
    await waitFor(() => {
      expect(setUnreadBadge).toHaveBeenLastCalledWith(
        expect.objectContaining({ hasNeedsYou: true }),
      );
    });

    // 主进程发出 Quit: Hold 拦截提示时弹出双语轻提示
    expect(onQuitHoldPrompt).toHaveBeenCalledTimes(1);
    act(() => {
      quitHoldCb?.({ remainingMs: 1200 });
    });
    expect(toastInfoSpy).toHaveBeenCalledWith(
      expect.stringContaining('退出 Ello'),
      expect.objectContaining({ id: 'desktop-quit-hold-prompt' }),
    );

    // 在路由同步激活 Home 标签之后再打开可关闭草稿标签，使该标签成为当前焦点激活标签
    let closeableId = '';
    act(() => {
      const closeable = getWorkbenchActions().openDraftTab(
        botId,
        '待关闭草稿',
        'primary',
      );
      closeableId = closeable.id;
    });
    expect(
      selectFocusedGroupAndTab(
        getWorkbenchState().spacesByKey[botSpaceKey(botId)],
      )?.tab?.id,
    ).toBe(closeableId);

    // 通过 store/overlays.ts 强类型动作关闭当前激活的非钉死标签（取代旧 ello:space-close-active-tab）
    act(() => {
      getOverlaysActions().requestCloseActiveTab();
    });
    await waitFor(() => {
      const tabs = selectSpaceAllTabs(
        getWorkbenchState().spacesByKey[botSpaceKey(botId)],
      );
      expect(tabs.some((t) => t.id === closeableId)).toBe(false);
    });

    // 卸载桌面壳时清理监听并将 Dock 角标归零
    unmount();
    expect(quitHoldUnsub).toHaveBeenCalledTimes(1);
    expect(setUnreadBadge).toHaveBeenLastCalledWith({
      count: 0,
      hasNeedsYou: false,
    });
  });

  it('opens running-terminal confirmation dialog on split pane × click and recycles browser keep-alive snapshot on close', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const homeSessionId = backend.bots.find(
      (b) => b.id === botId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected devLead home_session_id');
    const spaceKey = botSpaceKey(botId);

    const wb = getWorkbenchActions();
    wb.bindBotHomeSession(botId, homeSessionId);
    wb.openHomeTab(botId);
    const terminalTab = wb.openToolTab(
      botId,
      {
        kind: 'terminal',
        title: 'dev server',
        terminalId: 'term_active_split_1',
        leaseId: 'lease_active_dev_server',
      },
      'secondary',
    );
    const browserTab = wb.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'Docs',
        browserTabId: 'btab_recycle_1',
        url: 'https://example.com/docs',
      },
      'secondary',
    );
    setBrowserSessionSnapshot('btab_recycle_1', {
      subTabs: [
        {
          browser_tab_id: 'btab_recycle_1',
          url: 'https://example.com/docs',
          title: 'Docs',
        },
      ],
      activeSubTabId: 'btab_recycle_1',
      history: ['https://example.com/docs'],
      historyIndex: 0,
    });

    const shell = createTestShell(backend);
    renderWithProviders(<RootRoute />, {
      route: `/s/${homeSessionId}`,
      shell,
    });

    // Clicking × on an active terminal split tab MUST prompt confirmation instead of silently closing
    const closeTermBtn = await screen.findByTestId(
      `pane-tab-close-${terminalTab.id}`,
    );
    await user.click(closeTermBtn);

    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).getByText('关闭正在运行的终端？'),
    ).toBeInTheDocument();
    // Terminal tab stays open until user confirms
    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[spaceKey],
        'terminal',
      ).some((t) => t.id === terminalTab.id),
    ).toBe(true);

    // Dismissing dialog keeps terminal tab alive
    await user.click(within(dialog).getByRole('button', { name: '取消' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[spaceKey],
        'terminal',
      ).some((t) => t.id === terminalTab.id),
    ).toBe(true);

    // Closing browser tab via split × recycles its browser-session-store snapshot
    expect(getBrowserSessionSnapshot('btab_recycle_1')).toBeDefined();
    const closeBrowserBtn = screen.getByTestId(
      `pane-tab-close-${browserTab.id}`,
    );
    await user.click(closeBrowserBtn);
    await waitFor(() => {
      expect(getBrowserSessionSnapshot('btab_recycle_1')).toBeUndefined();
    });
  });

  it('closes every sub-tab WebContentsView and clears snapshot when closing or pruning an outer multi-subtab Browser SpaceTab', async () => {
    const user = userEvent.setup();
    const closeBrowserTab = vi.fn().mockResolvedValue({ closed: true });
    const makeBrowserSnap = (id: string, url: string) => ({
      browser_tab_id: id,
      profile_id: 'default',
      partition_key: 'persist:ello-profile-default',
      url,
      title: 'Preview',
      can_go_back: false,
      can_go_forward: false,
      is_loading: false,
      devtools_open: false,
      inspect_mode: false,
      load_error: null,
      visible: true,
      bounds: { x: 0, y: 40, width: 520, height: 640 },
    });
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      closeBrowserTab,
      createBrowserTab: vi
        .fn()
        .mockImplementation((req: { browser_tab_id: string; url: string }) =>
          Promise.resolve(makeBrowserSnap(req.browser_tab_id, req.url)),
        ),
      navigateBrowserTab: vi
        .fn()
        .mockImplementation((id: string, url: string) =>
          Promise.resolve(makeBrowserSnap(id, url)),
        ),
      setBrowserTabBounds: vi
        .fn()
        .mockImplementation((id: string) =>
          Promise.resolve(makeBrowserSnap(id, 'http://localhost:5173')),
        ),
      syncBrowserComments: vi.fn().mockResolvedValue({ syncedCount: 0 }),
      onTabUpdated: vi.fn().mockReturnValue(() => undefined),
      onElementCommentAdded: vi.fn().mockReturnValue(() => undefined),
      onElementCommentUpdated: vi.fn().mockReturnValue(() => undefined),
      onElementCommentDeleted: vi.fn().mockReturnValue(() => undefined),
      setKeepAwake: vi.fn().mockResolvedValue({ enabled: false }),
      setQuitHold: vi.fn().mockResolvedValue({ enabled: false }),
      setUnreadBadge: vi.fn().mockResolvedValue({ count: 0 }),
      onQuitHoldPrompt: vi.fn().mockReturnValue(() => undefined),
    } as unknown as ElloDesktopBridge;

    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const homeSessionId = backend.bots.find(
      (b) => b.id === botId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected devLead home_session_id');
    const spaceKey = botSpaceKey(botId);

    const wb = getWorkbenchActions();
    wb.bindBotHomeSession(botId, homeSessionId);
    wb.openHomeTab(botId);
    const browserTab = wb.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'Preview',
        browserTabId: 'btab_multi_main',
        url: 'http://localhost:5173',
      },
      'secondary',
    );
    setBrowserSessionSnapshot('btab_multi_main', {
      subTabs: [
        {
          browser_tab_id: 'btab_multi_main',
          url: 'http://localhost:5173',
          title: 'Main',
        },
        {
          browser_tab_id: 'btab_multi_sub_1',
          url: 'http://localhost:6006',
          title: 'Storybook',
        },
        {
          browser_tab_id: 'btab_multi_sub_2',
          url: 'http://localhost:8765/docs',
          title: 'API Docs',
        },
      ],
      activeSubTabId: 'btab_multi_sub_2',
      history: ['http://localhost:5173'],
      historyIndex: 0,
    });

    const shell = createTestShell(backend);
    renderWithProviders(<RootRoute />, {
      route: `/s/${homeSessionId}`,
      shell,
    });

    const closeBrowserBtn = await screen.findByTestId(
      `pane-tab-close-${browserTab.id}`,
    );
    await user.click(closeBrowserBtn);

    await waitFor(() => {
      expect(getBrowserSessionSnapshot('btab_multi_main')).toBeUndefined();
    });
    expect(closeBrowserTab).toHaveBeenCalledTimes(3);
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_multi_main');
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_multi_sub_1');
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_multi_sub_2');

    // Removing the whole Bot space (reason !== 'close') MUST also dispose every sub-tab view
    closeBrowserTab.mockClear();
    wb.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'Preview 2',
        browserTabId: 'btab_prune_main',
        url: 'http://localhost:5173',
      },
      'secondary',
    );
    setBrowserSessionSnapshot('btab_prune_main', {
      subTabs: [
        {
          browser_tab_id: 'btab_prune_main',
          url: 'http://localhost:5173',
          title: 'Main',
        },
        {
          browser_tab_id: 'btab_prune_sub_1',
          url: 'http://localhost:3000',
          title: 'Sub 1',
        },
        {
          browser_tab_id: 'btab_prune_sub_2',
          url: 'http://localhost:4173',
          title: 'Sub 2',
        },
      ],
      activeSubTabId: 'btab_prune_sub_1',
      history: ['http://localhost:5173'],
      historyIndex: 0,
    });
    expect(getWorkbenchState().spacesByKey[spaceKey]).toBeDefined();
    act(() => {
      wb.removeBotSpace(botId);
    });
    expect(closeBrowserTab).toHaveBeenCalledTimes(3);
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_prune_main');
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_prune_sub_1');
    expect(closeBrowserTab).toHaveBeenCalledWith('btab_prune_sub_2');
    expect(getBrowserSessionSnapshot('btab_prune_main')).toBeUndefined();
  });

  it('wires three-level zoom routes (/ -> /b/:botId?tab=about -> /s/:sessionId) and navigates back to / when deleting a Bot', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });

    const botId = SEED_BOT_IDS.dailyBrief;
    const homeSessionId = backend.bots.find(
      (b) => b.id === botId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected dailyBrief home_session_id');

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            { path: paths.bot.path, element: <BotRoute /> },
            { path: paths.session.path, element: <SessionRoute /> },
            {
              path: paths.missionControl.path,
              element: <div data-testid="mock-mission-control">MC</div>,
            },
          ],
        },
      ],
      { initialEntries: ['/'] },
    );

    const unregister = registerNavigator(
      (to, options) => void router.navigate(to, options),
    );

    try {
      render(<RouterProvider router={router} />);

      // Level 1 (/): Global Command Stage renders without SessionWorkbench top bar
      expect(await screen.findByTestId('command-stage')).toBeInTheDocument();
      expect(screen.queryByTestId('session-workbench')).toBeNull();

      // Navigate into Level 2 (/b/:botId): LiveBotOverviewPage with 3 tabs + ?tab= query sync
      await act(async () => {
        await router.navigate(`/b/${botId}`);
      });
      expect(
        await screen.findByTestId('bot-overview-page'),
      ).toBeInTheDocument();

      // Clicking a session card enters Level 3 (/s/:sessionId) with SessionWorkbench
      await act(async () => {
        await router.navigate(`/s/${homeSessionId}`);
      });
      expect(
        await screen.findByTestId('session-workbench'),
      ).toBeInTheDocument();

      // Navigate to /b/:botId?tab=about -> embeds LiveBotConfigView and deletes Bot smoothly back to /
      await act(async () => {
        await router.navigate(`/b/${botId}?tab=about`);
      });
      expect(await screen.findByTestId('bot-config-view')).toBeInTheDocument();

      await user.click(screen.getByTestId('open-delete-bot-btn'));
      await user.click(await screen.findByTestId('confirm-delete-bot-btn'));

      await waitFor(() => {
        expect(router.state.location.pathname).toBe('/');
      });
      expect(await screen.findByTestId('command-stage')).toBeInTheDocument();

      // Navigating to /mission-control after deleting the Bot must NOT resurrect its deleted SessionWorkbench inside w-0 inert
      await act(async () => {
        await router.navigate(paths.missionControl.getHref());
      });
      expect(
        await screen.findByTestId('mock-mission-control'),
      ).toBeInTheDocument();
      expect(screen.queryByTestId('session-workbench')).toBeNull();
    } finally {
      unregister();
    }
  });

  it('supports RootRoute global zoom (Cmd/Alt+Arrows) between /, /b/:botId, and /s/:sessionId cleanly', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    const targetBotId = SEED_BOT_IDS.devLead;
    const targetBotHomeSid = backend.bots.find(
      (b) => b.id === targetBotId,
    )?.home_session_id;
    if (!targetBotHomeSid) throw new Error('expected devLead home_session_id');

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            {
              path: paths.missionControl.path,
              element: <MissionControlRoute />,
            },
            { path: paths.bot.path, element: <BotRoute /> },
            { path: paths.session.path, element: <SessionRoute /> },
          ],
        },
      ],
      { initialEntries: ['/mission-control'] },
    );

    const syncLocationHash = (path: string) => {
      window.location.hash = `#${path}`;
    };
    syncLocationHash('/');
    const unregister = registerNavigator((to, options) => {
      syncLocationHash(to);
      void router.navigate(to, options);
    });
    const unsubRouter = router.subscribe((state) => {
      syncLocationHash(`${state.location.pathname}${state.location.search}`);
    });

    const zoomModInit = isMac() ? { metaKey: true } : { altKey: true };

    try {
      render(<RouterProvider router={router} />);

      // Visiting /mission-control automatically redirects to / (Global Command Stage)
      await waitFor(() => {
        expect(router.state.location.pathname).toBe('/');
      });
      await screen.findByTestId('command-stage');

      // 1. At top-level /, Cmd/Alt+ArrowUp stays on /
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowUp', ...zoomModInit });
        await Promise.resolve();
      });
      expect(router.state.location.pathname).toBe('/');

      // 2. Navigate to /b/:botId, then Cmd/Alt+ArrowDown zooms into its home session (/s/:sessionId)
      await act(async () => {
        await router.navigate(`/b/${targetBotId}`);
      });
      expect(
        await screen.findByTestId('bot-overview-page'),
      ).toBeInTheDocument();

      await waitFor(() => {
        expect(getWorkbenchState().homeSessionIdByBotId[targetBotId]).toBe(
          targetBotHomeSid,
        );
      });
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowDown', ...zoomModInit });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/s/${targetBotHomeSid}`);
      });
      expect(
        await screen.findByTestId('session-workbench'),
      ).toBeInTheDocument();

      // 3. Cmd/Alt+ArrowUp zooms step-by-step back: /s/:sessionId -> /b/:botId -> /
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowUp', ...zoomModInit });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/b/${targetBotId}`);
      });

      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowUp', ...zoomModInit });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe('/');
      });
      expect(await screen.findByTestId('command-stage')).toBeInTheDocument();
    } finally {
      unsubRouter();
      unregister();
      window.location.hash = '';
    }
  });

  it('wires LiveAppSidebar + LiveTopBar + LiveProviderQuota, syncs [data-bot-floor], and routes to embedded /settings/usage', async () => {
    const prevInnerWidth = window.innerWidth;
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      writable: true,
      value: 1440,
    });
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    getPrefsActions().setBotFloorEnabled(true);

    const devLeadId = SEED_BOT_IDS.devLead;
    const homeSessionId = backend.bots.find(
      (b) => b.id === devLeadId,
    )?.home_session_id;
    if (!homeSessionId) throw new Error('expected devLead home_session_id');

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            { path: paths.bot.path, element: <BotRoute /> },
            { path: paths.session.path, element: <SessionRoute /> },
            { path: paths.settings.path, element: <SettingsRoute /> },
          ],
        },
      ],
      { initialEntries: ['/'] },
    );

    const unregister = registerNavigator(
      (to, options) => void router.navigate(to, options),
    );

    try {
      const view = render(<RouterProvider router={router} />);

      // Main shell mounts LiveAppSidebar + LiveTopBar + LiveProviderQuota
      expect(await screen.findByTestId('chrome-sidebar')).toBeInTheDocument();
      expect(screen.getByTestId('chrome-topbar')).toBeInTheDocument();
      expect(
        await screen.findByTestId('provider-quota-trigger-expanded'),
      ).toBeInTheDocument();

      // Floor tint activates when entering a Bot workspace (/b/:botId or /s/:sessionId)
      const floorRoot =
        view.container.querySelector<HTMLElement>('[data-bot-floor]');
      expect(floorRoot).not.toBeNull();
      expect(floorRoot?.style.getPropertyValue('--bot-chroma')).toBe('0');

      await act(async () => {
        await router.navigate(`/s/${homeSessionId}`);
      });
      await waitFor(() => {
        expect(
          Number(floorRoot?.style.getPropertyValue('--bot-chroma') || '0'),
        ).toBeGreaterThan(0);
      });

      // TopBar removes the old 4 tool buttons and exposes only the permanent + New Tab button
      expect(
        screen.queryByTestId('workbench-open-file'),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByTestId('workbench-open-terminal'),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByTestId('workbench-open-browser'),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByTestId('space-split-toggle'),
      ).not.toBeInTheDocument();

      const topBarPlus = screen.getByTestId('chrome-new-session');
      expect(topBarPlus).toBeInTheDocument();

      // Clicking + on single-pane /s/:sessionId reveals the tab header and opens NewTabLauncher idempotently
      await user.click(topBarPlus);
      expect(await screen.findByTestId('new-tab-launcher')).toBeInTheDocument();
      expect(screen.getAllByTestId(/^pane-tab-launcher:/)).toHaveLength(1);

      // Clicking + a second time focuses existing launcher without stacking duplicate tabs
      await user.click(topBarPlus);
      expect(screen.getAllByTestId(/^pane-tab-launcher:/)).toHaveLength(1);

      // Pressing Escape on empty Omnibox closes launcher and re-hides single-session tab header
      fireEvent.keyDown(screen.getByTestId('new-tab-launcher-input'), {
        key: 'Escape',
      });
      await waitFor(() => {
        expect(
          screen.queryByTestId('new-tab-launcher'),
        ).not.toBeInTheDocument();
      });

      // Opening launcher again and choosing "New Chat" binds botId = currentBotId (never unowned blank session)
      await user.click(topBarPlus);
      await user.click(await screen.findByTestId('launcher-action-new-chat'));
      await waitFor(() => {
        expect(
          screen.queryByTestId('new-tab-launcher'),
        ).not.toBeInTheDocument();
      });
      const draftTabs = Object.values(
        getWorkbenchState().spacesByKey[botSpaceKey(devLeadId)]?.tabsById ?? {},
      ).filter((t) => t.kind === 'draft');
      expect(draftTabs).toHaveLength(1);
      expect(draftTabs[0]?.botId).toBe(devLeadId);

      // Opening launcher from a second session prioritizes current route sessionId over stale space.activeSessionId
      const secondSession = backend.addSession({
        id: 'sess-route-priority-2',
        bot_id: devLeadId,
        title: 'Route Priority Chat',
      });
      await act(async () => {
        await router.navigate(`/s/${secondSession.id}`);
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/s/${secondSession.id}`);
      });
      // Simulate stale space.activeSessionId still pointing to homeSessionId before TopBar + click
      act(() => {
        const key = botSpaceKey(devLeadId);
        const space = getWorkbenchState().spacesByKey[key];
        if (space) {
          getWorkbenchActions().setSessionLayout(
            key,
            homeSessionId,
            space.layoutsBySessionId[homeSessionId] ?? {
              type: 'group',
              id: 'g-1',
              tabs: [`session:${homeSessionId}`],
              active: `session:${homeSessionId}`,
            },
          );
        }
      });
      await user.click(screen.getByTestId('chrome-new-session'));
      expect(await screen.findByTestId('new-tab-launcher')).toBeInTheDocument();
      const secondSessionLayout =
        getWorkbenchState().spacesByKey[botSpaceKey(devLeadId)]
          ?.layoutsBySessionId[secondSession.id];
      expect(
        secondSessionLayout?.type === 'group' ? secondSessionLayout.tabs : [],
      ).toContain('launcher:g-1');

      // Disabling Bot floor tint zeroes --bot-chroma immediately
      act(() => {
        getPrefsActions().setBotFloorEnabled(false);
      });
      await waitFor(() => {
        expect(floorRoot?.style.getPropertyValue('--bot-chroma')).toBe('0');
      });
      act(() => {
        getPrefsActions().setBotFloorEnabled(true);
      });

      // Opening provider quota popover -> "View details" navigates directly to /settings/usage
      await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
      const openUsageBtn = await screen.findByTestId(
        'provider-quota-open-usage',
      );
      await user.click(openUsageBtn);

      await waitFor(() => {
        expect(router.state.location.pathname).toBe('/settings/usage');
      });
      expect(await screen.findByTestId('usage-section')).toBeInTheDocument();
    } finally {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        writable: true,
        value: prevInnerWidth,
      });
      unregister();
    }
  });

  it('SessionTopBarMenuItems hides handoff on empty Home session and opens secondary terminal without fabricating CLI resume commands', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    const emptyHome = backend.addSession({
      id: 'sess-menu-empty-home',
      title: 'Home',
      session_kind: 'home',
      latest_seq: 0,
    });
    const { unmount: unmountEmptyHome } = renderWithProviders(
      <div role="menu">
        <SessionTopBarMenuItems
          session={emptyHome}
          onCloseMenu={vi.fn()}
          onOpenRename={vi.fn()}
          onOpenHandover={vi.fn()}
          onRequestStopChild={vi.fn()}
        />
      </div>,
      { shell },
    );
    expect(screen.queryByTestId('handoff-trigger')).toBeNull();
    unmountEmptyHome();

    const cliSession = backend.addSession({
      id: 'sess-menu-cli-resume',
      title: 'CLI 接力',
      cli_resume_command: 'claude --resume ext_conv_99',
    });
    const { unmount: unmountCli } = renderWithProviders(
      <div role="menu">
        <SessionTopBarMenuItems
          session={cliSession}
          onCloseMenu={vi.fn()}
          onOpenRename={vi.fn()}
          onOpenHandover={vi.fn()}
          onRequestStopChild={vi.fn()}
        />
      </div>,
      { shell },
    );
    await user.click(screen.getByTestId('continue-in-terminal-btn'));
    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[botSpaceKey(cliSession.bot_id)],
        'terminal',
      )[0]?.kind,
    ).toBe('terminal');
    unmountCli();

    const clipboardSpy = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined);
    const noCliResumeSession = backend.addSession({
      id: 'sess-menu-no-cli-cmd',
      title: '无外部 CLI 命令的项目会话',
      worktree_id: 'wt-ello-main',
      cli_resume_command: null,
    });
    renderWithProviders(
      <div role="menu">
        <SessionTopBarMenuItems
          session={noCliResumeSession}
          onCloseMenu={vi.fn()}
          onOpenRename={vi.fn()}
          onOpenHandover={vi.fn()}
          onRequestStopChild={vi.fn()}
        />
      </div>,
      { shell },
    );
    await user.click(screen.getByTestId('continue-in-terminal-btn'));
    expect(clipboardSpy).not.toHaveBeenCalled();
    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[botSpaceKey(noCliResumeSession.bot_id)],
        'terminal',
      ).length,
    ).toBeGreaterThanOrEqual(1);
    clipboardSpy.mockRestore();
  });

  it('SessionTopBarMenuItems + SessionActionDialogs support child delegation parent jump and stop confirmation', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const parent = backend.addSession({
      id: 'sess-parent-stop',
      title: '整理 PDF',
    });
    const childSeed = backend.addSession({
      id: 'sess-child-stop',
      title: '子任务',
      parent_session_id: parent.id,
      session_kind: 'delegation',
    });
    backend.startRun(childSeed.id, 'run-child-stop');
    const child = backend.session(childSeed.id);
    if (!child) throw new Error('expected running child session');

    const onRequestStopChild = vi.fn();
    const { unmount } = renderWithProviders(
      <div role="menu">
        <SessionTopBarMenuItems
          session={child}
          onCloseMenu={vi.fn()}
          onOpenRename={vi.fn()}
          onOpenHandover={vi.fn()}
          onRequestStopChild={onRequestStopChild}
        />
      </div>,
      { shell },
    );

    expect(
      await screen.findByTestId('session-menu-parent'),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId('session-menu-stop-child'));
    expect(onRequestStopChild).toHaveBeenCalledTimes(1);
    unmount();

    const onStopChildOpenChange = vi.fn();
    renderWithProviders(
      <SessionActionDialogs
        session={child}
        renameOpen={false}
        onRenameOpenChange={vi.fn()}
        handoverOpen={false}
        onHandoverOpenChange={vi.fn()}
        stopChildOpen
        onStopChildOpenChange={onStopChildOpenChange}
      />,
      { shell },
    );

    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '停止' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${child.id}/stop`,
        ),
      ).toBe(true);
    });
  });

  it('preserves persisted botFloor tint without flashing to neutral during cold-boot query hydration on /b/:botId', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    if (!origFetch) throw new Error('expected shell fetch');

    let releaseBotQueries!: () => void;
    const botQueriesGate = new Promise<void>((resolve) => {
      releaseBotQueries = resolve;
    });

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (url.pathname.startsWith('/v1/bots')) {
        await botQueriesGate;
      }
      return origFetch(input, init);
    };

    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    getPrefsActions().setBotFloorEnabled(true);
    getPrefsActions().setBotFloorHue(192, 0.9);

    const botId = SEED_BOT_IDS.devLead;
    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            { path: paths.bot.path, element: <BotRoute /> },
          ],
        },
      ],
      { initialEntries: [`/b/${botId}`] },
    );

    const unregister = registerNavigator(
      (to, options) => void router.navigate(to, options),
    );

    try {
      const view = render(<RouterProvider router={router} />);
      const floorRoot =
        view.container.querySelector<HTMLElement>('[data-bot-floor]');
      expect(floorRoot).not.toBeNull();

      // 冷启动查询尚在 pending 期间：必须保持 theme-boot.js 恢复的色相与色度，绝不归零并覆写偏好
      await act(async () => {
        await Promise.resolve();
      });
      expect(getPrefsState().botFloor).toEqual({
        enabled: true,
        hue: 192,
        chroma: 0.9,
      });
      expect(floorRoot?.style.getPropertyValue('--bot-hue')).toBe('192');
      expect(floorRoot?.style.getPropertyValue('--bot-chroma')).toBe('0.9');

      // 放行查询：解析出真实 Bot 后平滑收敛至目标 Bot 色相，且离开 Bot 路由回 / 后归零
      releaseBotQueries();
      expect(
        await screen.findByTestId('bot-overview-page'),
      ).toBeInTheDocument();
      await waitFor(() => {
        expect(
          Number(floorRoot?.style.getPropertyValue('--bot-chroma') || '0'),
        ).toBeGreaterThan(0);
      });

      await act(async () => {
        await router.navigate('/');
      });
      await waitFor(() => {
        expect(floorRoot?.style.getPropertyValue('--bot-chroma')).toBe('0');
      });
    } finally {
      releaseBotQueries();
      unregister();
    }
  });

  it('SessionActionDialogs releases nativeBrowserOccludedCount and resets open flags when session becomes null', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const initialSession = backend.addSession({
      id: 'sess-occlusion-reset',
      title: '遮罩对称测试',
    });

    const onRenameOpenChange = vi.fn();
    const onHandoverOpenChange = vi.fn();
    const onStopChildOpenChange = vi.fn();
    let clearSession!: () => void;

    function DialogHarness() {
      const [activeSession, setActiveSession] = useState<
        typeof initialSession | null
      >(initialSession);
      clearSession = () => {
        setActiveSession(null);
      };
      return (
        <SessionActionDialogs
          session={activeSession}
          renameOpen
          onRenameOpenChange={onRenameOpenChange}
          handoverOpen={false}
          onHandoverOpenChange={onHandoverOpenChange}
          stopChildOpen={false}
          onStopChildOpenChange={onStopChildOpenChange}
        />
      );
    }

    renderWithProviders(<DialogHarness />, { shell });

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    act(() => {
      clearSession();
    });

    await waitFor(() => {
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
      expect(onRenameOpenChange).toHaveBeenCalledWith(false);
    });
  });

  it('handles Cmd+[/] inside focused #composer, yields inside .xterm, navigates back from /settings, and deduplicates Electron IPC + keydown without double-stepping', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });

    const botId = SEED_BOT_IDS.devLead;
    const targetSession = backend.addSession({
      id: 'sess-nav-shortcuts',
      bot_id: botId,
      title: 'Shortcut Session',
    });
    const sessionId = targetSession.id;

    let navHistoryCb:
      | ((payload: {
          direction: 'back' | 'forward';
          fromBrowserView?: boolean;
        }) => void)
      | null = null;
    const navHistoryUnsub = vi.fn(() => {
      navHistoryCb = null;
    });
    const onNavHistory = vi.fn<NonNullable<ElloDesktopBridge['onNavHistory']>>(
      (cb) => {
        navHistoryCb = cb;
        return navHistoryUnsub;
      },
    );

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      onNavHistory,
    } as unknown as ElloDesktopBridge;

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            { path: paths.bot.path, element: <BotRoute /> },
            { path: paths.session.path, element: <SessionRoute /> },
            { path: paths.settings.path, element: <SettingsRoute /> },
          ],
        },
      ],
      { initialEntries: ['/'] },
    );

    const unregister = registerNavigator(
      (to, options) => void router.navigate(to, options),
    );

    // 创建一个模拟 .xterm 焦点宿主用于验证终端让渡与嵌套浏览器穿透
    const xtermHost = document.createElement('div');
    xtermHost.className = 'xterm';
    const xtermTextarea = document.createElement('textarea');
    xtermTextarea.className = 'xterm-helper-textarea';
    xtermHost.appendChild(xtermTextarea);
    document.body.appendChild(xtermHost);

    try {
      const { unmount } = render(<RouterProvider router={router} />);
      expect(await screen.findByTestId('command-stage')).toBeInTheDocument();
      expect(onNavHistory).toHaveBeenCalledTimes(1);

      // 构造 3 步路由栈：/ -> /b/:botId -> /s/:sessionId -> /settings/usage
      await act(async () => {
        await router.navigate(`/b/${botId}`);
      });
      expect(
        await screen.findByTestId('bot-overview-page'),
      ).toBeInTheDocument();

      await act(async () => {
        await router.navigate(`/s/${sessionId}`);
      });
      expect(
        await screen.findByTestId('session-workbench'),
      ).toBeInTheDocument();

      // 1. 聚焦会话 #composer（contenteditable="true"）时按 ⌘[ 后退到 /b/:botId，再按 ⌘] 前进回 /s/:sessionId
      const composer = await waitFor(() => {
        const el = document.getElementById('composer');
        if (!el) throw new Error('expected #composer');
        return el;
      });
      await act(async () => {
        composer.focus();
        fireEvent.keyDown(composer, {
          key: '[',
          code: 'BracketLeft',
          metaKey: true,
          bubbles: true,
        });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/b/${botId}`);
      });

      await act(async () => {
        fireEvent.keyDown(window, {
          key: ']',
          code: 'BracketRight',
          metaKey: true,
        });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/s/${sessionId}`);
      });

      // 2. 聚焦 .xterm 终端时，渲染层 keydown ⌘[ 与主框架来源 IPC 均让渡，绝不离开当前会话
      await act(async () => {
        xtermTextarea.focus();
        fireEvent.keyDown(xtermTextarea, {
          key: '[',
          code: 'BracketLeft',
          metaKey: true,
          bubbles: true,
        });
        navHistoryCb?.({ direction: 'back' });
        await Promise.resolve();
      });
      expect(router.state.location.pathname).toBe(`/s/${sessionId}`);

      // 3. 嵌套 WebContentsView 聚焦触发的 IPC（fromBrowserView: true）不受主框残留 .xterm 焦点影响，可靠后退一步
      await act(async () => {
        navHistoryCb?.({ direction: 'back', fromBrowserView: true });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/b/${botId}`);
      });
      await act(async () => {
        xtermTextarea.blur();
        await Promise.resolve();
      });

      // 回到 /s/:sessionId 后进入 /settings/usage（此时 LiveTopBar 已卸载）
      await act(async () => {
        await router.navigate(`/s/${sessionId}`);
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/s/${sessionId}`);
      });
      await act(async () => {
        await router.navigate('/settings/usage');
      });
      expect(await screen.findByTestId('usage-section')).toBeInTheDocument();
      expect(screen.queryByTestId('chrome-topbar')).toBeNull();

      // 4. 在 /settings/usage 下按 ⌘[（且同时模拟原生菜单 IPC + 渲染层 keydown 并发到达），仅后退 1 步到 /s/:sessionId，绝不连跳两步到 /b/:botId！
      await act(async () => {
        navHistoryCb?.({ direction: 'back' });
        fireEvent.keyDown(window, {
          key: '[',
          code: 'BracketLeft',
          metaKey: true,
        });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(`/s/${sessionId}`);
      });
      expect(router.state.location.pathname).not.toBe(`/b/${botId}`);

      unmount();
      expect(navHistoryUnsub).toHaveBeenCalledTimes(1);
    } finally {
      xtermHost.remove();
      unregister();
    }
  });

  it('closes flat Deck once on concurrent Electron onNavHistory back and DOM keydown without double-navigating the underlying route', async () => {
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    backend.workItems = [
      {
        id: 'wi_elec_flat',
        owner_bot_id: botId,
        owner_bot_name: 'Dev Lead',
        title: 'Electron 扁平任务',
        description: '',
        done_means: '',
        status: 'in_progress',
        priority: 'p1',
        project_id: null,
        worktree_id: null,
        session_id: null,
        swarm_task_id: null,
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        progress: {
          total: 0,
          done: 0,
          cancelled: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
        },
        revision: 1,
        created_at: '2026-12-24T03:00:00.000Z',
        updated_at: '2026-12-24T03:00:00.000Z',
        waiting_since: null,
      },
    ];
    backend.inbox = [];

    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });

    let navHistoryCb:
      | ((payload: {
          direction: 'back' | 'forward';
          fromBrowserView?: boolean;
        }) => void)
      | null = null;
    const onNavHistory = vi.fn<NonNullable<ElloDesktopBridge['onNavHistory']>>(
      (cb) => {
        navHistoryCb = cb;
        return () => {
          navHistoryCb = null;
        };
      },
    );

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      onNavHistory,
    } as unknown as ElloDesktopBridge;

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [
            { index: true, element: <IndexRoute /> },
            { path: paths.bot.path, element: <BotRoute /> },
          ],
        },
      ],
      { initialEntries: ['/', `/b/${botId}`], initialIndex: 1 },
    );

    const unregister = registerNavigator(
      (to, options) => void router.navigate(to, options),
    );

    try {
      const { unmount } = render(<RouterProvider router={router} />);
      expect(
        await screen.findByTestId('bot-overview-page'),
      ).toBeInTheDocument();

      // 1. 打开扁平任务一叠
      act(() => {
        getOverlaysActions().openDeckItem('wi_elec_flat');
      });
      const dialog = await screen.findByTestId('deck-dialog');
      await waitFor(() => {
        expect(within(dialog).getByTestId('deck-item-title')).toHaveTextContent(
          'Electron 扁平任务',
        );
      });

      // 2. 模拟 macOS Electron 菜单加速键（onNavHistory IPC）与 DOM ⌘[ 同次并发到达：
      //    仅关闭一叠一次，绝不双触发误退底层路由（仍停留在 /b/:botId）
      await act(async () => {
        navHistoryCb?.({ direction: 'back' });
        fireEvent.keyDown(window, {
          key: '[',
          code: 'BracketLeft',
          metaKey: true,
        });
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(getOverlaysState().deck).toBeNull();
      });
      expect(router.state.location.pathname).toBe(`/b/${botId}`);

      unmount();
    } finally {
      unregister();
    }
  });

  it('converges window document.title and Dock badge strictly to blocking attention count (ignoring unread chat sessions) and exposes + 新建任务 on /', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.workItems = [];
    backend.inbox = [
      {
        id: 'inb_badge_1',
        kind: 'cmd',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '高危命令审批',
        summary: 'git push',
        payload: {},
        created_at: '2026-12-22T09:00:00.000Z',
        revision: 1,
      },
      {
        id: 'inb_badge_2',
        kind: 'soul_edit',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        title: '人设更新提案',
        summary: 'SOUL.md diff',
        payload: {},
        created_at: '2026-12-22T09:01:00.000Z',
        revision: 1,
      },
    ];
    // Inflate unread chat session count (e.g., 23 unread messages) — MUST NEVER leak into Dock badge or document.title
    const noisySession = backend.addSession({
      id: 'sess_unread_23',
      bot_id: SEED_BOT_IDS.devLead,
      title: '未读聊天噪音',
    });
    noisySession.unread_count = 23;
    if (backend.bots[0]) {
      backend.bots[0].runtime_summary = {
        ...backend.bots[0].runtime_summary,
        active_run_count: 2,
      };
    }

    const setUnreadBadge = vi.fn().mockResolvedValue(undefined);
    const prevBridge = window.elloDesktop;
    window.elloDesktop = {
      ...(prevBridge ?? {}),
      isElectron: true,
      setUnreadBadge,
    } as ElloDesktopBridge;

    const shell = createTestShell(backend);
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });

    const router = createMemoryRouter(
      [
        {
          path: paths.root.path,
          element: (
            <TooltipProvider>
              <ConnectionProvider
                credentials={shell.credentials}
                shellOptions={shell.shellOptions}
              >
                <RootRoute />
              </ConnectionProvider>
            </TooltipProvider>
          ),
          children: [{ index: true, element: <IndexRoute /> }],
        },
      ],
      { initialEntries: ['/'] },
    );

    try {
      const { unmount } = render(<RouterProvider router={router} />);
      await screen.findByTestId('command-stage');

      // Dock badge & document.title strictly reflect 2 blocking items, NOT 23 unread chat messages
      await waitFor(() => {
        expect(setUnreadBadge).toHaveBeenCalledWith({
          count: 2,
          hasNeedsYou: true,
        });
      });
      expect(document.title).toContain('(2)');
      expect(document.title).not.toContain('23');

      // TopBar shows unified running pill (2 路运行中) and + 新建任务 button on /
      expect(screen.getByTestId('chrome-active-runs-pill')).toHaveTextContent(
        '2 路运行中',
      );
      await user.click(screen.getByTestId('chrome-new-task'));
      expect(
        await screen.findByTestId('new-work-item-dialog'),
      ).toBeInTheDocument();

      unmount();
    } finally {
      window.elloDesktop = prevBridge;
    }
  });
});
