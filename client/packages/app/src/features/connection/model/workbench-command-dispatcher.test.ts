import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  dispatchWorkbenchCommand,
  resetProcessedWorkbenchCommands,
} from './workbench-command-dispatcher';

import {
  acquirePtyEntry,
  destroyAllPtyEntries,
  hasPtyPoolEntry,
  usePtyStore,
} from '@/features/workspace-panel';
import { getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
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
    const layout = state.spacesByKey[botSpaceKey('bot_alpha')];
    expect(layout?.secondary?.tabs).toHaveLength(1);
    expect(layout?.secondary?.tabs[0]?.url).toBe('http://localhost:5173/usage');
    expect(layout?.secondary?.tabs[0]?.leaseId).toBe('lease_acc_1');
    expect(layout?.focusedPane).toBe('secondary');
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
    const accLayout = state.spacesByKey[botSpaceKey('bot_acceptance')];
    expect(accLayout?.secondary?.tabs[0]?.kind).toBe('browser');
    expect(accLayout?.secondary?.tabs[0]?.filePath).toBe(
      'prototypes/usage.html',
    );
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
      getWorkbenchState().spacesByKey[botSpaceKey('bot_dev')]?.secondary?.tabs,
    ).toHaveLength(1);

    dispatchWorkbenchCommand(
      {
        action: 'cleanup_lease',
        bot_id: 'bot_dev',
        lease_id: 'lease_run_42',
      },
      { currentPathname: '/b/bot_dev' },
    );

    expect(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_dev')]?.secondary,
    ).toBeNull();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    destroyAllPtyEntries();
    usePtyStore.getState().reset();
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
      getWorkbenchState().spacesByKey[
        botSpaceKey('bot_dev')
      ]?.secondary?.tabs.some((t) => t.leaseId === 'lease_mc_1'),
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

    const spaceV3 = getWorkbenchState().spacesV3ByKey[botSpaceKey('bot_alpha')];
    expect(spaceV3?.layoutsBySessionId.sess_target_1?.type).toBe('split');
    expect(spaceV3?.layoutsBySessionId.sess_other_2?.type).toBe('group');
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

    const fileTab =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')]?.secondary
        ?.tabs[0];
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

    const browserTab =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')]?.secondary
        ?.tabs[1];
    expect(browserTab?.kind).toBe('browser');
    expect(browserTab?.allowedLocalRoot).toBe(
      '/Users/alice/.ello/bots/bot_alpha/workspace',
    );
  });
});
