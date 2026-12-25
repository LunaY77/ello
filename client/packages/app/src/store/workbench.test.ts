import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from 'vitest';

const storageHarness = vi.hoisted(() => {
  const data = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return data.size;
    },
    clear: () => {
      data.clear();
    },
    getItem: (key: string) => data.get(key) ?? null,
    key: (index: number) => Array.from(data.keys())[index] ?? null,
    removeItem: (key: string) => {
      data.delete(key);
    },
    setItem: (key: string, value: string) => {
      data.set(key, value);
    },
  };
  const origLocalStorage = Object.getOwnPropertyDescriptor(
    globalThis,
    'localStorage',
  );
  const origWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
  Object.defineProperty(globalThis, 'localStorage', {
    value: storage,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'window', {
    value: { localStorage: storage },
    configurable: true,
    writable: true,
  });
  return {
    storage,
    restore: () => {
      data.clear();
      if (origLocalStorage) {
        Object.defineProperty(globalThis, 'localStorage', origLocalStorage);
      } else {
        delete (globalThis as Record<string, unknown>).localStorage;
      }
      if (origWindow) {
        Object.defineProperty(globalThis, 'window', origWindow);
      } else {
        delete (globalThis as Record<string, unknown>).window;
      }
    },
  };
});

import {
  botSpaceKey,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  MAX_SPACE_PANE_TABS,
  readSessionScrollSnapshot,
  rehydrateWorkbenchSpaces,
  registerWorkbenchTabDisposer,
  resetWorkbenchState,
  sanitizeWorkbenchSpacesSnapshot,
  SPACES_PERSIST_DEBOUNCE_MS,
  SPLIT_RATIO_DEFAULT,
  SPLIT_RATIO_MAX,
  SPLIT_RATIO_MIN,
  SPLIT_RATIO_RESET,
  WORKBENCH_SPACES_STORAGE_KEY,
} from './workbench';
import { countPanes, listGroups, moveTab } from './workbench-layout';
import { WORKBENCH_V3_STORAGE_KEY } from './workbench-migration';

beforeEach(() => {
  storageHarness.storage.clear();
  resetWorkbenchState();
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

afterAll(() => {
  resetWorkbenchState();
  storageHarness.restore();
});

describe('workbench store (Bot Spaces & per-session split)', () => {
  it('enforces Home dedup, pinned immutability, and non-crossable reorder', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_alpha');

    actions.openHomeTab('bot_alpha');
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_home_1',
      title: 'Home Chat',
      isHome: true,
    });
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_side_1',
      title: 'Refactor API',
    });
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_side_2',
      title: 'Fix CSS',
    });

    const layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.primary.tabs.map((t) => t.id)).toEqual([
      'home:bot_alpha',
      'session:sess_side_1',
      'session:sess_side_2',
    ]);
    expect(layout?.primary.tabs[0]?.pinned).toBe(true);

    // Pinned Home cannot be closed
    const closed = actions.closeSpaceTab(key, 'primary', 'home:bot_alpha');
    expect(closed).toBeNull();
    expect(getWorkbenchState().spacesByKey[key]?.primary.tabs[0]?.id).toBe(
      'home:bot_alpha',
    );

    // Reordering cannot move Home or cross index 0
    actions.reorderSpaceTab(key, 'primary', 0, 2);
    actions.reorderSpaceTab(key, 'primary', 2, 0);
    expect(
      getWorkbenchState().spacesByKey[key]?.primary.tabs.map((t) => t.id),
    ).toEqual(['home:bot_alpha', 'session:sess_side_1', 'session:sess_side_2']);

    // Reordering non-pinned tabs works
    actions.reorderSpaceTab(key, 'primary', 2, 1);
    expect(
      getWorkbenchState().spacesByKey[key]?.primary.tabs.map((t) => t.id),
    ).toEqual(['home:bot_alpha', 'session:sess_side_2', 'session:sess_side_1']);
  });

  it('isolates tabs and split layouts across Bot Spaces', () => {
    const actions = getWorkbenchActions();
    actions.openToolTab('bot_a', { kind: 'terminal', title: 'zsh A' });
    actions.openToolTab('bot_b', {
      kind: 'browser',
      title: 'Docs B',
      url: 'https://example.com',
    });

    const state = getWorkbenchState();
    expect(state.activeSpaceKey).toBe(botSpaceKey('bot_b'));
    expect(state.lastBotSpaceKey).toBe(botSpaceKey('bot_b'));
    expect(
      state.spacesByKey[botSpaceKey('bot_a')]?.primary.tabs.some(
        (t) => t.kind === 'terminal',
      ),
    ).toBe(true);
    expect(
      state.spacesByKey[botSpaceKey('bot_b')]?.primary.tabs.some(
        (t) => t.kind === 'browser',
      ),
    ).toBe(true);
  });

  it('drops legacy persisted group:* spaces cleanly on cold rehydrate', () => {
    localStorage.setItem(
      WORKBENCH_SPACES_STORAGE_KEY,
      JSON.stringify({
        activeSpaceKey: 'group:grp_legacy',
        lastBotSpaceKey: botSpaceKey('bot_live'),
        spacesByKey: {
          'group:grp_legacy': {
            primary: {
              tabs: [{ id: 'group:grp_legacy', kind: 'group', title: 'Old' }],
              activeTabId: 'group:grp_legacy',
            },
            secondary: null,
            splitRatio: 0.52,
            focusedPane: 'primary',
          },
          [botSpaceKey('bot_live')]: {
            primary: {
              tabs: [
                {
                  id: 'home:bot_live',
                  kind: 'home',
                  botId: 'bot_live',
                  title: 'Home',
                  pinned: true,
                },
              ],
              activeTabId: 'home:bot_live',
            },
            secondary: null,
            splitRatio: 0.52,
            focusedPane: 'primary',
          },
        },
      }),
    );
    resetWorkbenchState();
    rehydrateWorkbenchSpaces();
    const state = getWorkbenchState();
    expect(Object.keys(state.spacesByKey)).not.toContain('group:grp_legacy');
    expect(state.spacesByKey[botSpaceKey('bot_live')]).toBeDefined();
    expect(state.activeSpaceKey).toBeNull();
    expect(state.lastBotSpaceKey).toBe(botSpaceKey('bot_live'));
  });

  it('promotes draft tabs in-place on first message and strips unsent drafts on persist', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_draft');
    const draft1 = actions.openDraftTab('bot_draft', '新子会话');
    const draft2 = actions.openDraftTab('bot_draft', '未发草稿');

    expect(draft1.kind).toBe('draft');
    const promoted = actions.promoteDraftTab('bot_draft', draft1.id, {
      sessionId: 'sess_real_99',
      title: '排查内存泄漏',
    });
    expect(promoted?.id).toBe('session:sess_real_99');
    expect(promoted?.kind).toBe('session');

    // In-place replacement preserves tab order
    const tabsBeforeSave =
      getWorkbenchState().spacesByKey[key]?.primary.tabs ?? [];
    expect(tabsBeforeSave.map((t) => t.id)).toEqual([
      'home:bot_draft',
      'session:sess_real_99',
      draft2.id,
    ]);

    // Debounced persist fires after 200ms into workbench storage and strips unsent draft2
    expect(localStorage.getItem(WORKBENCH_V3_STORAGE_KEY)).toBeNull();
    vi.advanceTimersByTime(SPACES_PERSIST_DEBOUNCE_MS);
    const raw = localStorage.getItem(WORKBENCH_V3_STORAGE_KEY);
    expect(raw).not.toBeNull();

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();
    const restoredTabs =
      getWorkbenchState().spacesByKey[key]?.primary.tabs ?? [];
    expect(restoredTabs.map((t) => t.id)).toEqual([
      'home:bot_draft',
      'session:sess_real_99',
    ]);
  });

  it('handles split toggle, cross-pane move, ratio clamping/reset, and auto-collapse', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_split');
    actions.openHomeTab('bot_split');
    const termTab = actions.openToolTab(
      'bot_split',
      {
        kind: 'terminal',
        title: 'Term 1',
      },
      'secondary',
    );
    const fileTab = actions.openToolTab(
      'bot_split',
      {
        kind: 'file',
        filePath: 'src/app.ts',
        title: 'app.ts',
      },
      'secondary',
    );

    let layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.secondary).not.toBeNull();
    expect(layout?.secondary?.tabs.some((t) => t.id === fileTab.id)).toBe(true);
    expect(layout?.splitRatio).toBe(SPLIT_RATIO_DEFAULT);

    // Toggle split collapses 2-pane back into 1 pane while preserving all open tool tabs
    actions.toggleSplit(key);
    expect(getWorkbenchState().spacesByKey[key]?.secondary).toBeNull();
    const collapsedV3 =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[
        'home:bot_split'
      ];
    expect(collapsedV3 && countPanes(collapsedV3)).toBe(1);

    // Toggle split again re-opens secondary pane with active non-pinned tab
    actions.toggleSplit(key);
    layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.secondary).not.toBeNull();
    expect(layout?.secondary?.tabs[0]?.id).toBe(fileTab.id);

    // Clamp splitRatio to [0.3, 0.7] and reset to 0.5
    actions.setSplitRatio(key, 0.1);
    expect(getWorkbenchState().spacesByKey[key]?.splitRatio).toBe(
      SPLIT_RATIO_MIN,
    );
    actions.setSplitRatio(key, 0.95);
    expect(getWorkbenchState().spacesByKey[key]?.splitRatio).toBe(
      SPLIT_RATIO_MAX,
    );
    actions.resetSplitRatio(key);
    expect(getWorkbenchState().spacesByKey[key]?.splitRatio).toBe(
      SPLIT_RATIO_RESET,
    );

    // Move non-pinned tab from primary -> secondary
    actions.moveTabAcrossPanes(key, 'primary', termTab.id, 'secondary');
    layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.secondary?.tabs.some((t) => t.id === termTab.id)).toBe(true);
    expect(layout?.focusedPane).toBe('secondary');

    // Moving pinned Home across panes is refused
    actions.moveTabAcrossPanes(key, 'primary', 'home:bot_split', 'secondary');
    expect(getWorkbenchState().spacesByKey[key]?.primary.tabs[0]?.id).toBe(
      'home:bot_split',
    );

    // Closing all tabs in secondary auto-collapses secondary pane back to null
    const secIds = [
      ...(getWorkbenchState().spacesByKey[key]?.secondary?.tabs.map(
        (t) => t.id,
      ) ?? []),
    ];
    for (const tid of secIds) {
      actions.closeSpaceTab(key, 'secondary', tid);
    }
    expect(getWorkbenchState().spacesByKey[key]?.secondary).toBeNull();
    expect(getWorkbenchState().spacesByKey[key]?.focusedPane).toBe('primary');

    // Moving a non-pinned primary tab into secondary when single-pane auto-opens split
    const docTab = actions.openToolTab('bot_split', {
      kind: 'file',
      filePath: 'README.md',
      title: 'README.md',
    });
    actions.moveTabAcrossPanes(key, 'primary', docTab.id, 'secondary');
    expect(getWorkbenchState().spacesByKey[key]?.secondary?.tabs[0]?.id).toBe(
      docTab.id,
    );
  });

  it('hydrates compatible storage snapshot cleanly while retaining fallback key and isolates per-session layouts', () => {
    const botKey = botSpaceKey('bot_mig');
    const v2Raw = JSON.stringify({
      version: 2,
      activeSpaceKey: botKey,
      lastBotSpaceKey: botKey,
      inspectorTab: 'memory',
      spacesByKey: {
        [botKey]: {
          primary: {
            tabs: [
              {
                id: 'home:bot_mig',
                kind: 'home',
                botId: 'bot_mig',
                title: 'Home',
                pinned: true,
              },
              {
                id: 'session:s_a',
                kind: 'session',
                botId: 'bot_mig',
                sessionId: 's_a',
                title: 'Session A',
              },
            ],
            activeTabId: 'session:s_a',
          },
          secondary: {
            tabs: [
              {
                id: 'file:README.md',
                kind: 'file',
                filePath: 'README.md',
                title: 'README.md',
                sessionId: 's_a',
              },
            ],
            activeTabId: 'file:README.md',
          },
          splitRatio: 0.55,
          focusedPane: 'primary',
        },
      },
    });
    localStorage.setItem(WORKBENCH_SPACES_STORAGE_KEY, v2Raw);

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();

    // Fallback storage key MUST remain intact while current storage key is written
    expect(localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY)).toBe(v2Raw);
    expect(localStorage.getItem(WORKBENCH_V3_STORAGE_KEY)).not.toBeNull();
    const spaceV3 = getWorkbenchState().spacesV3ByKey[botKey];
    expect(spaceV3?.activeSessionId).toBe('s_a');
    expect(
      spaceV3?.layoutsBySessionId.s_a &&
        countPanes(spaceV3.layoutsBySessionId.s_a),
    ).toBe(2);

    // Opening a second session s_b starts with its own clean 1-pane layout without inheriting s_a's file tab
    const actions = getWorkbenchActions();
    actions.openSessionTab({
      botId: 'bot_mig',
      sessionId: 's_b',
      title: 'Session B',
    });
    const afterB = getWorkbenchState().spacesV3ByKey[botKey];
    expect(afterB?.activeSessionId).toBe('s_b');
    expect(
      afterB?.layoutsBySessionId.s_b &&
        countPanes(afterB.layoutsBySessionId.s_b),
    ).toBe(1);
    expect(
      afterB?.layoutsBySessionId.s_a &&
        countPanes(afterB.layoutsBySessionId.s_a),
    ).toBe(2);

    // Opening a delegated teammate session via openSessionCompareTab attaches as a first-class session tab
    actions.openSessionCompareTab(
      'bot_mig',
      's_b',
      's_child_1',
      'Inspect auth',
      {
        botId: 'bot_researcher',
        botName: '@Researcher',
        botAvatar: 'preset:researcher',
      },
    );
    const afterCompare = getWorkbenchState().spacesV3ByKey[botKey];
    expect(
      afterCompare?.layoutsBySessionId.s_b &&
        countPanes(afterCompare.layoutsBySessionId.s_b),
    ).toBe(2);
    expect(afterCompare?.tabsById['session:s_child_1']).toMatchObject({
      id: 'session:s_child_1',
      kind: 'session',
      sessionId: 's_child_1',
      botId: 'bot_researcher',
      botName: 'Researcher',
      botAvatar: 'preset:researcher',
    });

    // Re-opening the same teammate session focuses it without creating duplicate tabs
    actions.openSessionCompareTab(
      'bot_mig',
      's_b',
      's_child_1',
      'Inspect auth',
      {
        botId: 'bot_researcher',
        botName: 'Researcher',
      },
    );
    const afterReopen = getWorkbenchState().spacesV3ByKey[botKey];
    const allTabsInSB = afterReopen?.layoutsBySessionId.s_b
      ? listGroups(afterReopen.layoutsBySessionId.s_b).flatMap((g) => g.tabs)
      : [];
    expect(allTabsInSB.filter((id) => id === 'session:s_child_1')).toHaveLength(
      1,
    );
  });

  it('converts persisted delegation_peek tabs to standard session tabs and drops invalid entries on rehydrate', () => {
    const botKey = botSpaceKey('bot_compat');
    const persisted = JSON.stringify({
      version: 3,
      activeSpaceKey: botKey,
      lastBotSpaceKey: botKey,
      inspectorTab: 'home',
      spacesByKey: {
        [botKey]: {
          activeSessionId: 's_parent',
          layoutsBySessionId: {
            s_parent: {
              type: 'split',
              id: 's-1',
              dir: 'row',
              ratio: 0.5,
              a: {
                type: 'group',
                id: 'g-1',
                tabs: ['session:s_parent'],
                active: 'session:s_parent',
              },
              b: {
                type: 'group',
                id: 'g-2',
                tabs: ['delegation:s_parent', 'delegation:broken'],
                active: 'delegation:s_parent',
              },
            },
          },
          tabsById: {
            'session:s_parent': {
              id: 'session:s_parent',
              kind: 'session',
              title: 'Parent',
              botId: 'bot_compat',
              sessionId: 's_parent',
            },
            'delegation:s_parent': {
              id: 'delegation:s_parent',
              kind: 'delegation_peek',
              title: 'Audit API',
              botId: 'bot_be',
              sessionId: 's_parent',
              delegationSessionId: 's_child_ok',
              botName: '@Backend',
              botAvatar: 'preset:backend',
            },
            'delegation:broken': {
              id: 'delegation:broken',
              kind: 'delegation_peek',
              title: 'Broken',
              botId: 'bot_be',
              sessionId: 's_parent',
            },
          },
          focusedGroupIdBySessionId: { s_parent: 'g-2' },
        },
      },
    });
    localStorage.setItem(WORKBENCH_V3_STORAGE_KEY, persisted);

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();

    const restored = getWorkbenchState().spacesV3ByKey[botKey];
    expect(restored?.tabsById['delegation:s_parent']).toBeUndefined();
    expect(restored?.tabsById['delegation:broken']).toBeUndefined();
    expect(restored?.tabsById['session:s_child_ok']).toMatchObject({
      id: 'session:s_child_ok',
      kind: 'session',
      sessionId: 's_child_ok',
      botName: 'Backend',
      botAvatar: 'preset:backend',
    });
    const groups = restored?.layoutsBySessionId.s_parent
      ? listGroups(restored.layoutsBySessionId.s_parent)
      : [];
    expect(groups).toHaveLength(2);
    expect(groups[1]?.tabs).toEqual(['session:s_child_ok']);
  });

  it('prevents duplicate browser, file, terminal, and session entities across split panes in the same session workbench', () => {
    const actions = getWorkbenchActions();
    const botId = 'bot_dedup';
    const sessionId = 's_dedup';
    const botKey = botSpaceKey(botId);

    actions.openSessionTab({ botId, sessionId, title: 'Main' });

    // 1. Open browser entity with URL in right pane
    const browserA = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Auth',
        browserTabId: 'btab_auth_1',
        url: 'https://github.com/login/device',
        sessionId,
      },
      'secondary',
    );
    // Re-opening same URL without browserTabId or from launcher MUST NOT create a duplicate tab in another pane
    const browserB = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Auth',
        url: 'https://github.com/login/device',
        sessionId,
      },
      'primary',
    );
    expect(browserB.id).toBe(browserA.id);

    // Promote launcher in g-1 to same browser URL -> moves/reuses existing tab instead of duplicating across g-1 and g-2
    const launcher = actions.openSessionLauncherTab(botId, sessionId, {
      groupId: 'g-1',
    });
    const promotedBrowser = actions.promoteSessionLauncherTab(
      botId,
      sessionId,
      launcher.id,
      {
        id: 'browser:btab_new_dup',
        kind: 'browser',
        browserTabId: 'btab_new_dup',
        title: 'GitHub Auth',
        url: 'https://github.com/login/device',
        botId,
        sessionId,
      },
      { openInRightSplit: false },
    );
    expect(promotedBrowser.id).toBe(browserA.id);
    const layoutAfterBrowser =
      getWorkbenchState().spacesV3ByKey[botKey]?.layoutsBySessionId[sessionId];
    const allBrowserTabs = layoutAfterBrowser
      ? listGroups(layoutAfterBrowser)
          .flatMap((g) => g.tabs)
          .filter(
            (tid) =>
              getWorkbenchState().spacesV3ByKey[botKey]?.tabsById[tid]?.kind ===
              'browser',
          )
      : [];
    expect(allBrowserTabs).toEqual([browserA.id]);

    // 2. File entity deduplication even when an explorer tab navigated to the same filePath
    const fileTab = actions.openToolTab(
      botId,
      {
        kind: 'file',
        id: 'file:explorer:bot_dedup:s_dedup',
        title: 'lease.go',
        filePath: './server/lease.go',
        sessionId,
      },
      'secondary',
    );
    const sameFileReopened = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'lease.go',
        filePath: 'server/lease.go',
        sessionId,
      },
      'secondary',
    );
    expect(sameFileReopened.id).toBe(fileTab.id);

    // 3. Terminal entity deduplication by terminalId
    const termA = actions.openToolTab(
      botId,
      {
        kind: 'terminal',
        title: 'Agent PTY',
        terminalId: 'term_shared_1',
        sessionId,
      },
      'secondary',
    );
    const termB = actions.openToolTab(
      botId,
      {
        kind: 'terminal',
        id: 'terminal:custom_alias',
        title: 'Agent PTY',
        terminalId: 'term_shared_1',
        sessionId,
      },
      'primary',
    );
    expect(termB.id).toBe(termA.id);
  });

  it('caps persisted tabs per pane at 25 and prunes deleted bots and sessions on cold start', () => {
    const actions = getWorkbenchActions();
    const botKey = botSpaceKey('bot_live');
    for (let i = 1; i <= 30; i += 1) {
      actions.openSessionTab({
        botId: 'bot_live',
        sessionId: `s_${String(i)}`,
        title: `Chat ${String(i)}`,
      });
    }
    actions.openHomeTab('bot_deleted');
    flushWorkbenchSpacesPersist();

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();
    const restoredCount =
      getWorkbenchState().spacesByKey[botKey]?.primary.tabs.length ?? 0;
    expect(restoredCount).toBeLessThanOrEqual(MAX_SPACE_PANE_TABS);

    actions.pruneDeletedEntities({
      validBotIds: new Set(['bot_live']),
      validSessionIds: new Set(['s_30', 's_29']),
    });
    const prunedState = getWorkbenchState();
    expect(prunedState.spacesByKey[botSpaceKey('bot_deleted')]).toBeUndefined();
    expect(
      prunedState.spacesByKey[botKey]?.primary.tabs.map((t) => t.id),
    ).toEqual(['home:bot_live', 'session:s_29', 'session:s_30']);
  });

  it('opens new sessions in primary pane even when secondary tool pane is focused, preserving secondary tools', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_alpha');
    actions.openHomeTab('bot_alpha');
    const termTab = actions.openToolTab(
      'bot_alpha',
      { kind: 'terminal', title: 'zsh' },
      'secondary',
    );
    expect(getWorkbenchState().spacesByKey[key]?.focusedPane).toBe('secondary');

    // Opening a brand-new session without explicit pane must land in primary (left pane tail)
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_new_left',
      title: '排查接口超时',
    });

    const layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.primary.tabs.map((t) => t.id)).toEqual([
      'home:bot_alpha',
      'session:sess_new_left',
    ]);
    expect(layout?.primary.activeTabId).toBe('session:sess_new_left');
    expect(layout?.focusedPane).toBe('primary');
    // Secondary pane terminal must remain completely untouched
    expect(layout?.secondary?.tabs.map((t) => t.id)).toEqual([termTab.id]);
    expect(layout?.secondary?.activeTabId).toBe(termTab.id);

    // If a session already lives in secondary, openSessionTab reuses its existing secondary position
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_in_sec',
      title: '右栏已有会话',
      pane: 'secondary',
    });
    actions.setFocusedPane(key, 'primary');
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_in_sec',
      title: '右栏已有会话',
    });
    const afterReuse = getWorkbenchState().spacesByKey[key];
    expect(afterReuse?.focusedPane).toBe('secondary');
    expect(afterReuse?.secondary?.activeTabId).toBe('session:sess_in_sec');
    expect(
      afterReuse?.primary.tabs.some((t) => t.id === 'session:sess_in_sec'),
    ).toBe(false);
  });

  it('persists and rehydrates forkTab metadata (sourceSessionId, sideSessionId, sourceNodeId) across reload', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_fork');
    actions.openHomeTab('bot_fork');
    actions.openToolTab(
      'bot_fork',
      {
        kind: 'fork',
        id: 'fork:btw_1',
        title: '旁路讨论',
        forkTab: {
          id: 'fork:btw_1',
          kind: 'fork',
          botId: 'bot_fork',
          sourceSessionId: 'sess_main_1',
          sourceSeq: 42,
          sourceNodeId: 'node_42',
          sideSessionId: 'sess_side_1',
          title: '旁路讨论',
          excerpt: '核心上下文摘录',
        },
      },
      'secondary',
    );
    flushWorkbenchSpacesPersist();

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();

    const restoredFork =
      getWorkbenchState().spacesByKey[key]?.secondary?.tabs[0];
    expect(restoredFork?.kind).toBe('fork');
    expect(restoredFork?.forkTab).toEqual({
      id: 'fork:btw_1',
      kind: 'fork',
      botId: 'bot_fork',
      sourceSessionId: 'sess_main_1',
      sourceSeq: 42,
      sourceNodeId: 'node_42',
      sideSessionId: 'sess_side_1',
      title: '旁路讨论',
      excerpt: '核心上下文摘录',
    });
  });

  it('merges forkTab metadata incrementally across reopen directions without clobbering sideSessionId or polluting non-fork tabs', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_fork_merge');
    actions.openHomeTab('bot_fork_merge');

    // Direction 1: initially opened with full metadata including sideSessionId & excerpt
    actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'fork',
        id: 'fork:btw_merge_1',
        title: '初始旁路',
        forkTab: {
          id: 'fork:btw_merge_1',
          kind: 'fork',
          botId: 'bot_fork_merge',
          sourceSessionId: 'sess_main_1',
          sourceSeq: 7,
          sourceNodeId: 'node_7',
          sideSessionId: 'sess_side_existing',
          title: '初始旁路',
          excerpt: '保留的摘录',
        },
      },
      'secondary',
    );

    // Reopen same fork tab with partial payload lacking sideSessionId & excerpt
    actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'fork',
        id: 'fork:btw_merge_1',
        title: '更新后标题',
        forkTab: {
          id: 'fork:btw_merge_1',
          kind: 'fork',
          sourceSessionId: 'sess_main_1',
          title: '更新后标题',
        },
      },
      'secondary',
    );

    const afterPartialReopen = getWorkbenchState().spacesByKey[
      key
    ]?.secondary?.tabs.find((t) => t.id === 'fork:btw_merge_1');
    expect(afterPartialReopen?.forkTab).toEqual({
      id: 'fork:btw_merge_1',
      kind: 'fork',
      botId: 'bot_fork_merge',
      sourceSessionId: 'sess_main_1',
      sourceSeq: 7,
      sourceNodeId: 'node_7',
      sideSessionId: 'sess_side_existing',
      title: '更新后标题',
      excerpt: '保留的摘录',
    });

    // Direction 2: initially opened without sideSessionId, later enriched with sideSessionId
    actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'fork',
        id: 'fork:btw_merge_2',
        title: '待落盘旁路',
        forkTab: {
          id: 'fork:btw_merge_2',
          kind: 'fork',
          sourceSessionId: 'sess_main_2',
          sourceSeq: 12,
          sourceNodeId: 'node_12',
          excerpt: '首轮摘录',
        },
      },
      'secondary',
    );
    actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'fork',
        id: 'fork:btw_merge_2',
        forkTab: {
          id: 'fork:btw_merge_2',
          kind: 'fork',
          sideSessionId: 'sess_side_created',
        },
      },
      'secondary',
    );

    const afterEnrich = getWorkbenchState().spacesByKey[
      key
    ]?.secondary?.tabs.find((t) => t.id === 'fork:btw_merge_2');
    expect(afterEnrich?.forkTab).toEqual({
      id: 'fork:btw_merge_2',
      kind: 'fork',
      sourceSessionId: 'sess_main_2',
      sourceSeq: 12,
      sourceNodeId: 'node_12',
      sideSessionId: 'sess_side_created',
      excerpt: '首轮摘录',
    });

    // Non-fork tool tabs must never accept or merge forkTab payloads
    const fileTab = actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'file',
        filePath: 'README.md',
        forkTab: {
          id: 'fork:stray',
          kind: 'fork',
          sideSessionId: 'sess_stray',
        },
      },
      'secondary',
    );
    expect(fileTab.forkTab).toBeUndefined();
    const reopenedFileTab = actions.openToolTab(
      'bot_fork_merge',
      {
        kind: 'file',
        filePath: 'README.md',
        forkTab: {
          id: 'fork:stray',
          kind: 'fork',
          sideSessionId: 'sess_stray_2',
        },
      },
      'secondary',
    );
    expect(reopenedFileTab.forkTab).toBeUndefined();
  });

  it('strictly sanitizes corrupted or polluted localStorage forkTab payloads on rehydrate', () => {
    const key = botSpaceKey('bot_dirty_fork');
    const snapshot = sanitizeWorkbenchSpacesSnapshot({
      version: 2,
      activeSpaceKey: key,
      lastBotSpaceKey: key,
      inspectorTab: 'home',
      spacesByKey: {
        [key]: {
          primary: {
            tabs: [
              {
                id: 'home:bot_dirty_fork',
                kind: 'home',
                botId: 'bot_dirty_fork',
                title: 'Home',
                pinned: true,
              },
              {
                id: 'file:README.md',
                kind: 'file',
                filePath: 'README.md',
                title: 'README.md',
                forkTab: {
                  id: 'fork:should_drop_on_file',
                  kind: 'fork',
                  sideSessionId: 'sess_bad',
                },
              },
            ],
            activeTabId: 'home:bot_dirty_fork',
          },
          secondary: {
            tabs: [
              {
                id: 'fork:polluted',
                kind: 'fork',
                title: '被污染的旁路',
                forkTab: {
                  id: '  fork:polluted  ',
                  kind: 'fork',
                  botId: 'bot_dirty_fork',
                  sourceSessionId: 'sess_src',
                  sourceSeq: Number.POSITIVE_INFINITY,
                  sourceNodeId: 'node_1',
                  sideSessionId: 'sess_side',
                  file: '/etc/passwd',
                  pr: '999',
                  unknownKey: 'injected',
                },
              },
              {
                id: 'fork:blank_id',
                kind: 'fork',
                title: '空 ID',
                forkTab: {
                  id: '   ',
                  kind: 'fork',
                  sideSessionId: 'sess_drop_1',
                },
              },
              {
                id: 'fork:wrong_kind',
                kind: 'fork',
                title: '错误类型',
                forkTab: {
                  id: 'code:1',
                  kind: 'code',
                  file: 'src/app.ts',
                },
              },
              {
                id: 'fork:nan_seq',
                kind: 'fork',
                title: '非有限序号',
                forkTab: {
                  id: 'fork:nan_seq',
                  kind: 'fork',
                  sourceSeq: Number.NaN,
                  sideSessionId: 'sess_nan_ok',
                },
              },
            ],
            activeTabId: 'fork:polluted',
          },
          splitRatio: 0.5,
          focusedPane: 'secondary',
        },
      },
    });

    const layout = snapshot.spacesByKey[key];
    // Non-fork tab strips forkTab
    const fileTab = layout?.primary.tabs.find((t) => t.id === 'file:README.md');
    expect(fileTab?.forkTab).toBeUndefined();

    // Polluted fork tab retains only whitelisted fork fields, drops file/pr/unknownKey and non-finite sourceSeq
    const polluted = layout?.secondary?.tabs.find(
      (t) => t.id === 'fork:polluted',
    );
    expect(polluted?.forkTab).toEqual({
      id: 'fork:polluted',
      kind: 'fork',
      botId: 'bot_dirty_fork',
      sourceSessionId: 'sess_src',
      sourceNodeId: 'node_1',
      sideSessionId: 'sess_side',
    });
    expect(
      'file' in (polluted?.forkTab ?? {}) || 'pr' in (polluted?.forkTab ?? {}),
    ).toBe(false);

    // Blank id and wrong kind drop forkTab completely
    expect(
      layout?.secondary?.tabs.find((t) => t.id === 'fork:blank_id')?.forkTab,
    ).toBeUndefined();
    expect(
      layout?.secondary?.tabs.find((t) => t.id === 'fork:wrong_kind')?.forkTab,
    ).toBeUndefined();

    // NaN sourceSeq is dropped while valid sideSessionId is kept
    expect(
      layout?.secondary?.tabs.find((t) => t.id === 'fork:nan_seq')?.forkTab,
    ).toEqual({
      id: 'fork:nan_seq',
      kind: 'fork',
      sideSessionId: 'sess_nan_ok',
    });
  });

  it('recycles terminal and browser keep-alive resources via disposer when pruning deleted sessions or bots, and guards blank filePath IDs', () => {
    const actions = getWorkbenchActions();
    const disposedCalls: Array<{
      reason: string;
      ids: string[];
    }> = [];
    const unsubscribe = registerWorkbenchTabDisposer((tabs, reason) => {
      disposedCalls.push({
        reason,
        ids: tabs.map((t) => t.id),
      });
    });

    try {
      actions.openSessionTab({
        botId: 'bot_keep',
        sessionId: 'sess_keep',
        title: 'Keep',
      });
      actions.openSessionTab({
        botId: 'bot_keep',
        sessionId: 'sess_gone',
        title: 'Gone',
      });
      const goneTerm = actions.openToolTab(
        'bot_keep',
        {
          kind: 'terminal',
          title: 'Gone term',
          terminalId: 'term_gone_1',
          sessionId: 'sess_gone',
        },
        'secondary',
      );
      const goneBrowser = actions.openToolTab(
        'bot_keep',
        {
          kind: 'browser',
          title: 'Gone browser',
          browserTabId: 'btab_gone_1',
          sessionId: 'sess_gone',
        },
        'secondary',
      );
      const blankFileTab = actions.openToolTab(
        'bot_keep',
        {
          kind: 'file',
          title: 'Code',
          filePath: '',
          sessionId: 'sess_keep',
        },
        'secondary',
      );
      // Empty filePath MUST never produce an invalid `file:` ID
      expect(blankFileTab.id).not.toBe('file:');
      expect(blankFileTab.id.startsWith('file:explorer:')).toBe(true);

      actions.pruneDeletedEntities({
        validBotIds: new Set(['bot_keep']),
        validSessionIds: new Set(['sess_keep']),
      });

      const pruneEvent = disposedCalls.find((c) => c.reason === 'prune');
      expect(pruneEvent).toBeDefined();
      expect(pruneEvent?.ids).toContain(goneTerm.id);
      expect(pruneEvent?.ids).toContain(goneBrowser.id);
      expect(pruneEvent?.ids).not.toContain(blankFileTab.id);
    } finally {
      unsubscribe();
    }
  });

  it('reorders tabs within a session layout group via reorderTabInGroup and keeps compat secondary tabs aligned', () => {
    const actions = getWorkbenchActions();
    const botId = 'bot_reorder_group';
    const sessionId = 'sess_reorder_group';
    const key = botSpaceKey(botId);

    actions.openSessionTab({
      botId,
      sessionId,
      title: 'Main Session',
    });
    const fileTab = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'a.ts',
        filePath: 'a.ts',
        sessionId,
      },
      'secondary',
    );
    const termTab = actions.openToolTab(
      botId,
      {
        kind: 'terminal',
        title: 'Terminal',
        terminalId: 'term_reorder_1',
        sessionId,
      },
      'secondary',
    );
    const browserTab = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'Preview',
        browserTabId: 'btab_reorder_1',
        url: 'http://127.0.0.1:5173',
        sessionId,
      },
      'secondary',
    );

    const beforeLayout =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(beforeLayout?.type).toBe('split');
    const rightGroupId =
      beforeLayout?.type === 'split' && beforeLayout.b.type === 'group'
        ? beforeLayout.b.id
        : 'g-2';

    actions.reorderTabInGroup(key, sessionId, rightGroupId, browserTab.id, 0);

    const afterLayout =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(
      afterLayout?.type === 'split' && afterLayout.b.type === 'group'
        ? afterLayout.b.tabs
        : [],
    ).toEqual([browserTab.id, fileTab.id, termTab.id]);

    expect(
      getWorkbenchState().spacesByKey[key]?.secondary?.tabs.map((t) => t.id),
    ).toEqual([browserTab.id, fileTab.id, termTab.id]);
  });

  it('opens idempotent per-group launcher tabs, promotes them in-place or right-split, and never persists transient launchers', () => {
    const actions = getWorkbenchActions();
    const botId = 'bot_launcher_flow';
    const sessionId = 'sess_launcher_main';
    const key = botSpaceKey(botId);

    actions.openSessionTab({
      botId,
      sessionId,
      title: 'Main Chat',
    });

    // 1. Opening launcher on single-pane session appends transient launcher tab and increments focus pulse
    const seqBefore = getWorkbenchState().launcherFocusSeq;
    const launcher1 = actions.openSessionLauncherTab(botId, sessionId);
    expect(launcher1.kind).toBe('launcher');
    expect(getWorkbenchState().launcherFocusSeq).toBe(seqBefore + 1);

    // 2. Idempotent repeat call returns the exact same launcher tab without stacking duplicates
    const launcherRepeat = actions.openSessionLauncherTab(botId, sessionId);
    expect(launcherRepeat.id).toBe(launcher1.id);
    expect(getWorkbenchState().launcherFocusSeq).toBe(seqBefore + 2);
    const singleLayout =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(singleLayout?.type === 'group' ? singleLayout.tabs : []).toEqual([
      `session:${sessionId}`,
      launcher1.id,
    ]);

    // 3. Transient launcher tabs are stripped on persistence
    flushWorkbenchSpacesPersist();
    const persistedRaw = localStorage.getItem(WORKBENCH_V3_STORAGE_KEY) ?? '';
    expect(persistedRaw).not.toContain(launcher1.id);

    // 4. Promote launcher in-place -> replaces launcher tab with terminal, zero launcher residue
    const promotedTerm = actions.promoteSessionLauncherTab(
      botId,
      sessionId,
      launcher1.id,
      {
        id: 'terminal:term_promoted_1',
        kind: 'terminal',
        title: 'Terminal',
        terminalId: 'term_promoted_1',
        sessionId,
      },
      { openInRightSplit: false },
    );
    expect(promotedTerm.kind).toBe('terminal');
    const afterInPlace =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(afterInPlace?.type === 'group' ? afterInPlace.tabs : []).toEqual([
      `session:${sessionId}`,
      promotedTerm.id,
    ]);
    expect(
      getWorkbenchState().spacesV3ByKey[key]?.tabsById[launcher1.id],
    ).toBeUndefined();

    // 5. Open launcher again & promote with openInRightSplit=true -> splits right and destroys launcher
    const launcher2 = actions.openSessionLauncherTab(botId, sessionId);
    const promotedBrowser = actions.promoteSessionLauncherTab(
      botId,
      sessionId,
      launcher2.id,
      {
        id: 'browser:btab_promoted_1',
        kind: 'browser',
        title: 'Preview',
        browserTabId: 'btab_promoted_1',
        url: 'http://localhost:5173',
        sessionId,
      },
      { openInRightSplit: true },
    );
    expect(promotedBrowser.kind).toBe('browser');
    const afterSplit =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(afterSplit && countPanes(afterSplit)).toBe(2);
    expect(
      getWorkbenchState().spacesV3ByKey[key]?.tabsById[launcher2.id],
    ).toBeUndefined();

    // 6. Opening launcher with explicit target group opens inside that pane (focused or targeted)
    const rightGroupId =
      afterSplit?.type === 'split' && afterSplit.b.type === 'group'
        ? afterSplit.b.id
        : 'g-2';
    const rightLauncher = actions.openSessionLauncherTab(botId, sessionId, {
      groupId: rightGroupId,
    });
    expect(rightLauncher.kind).toBe('launcher');
    const focusedGroup =
      getWorkbenchState().spacesV3ByKey[key]?.focusedGroupIdBySessionId[
        sessionId
      ];
    expect(focusedGroup).toBe(rightGroupId);
  });

  it('allocates globally unique launcher tabIds after dragging a launcher across split panes', () => {
    const actions = getWorkbenchActions();
    const botId = 'bot_launcher_drag';
    const sessionId = 'sess_launcher_drag';
    const key = botSpaceKey(botId);

    actions.openSessionTab({
      botId,
      sessionId,
      title: 'Main Chat',
    });
    actions.openToolTab(
      botId,
      {
        kind: 'file',
        filePath: 'src/app.ts',
        title: 'app.ts',
        sessionId,
      },
      'secondary',
    );

    // 1. Open launcher inside g-1 -> receives launcher:g-1
    const firstLauncher = actions.openSessionLauncherTab(botId, sessionId, {
      groupId: 'g-1',
    });
    expect(firstLauncher.id).toBe('launcher:g-1');

    // 2. Drag launcher:g-1 from g-1 into g-2 center
    const layoutBeforeDrag =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(layoutBeforeDrag).toBeDefined();
    if (!layoutBeforeDrag) return;
    const draggedLayout = moveTab(
      layoutBeforeDrag,
      firstLauncher.id,
      'g-2',
      'center',
      { width: 1400, height: 800 },
    );
    actions.setSessionLayout(key, sessionId, draggedLayout);

    // 3. Click + on g-1 again -> must allocate a globally unique ID instead of colliding with launcher:g-1 in g-2
    const secondLauncher = actions.openSessionLauncherTab(botId, sessionId, {
      groupId: 'g-1',
    });
    expect(secondLauncher.id).not.toBe(firstLauncher.id);
    expect(secondLauncher.id).toBe('launcher:g-1:2');

    const finalLayout =
      getWorkbenchState().spacesV3ByKey[key]?.layoutsBySessionId[sessionId];
    expect(finalLayout).toBeDefined();
    if (!finalLayout) return;
    const groups = listGroups(finalLayout);
    const allTabs = groups.flatMap((g) => g.tabs);
    expect(new Set(allTabs).size).toBe(allTabs.length);
    expect(groups.find((g) => g.id === 'g-1')?.tabs).toContain(
      secondLauncher.id,
    );
    expect(groups.find((g) => g.id === 'g-2')?.tabs).toContain(
      firstLauncher.id,
    );

    // 4. Subsequent + on g-1 stays idempotent and returns launcher:g-1:2
    const repeatOnG1 = actions.openSessionLauncherTab(botId, sessionId, {
      groupId: 'g-1',
    });
    expect(repeatOnG1.id).toBe(secondLauncher.id);
  });

  it('stores structured scroll snapshots with atBottom semantics and reads plain numeric entries compatibly', () => {
    const actions = getWorkbenchActions();

    actions.setScroll('sess-bottom', { top: 1800, atBottom: true });
    actions.setScroll('sess-mid', { top: 640, atBottom: false });
    actions.setScroll('sess-num', 420);

    const { scroll } = getWorkbenchState();
    expect(scroll['sess-bottom']).toEqual({ top: 1800, atBottom: true });
    expect(scroll['sess-mid']).toEqual({ top: 640, atBottom: false });
    expect(scroll['sess-num']).toEqual({ top: 420, atBottom: false });

    expect(readSessionScrollSnapshot(scroll['sess-bottom'])).toEqual({
      top: 1800,
      atBottom: true,
    });
    expect(readSessionScrollSnapshot(310)).toEqual({
      top: 310,
      atBottom: false,
    });
    expect(readSessionScrollSnapshot(Number.NaN)).toBeNull();
    expect(readSessionScrollSnapshot(undefined)).toBeNull();
  });

  it('isolates entity deduplication and reuseOrigin per session within the same bot space without hijacking or disposing another session tabs', () => {
    const actions = getWorkbenchActions();
    const botId = 'bot_cross_session_isolation';
    const key = botSpaceKey(botId);

    actions.openSessionTab({
      botId,
      sessionId: 'sess_a',
      title: 'Session A',
    });
    actions.openSessionTab({
      botId,
      sessionId: 'sess_b',
      title: 'Session B',
    });
    actions.openSessionTab({
      botId,
      sessionId: 'sess_c',
      title: 'Session C',
    });

    // Session A opens a browser tab and a file tab
    const browserA = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Device',
        url: 'https://github.com/login/device',
        sessionId: 'sess_a',
      },
      'secondary',
    );
    const fileA = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'app.ts',
        filePath: 'src/app.ts',
        sessionId: 'sess_a',
      },
      'secondary',
    );

    // Session B opens the same URL and same file path: must get distinct tab IDs and browserTabIds
    const browserB = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Device',
        url: 'https://github.com/login/device',
        sessionId: 'sess_b',
      },
      'secondary',
    );
    expect(browserB.id).not.toBe(browserA.id);
    expect(browserB.browserTabId).not.toBe(browserA.browserTabId);

    // In-session reuseOrigin inside Session B reuses browserB only, leaving browserA intact
    const browserBReused = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Settings',
        url: 'https://github.com/settings',
        reuseOrigin: true,
        sessionId: 'sess_b',
      },
      'secondary',
    );
    expect(browserBReused.id).toBe(browserB.id);
    expect(browserBReused.browserTabId).toBe(browserB.browserTabId);
    expect(
      getWorkbenchState().spacesV3ByKey[key]?.tabsById[browserA.id]?.url,
    ).toBe('https://github.com/login/device');

    // Session C opens a same-origin URL with reuseOrigin: true and must NOT hijack browserA or browserB
    const browserC = actions.openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'GitHub Pulls',
        url: 'https://github.com/pulls',
        reuseOrigin: true,
        sessionId: 'sess_c',
      },
      'secondary',
    );
    expect(browserC.id).not.toBe(browserA.id);
    expect(browserC.id).not.toBe(browserB.id);
    expect(browserC.browserTabId).not.toBe(browserA.browserTabId);
    expect(browserC.browserTabId).not.toBe(browserB.browserTabId);

    // Session B opens the same file path: gets an isolated tab ID and deduplicates inside Session B only
    const fileB = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'app.ts',
        filePath: 'src/app.ts',
        sessionId: 'sess_b',
      },
      'secondary',
    );
    expect(fileB.id).not.toBe(fileA.id);

    const fileBDedup = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'app.ts',
        filePath: 'src/app.ts',
        sessionId: 'sess_b',
      },
      'secondary',
    );
    expect(fileBDedup.id).toBe(fileB.id);

    const fileADedup = actions.openToolTab(
      botId,
      {
        kind: 'file',
        title: 'app.ts',
        filePath: 'src/app.ts',
        sessionId: 'sess_a',
      },
      'secondary',
    );
    expect(fileADedup.id).toBe(fileA.id);

    // Closing Session B's tabs must NEVER remove or dispose Session A's browser or file tabs
    const disposedIds: string[] = [];
    const unregister = registerWorkbenchTabDisposer((tabs) => {
      for (const tab of tabs) {
        disposedIds.push(tab.id);
      }
    });
    try {
      actions.closeSpaceTab(key, 'secondary', browserB.id);
      actions.closeSpaceTab(key, 'secondary', fileB.id);
    } finally {
      unregister();
    }

    expect(disposedIds).toContain(browserB.id);
    expect(disposedIds).toContain(fileB.id);
    expect(disposedIds).not.toContain(browserA.id);
    expect(disposedIds).not.toContain(fileA.id);

    const spaceAfterClose = getWorkbenchState().spacesV3ByKey[key];
    expect(spaceAfterClose?.tabsById[browserA.id]?.browserTabId).toBe(
      browserA.browserTabId,
    );
    expect(spaceAfterClose?.tabsById[fileA.id]?.filePath).toBe('src/app.ts');
    const sessALayout = spaceAfterClose?.layoutsBySessionId['sess_a'];
    const sessATabs = sessALayout
      ? listGroups(sessALayout).flatMap((g) => g.tabs)
      : [];
    expect(sessATabs).toContain(browserA.id);
    expect(sessATabs).toContain(fileA.id);
  });
});
