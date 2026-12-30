import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  dispatchUINavigate,
  dispatchWorkbenchCommand,
  resetProcessedWorkbenchCommands,
} from './workbench-command-dispatcher';

import {
  acquirePtyEntry,
  destroyAllPtyEntries,
  getBrowserSessionSnapshot,
  hasPtyPoolEntry,
  resetBrowserSessionSnapshots,
  setBrowserSessionSnapshot,
  usePtyStore,
} from '@/features/workspace-panel';
import { registerNavigator } from '@/lib/navigation';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectActiveSessionLayout,
  selectFocusedGroupAndTab,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
} from '@/store/workbench';

describe('dispatchWorkbenchCommand (Focus Etiquette & Stage-Setting)', () => {
  beforeEach(() => {
    resetWorkbenchState();
    resetProcessedWorkbenchCommands();
  });

  it('opens right split and focuses immediately when user is in target Bot Space', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Home');

    const res = dispatchWorkbenchCommand(
      {
        command_id: 'cmd_1',
        action: 'open_tab',
        bot_id: 'bot_alpha',
        tab_kind: 'browser',
        pane: 'secondary',
        url: 'http://localhost:5173/usage',
        title: 'Usage',
        lease_id: 'lease_acc_1',
        reuse_origin: true,
        focus: true,
      },
      { currentPathname: '/b/bot_alpha' },
    );

    expect(res.applied).toBe(true);
    expect(res.backgroundStaged).toBe(false);

    const state = getWorkbenchState();
    expect(state.activeSpaceKey).toBe(botSpaceKey('bot_alpha'));
    expect(state.stageReadyNotice).toBeNull();
    const space = state.spacesByKey[botSpaceKey('bot_alpha')];
    const browserTabs = selectSpaceTabsByKind(space, 'browser');
    expect(browserTabs).toHaveLength(1);
    expect(browserTabs[0]?.url).toBe('http://localhost:5173/usage');
    expect(browserTabs[0]?.leaseId).toBe('lease_acc_1');
    expect(selectFocusedGroupAndTab(space)?.tab?.id).toBe(browserTabs[0]?.id);
  });

  it('stages in background without stealing activeSpaceKey when user is in another Bot Space or Mission Control', () => {
    getWorkbenchActions().activateBotSpace('bot_lead', 'Lead');
    getWorkbenchActions().activateBotSpace('bot_acceptance', 'Acceptance');
    // 用户当前停留在 bot_lead
    getWorkbenchActions().activateBotSpace('bot_lead', 'Lead');

    const res = dispatchWorkbenchCommand(
      {
        command_id: 'cmd_2',
        action: 'open_tab',
        bot_id: 'bot_acceptance',
        bot_name: '@acceptance',
        tab_kind: 'preview',
        pane: 'secondary',
        file_path: 'prototypes/usage.html',
        title: 'Usage 看板',
        focus: true,
      },
      { currentPathname: '/b/bot_lead' },
    );

    expect(res.applied).toBe(true);
    expect(res.backgroundStaged).toBe(true);

    const state = getWorkbenchState();
    // 绝不强切抢屏：用户仍然停留在 bot_lead
    expect(state.activeSpaceKey).toBe(botSpaceKey('bot_lead'));
    // 后台已在 bot_acceptance 铺好右分屏（旧 tab_kind: 'preview' 统一收敛为内置浏览器 'browser'）
    const accSpace = state.spacesByKey[botSpaceKey('bot_acceptance')];
    const accBrowserTabs = selectSpaceTabsByKind(accSpace, 'browser');
    expect(accBrowserTabs[0]?.kind).toBe('browser');
    expect(accBrowserTabs[0]?.filePath).toBe('prototypes/usage.html');
    // 顶部轻提示条已就绪且去除 @ 前缀
    expect(state.stageReadyNotice).not.toBeNull();
    expect(state.stageReadyNotice?.botName).toBe('acceptance');

    // 点击「切过去查看 ↗」原子切换并聚焦目标右分屏
    const jumped = getWorkbenchActions().jumpToStageReadyNotice();
    expect(jumped?.botId).toBe('bot_acceptance');
    expect(getWorkbenchState().activeSpaceKey).toBe(
      botSpaceKey('bot_acceptance'),
    );
    expect(getWorkbenchState().stageReadyNotice).toBeNull();
  });

  it('closes temporary tabs matching leaseId on cleanup_lease command', () => {
    getWorkbenchActions().activateBotSpace('bot_dev', 'Dev');
    dispatchWorkbenchCommand(
      {
        action: 'open_tab',
        bot_id: 'bot_dev',
        tab_kind: 'terminal',
        pane: 'secondary',
        terminal_id: 'term_stage_1',
        lease_id: 'lease_run_42',
      },
      { currentPathname: '/b/bot_dev' },
    );

    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[botSpaceKey('bot_dev')],
        'terminal',
      ),
    ).toHaveLength(1);

    dispatchWorkbenchCommand(
      {
        action: 'cleanup_lease',
        bot_id: 'bot_dev',
        lease_id: 'lease_run_42',
      },
      { currentPathname: '/b/bot_dev' },
    );

    const devSpace = getWorkbenchState().spacesByKey[botSpaceKey('bot_dev')];
    expect(selectSpaceTabsByKind(devSpace, 'terminal')).toHaveLength(0);
    expect(selectActiveSessionLayout(devSpace)?.type).toBe('group');
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    destroyAllPtyEntries();
    usePtyStore.getState().reset();
    resetOverlaysState();
  });

  it('resolves HashRouter routes (#/, #/mission-control, #/automations, #/b/:botId), deduplicates command_id, and releases keepAlive PTY pool resources on cleanup_lease', async () => {
    getWorkbenchActions().activateBotSpace('bot_dev', 'Dev');

    // Home route #/ MUST stage in background and raise StageReadyBanner even if activeSpaceKey still holds bot:bot_dev
    vi.stubGlobal('window', {
      location: { pathname: '/', hash: '#/' },
    });
    const homeRes = dispatchWorkbenchCommand({
      command_id: 'cmd_hash_home_0',
      action: 'open_tab',
      bot_id: 'bot_dev',
      bot_name: '@dev',
      tab_kind: 'browser',
      pane: 'secondary',
      url: 'http://127.0.0.1:5173/home-check',
      title: 'Home Check',
      lease_id: 'lease_home_0',
    });
    expect(homeRes.applied).toBe(true);
    expect(homeRes.backgroundStaged).toBe(true);
    expect(getWorkbenchState().stageReadyNotice?.botName).toBe('dev');

    // User stays on activeSpaceKey = bot:bot_dev, but HashRouter navigated to #/mission-control -> MUST stage in background and raise StageReadyBanner!
    getWorkbenchActions().dismissStageReadyNotice();
    vi.stubGlobal('window', {
      location: { pathname: '/', hash: '#/mission-control' },
    });
    const mcRes = dispatchWorkbenchCommand({
      command_id: 'cmd_hash_mc_1',
      action: 'open_tab',
      bot_id: 'bot_dev',
      bot_name: '@dev',
      tab_kind: 'browser',
      pane: 'secondary',
      url: 'http://127.0.0.1:5173',
      title: 'Dev Server',
      lease_id: 'lease_mc_1',
    });
    expect(mcRes.applied).toBe(true);
    expect(mcRes.backgroundStaged).toBe(true);
    expect(getWorkbenchState().stageReadyNotice?.botName).toBe('dev');

    // Duplicate delivery of same command_id via second SSE channel is deduped
    const dupRes = dispatchWorkbenchCommand({
      command_id: 'cmd_hash_mc_1',
      action: 'open_tab',
      bot_id: 'bot_dev',
      tab_kind: 'browser',
      url: 'http://127.0.0.1:5173',
    });
    expect(dupRes.applied).toBe(false);
    expect(dupRes.deduped).toBe(true);

    // Same for #/automations with a leased terminal tab backed by a keepAlive PTY pool entry
    getWorkbenchActions().dismissStageReadyNotice();
    vi.stubGlobal('window', {
      location: { pathname: '/index.html', hash: '#/automations' },
    });
    const wfRes = dispatchWorkbenchCommand({
      command_id: 'cmd_hash_wf_2',
      action: 'open_tab',
      bot_id: 'bot_dev',
      tab_kind: 'terminal',
      terminal_id: 'term_01JWF',
      lease_id: 'lease_mc_1',
    });
    expect(wfRes.backgroundStaged).toBe(true);
    expect(getWorkbenchState().stageReadyNotice).not.toBeNull();

    // Seed keepAlive pty-pool + usePtyStore entry matching leased terminal tab
    const onDisconnectPty = vi.fn();
    usePtyStore.getState().ensureSession('term_01JWF', 'WF Terminal');
    acquirePtyEntry('term_01JWF:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () =>
        Promise.resolve({
          wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_01JWF/ws',
          terminalId: 'term_01JWF',
        }),
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    await Promise.resolve();
    expect(hasPtyPoolEntry('term_01JWF:pane-1')).toBe(true);

    // Global cleanup_lease without bot_id closes leased tabs AND releases pty-pool + usePtyStore without killing backend PTY
    const cleanRes = dispatchWorkbenchCommand({
      command_id: 'cmd_clean_global',
      action: 'cleanup_lease',
      lease_id: 'lease_mc_1',
    });
    expect(cleanRes.applied).toBe(true);
    expect(hasPtyPoolEntry('term_01JWF:pane-1')).toBe(false);
    expect(
      usePtyStore.getState().sessions.some((s) => s.id === 'term_01JWF'),
    ).toBe(false);
    expect(onDisconnectPty).not.toHaveBeenCalled();
    expect(
      selectSpaceAllTabs(
        getWorkbenchState().spacesByKey[botSpaceKey('bot_dev')],
      ).some((t) => t.leaseId === 'lease_mc_1'),
    ).toBe(false);
  });

  it('routes WorkbenchCommandPayload with session_id into that exact session split layout without polluting other sessions', () => {
    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_alpha', 'Home');
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_other_2',
      title: 'Other Session',
    });
    const res = dispatchWorkbenchCommand(
      {
        command_id: 'cmd_sess_scope_1',
        action: 'open_tab',
        bot_id: 'bot_alpha',
        session_id: 'sess_target_1',
        tab_kind: 'browser',
        pane: 'secondary',
        url: 'http://localhost:5173/preview',
        title: 'Preview',
        focus: true,
      },
      { currentPathname: '/b/bot_alpha' },
    );
    expect(res.applied).toBe(true);
    expect(res.backgroundStaged).toBe(false);

    const space = getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')];
    expect(space?.layoutsBySessionId.sess_target_1?.type).toBe('split');
    expect(space?.layoutsBySessionId.sess_other_2?.type).toBe('group');
  });

  it('preserves explicit root_kind/root_id scope prefixes on file tabs and propagates allowed_local_root on browser tabs', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Home');

    dispatchWorkbenchCommand(
      {
        command_id: 'cmd_scope_file_1',
        action: 'open_tab',
        bot_id: 'bot_alpha',
        tab_kind: 'file',
        pane: 'secondary',
        file_path: 'reports/plan.md',
        root_kind: 'bot_workspace',
        root_id: 'bot_peer',
        title: 'plan.md',
        focus: true,
      },
      { currentPathname: '/b/bot_alpha' },
    );

    const fileTab = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')],
      'file',
    )[0];
    expect(fileTab?.kind).toBe('file');
    expect(fileTab?.filePath).toBe('bot_workspace:bot_peer/reports/plan.md');
    expect(fileTab?.title).toBe('plan.md');

    dispatchWorkbenchCommand(
      {
        command_id: 'cmd_scope_html_1',
        action: 'open_tab',
        bot_id: 'bot_alpha',
        tab_kind: 'browser',
        pane: 'secondary',
        url: 'file:///Users/alice/.ello/bots/bot_alpha/workspace/demo.html',
        allowed_local_root: '/Users/alice/.ello/bots/bot_alpha/workspace',
        root_kind: 'bot_workspace',
        root_id: 'bot_alpha',
        title: 'demo.html',
        focus: true,
      },
      { currentPathname: '/b/bot_alpha' },
    );

    const browserTab = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')],
      'browser',
    )[0];
    expect(browserTab?.kind).toBe('browser');
    expect(browserTab?.allowedLocalRoot).toBe(
      '/Users/alice/.ello/bots/bot_alpha/workspace',
    );
  });

  it('releases terminal PTY pool/store and Electron native browser view on close_tab without touching pinned tabs', async () => {
    const closeBrowserTabSpy = vi.fn().mockResolvedValue({ closed: true });
    vi.stubGlobal('window', {
      location: { pathname: '/', hash: '#/b/bot_close' },
      elloDesktop: {
        isElectron: true,
        platform: 'darwin',
        closeBrowserTab: closeBrowserTabSpy,
      },
    });

    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_close', 'Home');
    const termTab = actions.openToolTab(
      'bot_close',
      {
        kind: 'terminal',
        title: 'Closeable PTY',
        terminalId: 'term_close_cmd_1',
      },
      'secondary',
    );
    const browserTab = actions.openToolTab(
      'bot_close',
      {
        kind: 'browser',
        title: 'Closeable Browser',
        browserTabId: 'btab_close_cmd_1',
        url: 'https://example.com/close-test',
      },
      'secondary',
    );
    resetBrowserSessionSnapshots();
    setBrowserSessionSnapshot('btab_close_cmd_1', {
      subTabs: [
        {
          browser_tab_id: 'btab_close_cmd_1',
          url: 'https://example.com/close-test',
          title: 'Main',
        },
        {
          browser_tab_id: 'btab_close_cmd_sub1',
          url: 'https://example.com/sub-1',
          title: 'Sub 1',
        },
        {
          browser_tab_id: 'btab_close_cmd_sub2',
          url: 'https://example.com/sub-2',
          title: 'Sub 2',
        },
      ],
      activeSubTabId: 'btab_close_cmd_sub2',
      history: ['https://example.com/close-test'],
      historyIndex: 0,
    });

    const onDisconnectPty = vi.fn();
    usePtyStore.getState().ensureSession('term_close_cmd_1', 'Closeable PTY');
    acquirePtyEntry('term_close_cmd_1:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty: () =>
        Promise.resolve({
          wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_close_cmd_1/ws',
          terminalId: 'term_close_cmd_1',
        }),
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    await Promise.resolve();
    expect(hasPtyPoolEntry('term_close_cmd_1:pane-1')).toBe(true);

    const closedHooks: string[] = [];
    dispatchWorkbenchCommand(
      {
        command_id: 'cmd_close_term_1',
        action: 'close_tab',
        bot_id: 'bot_close',
        tab_id: termTab.id,
      },
      {
        currentPathname: '/b/bot_close',
        onBeforeCloseLeaseTab: (tab) => {
          closedHooks.push(tab.id);
        },
      },
    );
    expect(hasPtyPoolEntry('term_close_cmd_1:pane-1')).toBe(false);
    expect(
      usePtyStore.getState().sessions.some((s) => s.id === 'term_close_cmd_1'),
    ).toBe(false);
    expect(onDisconnectPty).not.toHaveBeenCalled();
    expect(closedHooks).toContain(termTab.id);

    dispatchWorkbenchCommand(
      {
        command_id: 'cmd_close_browser_1',
        action: 'close_tab',
        bot_id: 'bot_close',
        tab_id: browserTab.id,
      },
      {
        currentPathname: '/b/bot_close',
        onBeforeCloseLeaseTab: (tab) => {
          closedHooks.push(tab.id);
        },
      },
    );
    expect(closeBrowserTabSpy).toHaveBeenCalledTimes(3);
    expect(closeBrowserTabSpy).toHaveBeenCalledWith('btab_close_cmd_1');
    expect(closeBrowserTabSpy).toHaveBeenCalledWith('btab_close_cmd_sub1');
    expect(closeBrowserTabSpy).toHaveBeenCalledWith('btab_close_cmd_sub2');
    expect(getBrowserSessionSnapshot('btab_close_cmd_1')).toBeUndefined();
    expect(closedHooks).toContain(browserTab.id);

    // Attempting close_tab on pinned Home must neither close it nor invoke cleanup hook
    dispatchWorkbenchCommand(
      {
        command_id: 'cmd_close_pinned_home',
        action: 'close_tab',
        bot_id: 'bot_close',
        tab_id: 'home:bot_close',
      },
      {
        currentPathname: '/b/bot_close',
        onBeforeCloseLeaseTab: (tab) => {
          closedHooks.push(tab.id);
        },
      },
    );
    expect(closedHooks).not.toContain('home:bot_close');
  });
});

describe('dispatchUINavigate (ello open gentle desktop navigation)', () => {
  const fixedNow = Date.parse('2026-12-26T12:00:10.000Z');
  let navigatedTargets: string[] = [];
  let unregisterNav: (() => void) | null = null;

  beforeEach(() => {
    resetWorkbenchState();
    resetOverlaysState();
    resetProcessedWorkbenchCommands();
    navigatedTargets = [];
    unregisterNav = registerNavigator((to) => {
      navigatedTargets.push(to);
    });
  });

  afterEach(() => {
    unregisterNav?.();
    unregisterNav = null;
    vi.unstubAllGlobals();
    resetOverlaysState();
  });

  it('opens file and url tabs in background without stealing active space or route when focus is false', () => {
    getWorkbenchActions().activateBotSpace('bot_current', 'Current');
    getWorkbenchActions().activateBotSpace('bot_target', 'Target');
    getWorkbenchActions().activateBotSpace('bot_current', 'Current');

    const fileRes = dispatchUINavigate(
      {
        request_id: 'nav_file_bg',
        target_type: 'file',
        bot_id: 'bot_target',
        worktree_id: 'wt_1',
        file_path: 'src/main.go',
        line: 42,
        focus: false,
        at: '2026-12-26T12:00:08.000Z',
      },
      { currentPathname: '/b/bot_current', now: () => fixedNow },
    );

    expect(fileRes.applied).toBe(true);
    expect(fileRes.ackStatus).toBe('navigated');
    expect(fileRes.backgroundStaged).toBe(true);
    expect(getWorkbenchState().activeSpaceKey).toBe(botSpaceKey('bot_current'));
    expect(navigatedTargets).toEqual([]);
    const fileTab = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_target')],
      'file',
    )[0];
    expect(fileTab).toMatchObject({
      kind: 'file',
      filePath: 'src/main.go',
      worktreeId: 'wt_1',
      revealLine: 42,
    });

    const urlRes = dispatchUINavigate(
      {
        request_id: 'nav_url_bg',
        target_type: 'url',
        bot_id: 'bot_target',
        url: 'http://127.0.0.1:5173/preview',
        focus: false,
        at: '2026-12-26T12:00:09.000Z',
      },
      { currentPathname: '/b/bot_current', now: () => fixedNow },
    );
    expect(urlRes.applied).toBe(true);
    expect(urlRes.ackStatus).toBe('navigated');
    expect(urlRes.backgroundStaged).toBe(true);
    expect(getWorkbenchState().activeSpaceKey).toBe(botSpaceKey('bot_current'));
    expect(navigatedTargets).toEqual([]);
  });

  it('activates Deck overlay or navigates route only when focus is explicitly true', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Alpha');

    // work_item with focus: false MUST NOT pop Deck modal over user typing
    const bgItem = dispatchUINavigate(
      {
        request_id: 'nav_item_bg',
        target_type: 'work_item',
        target_id: 'wi_quiet_1',
        bot_id: 'bot_alpha',
        focus: false,
        at: '2026-12-26T12:00:09.000Z',
      },
      { currentPathname: '/b/bot_alpha', now: () => fixedNow },
    );
    expect(bgItem.applied).toBe(true);
    expect(bgItem.ackStatus).toBe('navigated');
    expect(bgItem.backgroundStaged).toBe(true);
    expect(getOverlaysState().deck).toBeNull();
    expect(getWorkbenchState().stageReadyNotice?.targetLabel).toBe(
      'wi_quiet_1',
    );

    // work_item with focus: true opens Deck overlay directly
    const fgItem = dispatchUINavigate(
      {
        request_id: 'nav_item_fg',
        target_type: 'work_item',
        target_id: 'wi_focus_2',
        bot_id: 'bot_alpha',
        focus: true,
        at: '2026-12-26T12:00:09.500Z',
      },
      { currentPathname: '/b/bot_alpha', now: () => fixedNow },
    );
    expect(fgItem.applied).toBe(true);
    expect(fgItem.ackStatus).toBe('navigated');
    expect(fgItem.backgroundStaged).toBe(false);
    expect(getOverlaysState().deck?.itemId).toBe('wi_focus_2');

    // session with focus: true navigates route
    const fgSession = dispatchUINavigate(
      {
        request_id: 'nav_sess_fg',
        target_type: 'session',
        target_id: 'sess_jump_9',
        bot_id: 'bot_alpha',
        focus: true,
        at: '2026-12-26T12:00:09.500Z',
      },
      { currentPathname: '/mission-control', now: () => fixedNow },
    );
    expect(fgSession.applied).toBe(true);
    expect(navigatedTargets).toEqual(['/s/sess_jump_9']);
  });

  it('deduplicates repeated request_id and drops commands older than 10 seconds', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Alpha');

    const first = dispatchUINavigate(
      {
        request_id: 'nav_dedup_1',
        target_type: 'session',
        target_id: 'sess_once',
        focus: true,
        at: '2026-12-26T12:00:05.000Z',
      },
      { now: () => fixedNow },
    );
    expect(first.applied).toBe(true);
    expect(first.deduped).toBeUndefined();
    expect(navigatedTargets).toEqual(['/s/sess_once']);

    const second = dispatchUINavigate(
      {
        request_id: 'nav_dedup_1',
        target_type: 'session',
        target_id: 'sess_once',
        focus: true,
        at: '2026-12-26T12:00:05.000Z',
      },
      { now: () => fixedNow },
    );
    expect(second.applied).toBe(false);
    expect(second.deduped).toBe(true);
    expect(navigatedTargets).toEqual(['/s/sess_once']);

    const expired = dispatchUINavigate(
      {
        request_id: 'nav_stale_1',
        target_type: 'work_item',
        target_id: 'wi_stale',
        focus: true,
        at: '2026-12-26T11:59:59.000Z',
      },
      { now: () => fixedNow },
    );
    expect(expired.applied).toBe(false);
    expect(expired.expired).toBe(true);
    expect(expired.ackStatus).toBe('ignored');
    expect(getOverlaysState().deck).toBeNull();
  });

  it('forwards allowed_local_root from ui.navigate into BrowserTab and derives a non-empty fallback title', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Alpha');

    const res = dispatchUINavigate(
      {
        request_id: 'nav_local_html_root',
        target_type: 'url',
        target_id:
          'file:///Users/dev/.ello/bots/bot_alpha/workspace/report.html',
        url: 'file:///Users/dev/.ello/bots/bot_alpha/workspace/report.html',
        bot_id: 'bot_alpha',
        session_id: 'sess_preview_1',
        allowed_local_root: '/Users/dev/.ello/bots/bot_alpha/workspace',
        focus: true,
        at: '2026-12-26T12:00:08.000Z',
      },
      { currentPathname: '/b/bot_alpha', now: () => fixedNow },
    );

    expect(res.applied).toBe(true);
    const space = getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')];
    const browserTabs = selectSpaceTabsByKind(space, 'browser');
    expect(browserTabs).toHaveLength(1);
    expect(browserTabs[0]?.allowedLocalRoot).toBe(
      '/Users/dev/.ello/bots/bot_alpha/workspace',
    );
    expect(browserTabs[0]?.title).toBe('report.html');
  });
});
