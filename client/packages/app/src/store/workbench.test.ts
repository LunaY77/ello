import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from 'vitest';

import {
  botSpaceKey,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  MAX_SPACE_PANE_TABS,
  readSessionScrollSnapshot,
  registerWorkbenchTabDisposer,
  rehydrateWorkbenchSpaces,
  resetWorkbenchState,
  sanitizeWorkbenchSpacesSnapshot,
  selectActiveSessionLayout,
  selectFocusedGroupAndTab,
  selectOpenSessionIds,
  selectSecondarySessionIds,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
  SPACES_PERSIST_DEBOUNCE_MS,
  WORKBENCH_SPACES_STORAGE_KEY,
} from './workbench';
import { countPanes, listGroups, moveTab } from './workbench-layout';

import { installMemoryStorage } from '@/testing/memory-storage';

const storageHarness = installMemoryStorage();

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
  it('enforces Home dedup, pinned immutability, and per-session layout creation', () => {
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
      title: 'Update API',
    });
    actions.openSessionTab({
      botId: 'bot_alpha',
      sessionId: 'sess_side_2',
      title: 'Fix CSS',
    });

    const space = getWorkbenchState().spacesByKey[key];
    expect(space?.tabsById['home:bot_alpha']?.pinned).toBe(true);
    expect(Object.keys(space?.layoutsBySessionId ?? {})).toEqual([
      'home:bot_alpha',
      'sess_side_1',
      'sess_side_2',
    ]);
    expect(Array.from(selectOpenSessionIds(space))).toEqual([
      'sess_side_1',
      'sess_side_2',
    ]);

    // Pinned Home cannot be closed
    const closed = actions.closeSpaceTab(key, 'home:bot_alpha');
    expect(closed).toBeNull();
    expect(
      getWorkbenchState().spacesByKey[key]?.tabsById['home:bot_alpha'],
    ).toBeDefined();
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
      selectSpaceTabsByKind(
        state.spacesByKey[botSpaceKey('bot_a')],
        'terminal',
      ),
    ).toHaveLength(1);
    expect(
      selectSpaceTabsByKind(state.spacesByKey[botSpaceKey('bot_b')], 'browser'),
    ).toHaveLength(1);
    expect(
      selectSpaceTabsByKind(state.spacesByKey[botSpaceKey('bot_a')], 'browser'),
    ).toHaveLength(0);
  });

  it('drops non-bot persisted group:* spaces cleanly on cold rehydrate', () => {
    localStorage.setItem(
      WORKBENCH_SPACES_STORAGE_KEY,
      JSON.stringify({
        version: 3,
        activeSpaceKey: 'group:grp_removed',
        lastBotSpaceKey: botSpaceKey('bot_live'),
        spacesByKey: {
          'group:grp_removed': {
            activeSessionId: 'group:grp_removed',
            layoutsBySessionId: {
              'group:grp_removed': {
                type: 'group',
                id: 'g-1',
                tabs: ['group:grp_removed'],
                active: 'group:grp_removed',
              },
            },
            tabsById: {
              'group:grp_removed': {
                id: 'group:grp_removed',
                kind: 'group',
                title: 'Old',
              },
            },
            focusedGroupIdBySessionId: { 'group:grp_removed': 'g-1' },
          },
          [botSpaceKey('bot_live')]: {
            activeSessionId: 'home:bot_live',
            layoutsBySessionId: {
              'home:bot_live': {
                type: 'group',
                id: 'g-1',
                tabs: ['home:bot_live'],
                active: 'home:bot_live',
              },
            },
            tabsById: {
              'home:bot_live': {
                id: 'home:bot_live',
                kind: 'home',
                botId: 'bot_live',
                title: 'Home',
                pinned: true,
              },
            },
            focusedGroupIdBySessionId: { 'home:bot_live': 'g-1' },
          },
        },
      }),
    );
    resetWorkbenchState();
    rehydrateWorkbenchSpaces();
    const state = getWorkbenchState();
    expect(Object.keys(state.spacesByKey)).not.toContain('group:grp_removed');
    expect(state.spacesByKey[botSpaceKey('bot_live')]).toBeDefined();
    expect(state.activeSpaceKey).toBeNull();
    expect(state.lastBotSpaceKey).toBe(botSpaceKey('bot_live'));
  });

  it('promotes draft tabs in-place on first message and strips unsent drafts on persist', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_draft');
    actions.openHomeTab('bot_draft');
    const draft1 = actions.openDraftTab('bot_draft', '新子会话');
    const draft2 = actions.openDraftTab('bot_draft', '未发草稿');

    expect(draft1.kind).toBe('draft');
    const promoted = actions.promoteDraftTab('bot_draft', draft1.id, {
      sessionId: 'sess_real_99',
      title: '排查内存泄漏',
    });
    expect(promoted?.id).toBe('session:sess_real_99');
    expect(promoted?.kind).toBe('session');

    const spaceBeforeSave = getWorkbenchState().spacesByKey[key];
    expect(Object.keys(spaceBeforeSave?.layoutsBySessionId ?? {})).toEqual([
      'home:bot_draft',
      'sess_real_99',
      draft2.id,
    ]);

    // Debounced persist fires after 200ms into workbench storage and strips unsent draft2
    expect(localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY)).toBeNull();
    vi.advanceTimersByTime(SPACES_PERSIST_DEBOUNCE_MS);
    const raw = localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY);
    expect(raw).not.toBeNull();
    expect(raw).not.toContain(draft2.id);

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();
    const restoredSpace = getWorkbenchState().spacesByKey[key];
    expect(Object.keys(restoredSpace?.layoutsBySessionId ?? {})).toEqual([
      'home:bot_draft',
      'sess_real_99',
    ]);
  });

  it('handles split toggle collapse/re-split and auto-collapse when closing all side tabs', () => {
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

    const layoutBeforeCollapse = selectActiveSessionLayout(
      getWorkbenchState().spacesByKey[key],
    );
    expect(layoutBeforeCollapse && countPanes(layoutBeforeCollapse)).toBe(2);
    expect(
      selectSpaceAllTabs(getWorkbenchState().spacesByKey[key]).some(
        (t) => t.id === fileTab.id,
      ),
    ).toBe(true);

    // Toggle split collapses 2-pane back into 1 pane while preserving all open tool tabs
    actions.toggleSplit(key);
    const collapsedLayout = selectActiveSessionLayout(
      getWorkbenchState().spacesByKey[key],
    );
    expect(collapsedLayout && countPanes(collapsedLayout)).toBe(1);
    expect(
      selectSpaceAllTabs(getWorkbenchState().spacesByKey[key]).map((t) => t.id),
    ).toEqual(['home:bot_split', termTab.id, fileTab.id]);

    // Toggle split again re-opens secondary pane with active non-pinned tab
    actions.toggleSplit(key);
    const resplitLayout = selectActiveSessionLayout(
      getWorkbenchState().spacesByKey[key],
    );
    expect(resplitLayout && countPanes(resplitLayout)).toBe(2);
    expect(
      selectFocusedGroupAndTab(getWorkbenchState().spacesByKey[key])?.tab?.id,
    ).toBe(fileTab.id);

    // Closing all non-pinned tabs collapses back to single pane focused on Home
    actions.closeSpaceTab(key, fileTab.id);
    actions.closeSpaceTab(key, termTab.id);
    const afterCloseLayout = selectActiveSessionLayout(
      getWorkbenchState().spacesByKey[key],
    );
    expect(afterCloseLayout && countPanes(afterCloseLayout)).toBe(1);
    expect(
      selectFocusedGroupAndTab(getWorkbenchState().spacesByKey[key])?.tab?.id,
    ).toBe('home:bot_split');
  });

  it('isolates per-session layouts and keeps openSessionCompareTab consistent in the single tree', () => {
    const actions = getWorkbenchActions();
    const botKey = botSpaceKey('bot_iso');

    actions.openSessionTab({
      botId: 'bot_iso',
      sessionId: 's_a',
      title: 'Session A',
    });
    actions.openToolTab(
      'bot_iso',
      {
        kind: 'file',
        filePath: 'README.md',
        title: 'README.md',
        sessionId: 's_a',
      },
      'secondary',
    );
    expect(
      getWorkbenchState().spacesByKey[botKey]?.layoutsBySessionId.s_a?.type,
    ).toBe('split');

    // Opening a second session s_b starts with its own clean 1-pane layout without inheriting s_a's file tab
    actions.openSessionTab({
      botId: 'bot_iso',
      sessionId: 's_b',
      title: 'Session B',
    });
    const afterB = getWorkbenchState().spacesByKey[botKey];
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
      'bot_iso',
      's_b',
      's_child_1',
      'Inspect auth',
      {
        botId: 'bot_researcher',
        botName: '@Researcher',
        botAvatar: 'preset:researcher',
      },
    );
    const afterCompare = getWorkbenchState().spacesByKey[botKey];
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
    expect(selectFocusedGroupAndTab(afterCompare)?.tab?.id).toBe(
      'session:s_child_1',
    );
    expect(Array.from(selectSecondarySessionIds(afterCompare))).toContain(
      's_child_1',
    );

    // Re-opening the same teammate session focuses it without creating duplicate tabs
    actions.openSessionCompareTab(
      'bot_iso',
      's_b',
      's_child_1',
      'Inspect auth',
      {
        botId: 'bot_researcher',
        botName: 'Researcher',
      },
    );
    const afterReopen = getWorkbenchState().spacesByKey[botKey];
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
    localStorage.setItem(WORKBENCH_SPACES_STORAGE_KEY, persisted);

    resetWorkbenchState();
    rehydrateWorkbenchSpaces();

    const restored = getWorkbenchState().spacesByKey[botKey];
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
      getWorkbenchState().spacesByKey[botKey]?.layoutsBySessionId[sessionId];
    const allBrowserTabs = layoutAfterBrowser
      ? listGroups(layoutAfterBrowser)
          .flatMap((g) => g.tabs)
          .filter(
            (tid) =>
              getWorkbenchState().spacesByKey[botKey]?.tabsById[tid]?.kind ===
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

  it('caps persisted sessions at 25, prunes deleted bots and sessions, and cleans up via removeSession', () => {
    const actions = getWorkbenchActions();
    const botKey = botSpaceKey('bot_live');
    actions.openHomeTab('bot_live');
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
    const restoredSessionCount = Object.keys(
      getWorkbenchState().spacesByKey[botKey]?.layoutsBySessionId ?? {},
    ).length;
    expect(restoredSessionCount).toBeLessThanOrEqual(MAX_SPACE_PANE_TABS);

    actions.pruneDeletedEntities({
      validBotIds: new Set(['bot_live']),
      validSessionIds: new Set(['s_30', 's_29']),
    });
    const prunedState = getWorkbenchState();
    expect(prunedState.spacesByKey[botSpaceKey('bot_deleted')]).toBeUndefined();
    expect(
      Object.keys(prunedState.spacesByKey[botKey]?.layoutsBySessionId ?? {}),
    ).toEqual(['s_29', 's_30']);

    const removed = actions.removeSession('bot_live', 's_29');
    expect(removed.some((tab) => tab.sessionId === 's_29')).toBe(true);
    expect(
      Object.keys(
        getWorkbenchState().spacesByKey[botKey]?.layoutsBySessionId ?? {},
      ),
    ).toEqual(['s_30']);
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

    const restoredFork = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[key],
      'fork',
    )[0];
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

    const afterPartialReopen =
      getWorkbenchState().spacesByKey[key]?.tabsById['fork:btw_merge_1'];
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

    const afterEnrich =
      getWorkbenchState().spacesByKey[key]?.tabsById['fork:btw_merge_2'];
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
      version: 3,
      activeSpaceKey: key,
      lastBotSpaceKey: key,
      spacesByKey: {
        [key]: {
          activeSessionId: 'home:bot_dirty_fork',
          layoutsBySessionId: {
            'home:bot_dirty_fork': {
              type: 'split',
              id: 's-1',
              dir: 'row',
              ratio: 0.5,
              a: {
                type: 'group',
                id: 'g-1',
                tabs: ['home:bot_dirty_fork', 'file:README.md'],
                active: 'home:bot_dirty_fork',
              },
              b: {
                type: 'group',
                id: 'g-2',
                tabs: [
                  'fork:polluted',
                  'fork:blank_id',
                  'fork:wrong_kind',
                  'fork:nan_seq',
                ],
                active: 'fork:polluted',
              },
            },
          },
          tabsById: {
            'home:bot_dirty_fork': {
              id: 'home:bot_dirty_fork',
              kind: 'home',
              botId: 'bot_dirty_fork',
              title: 'Home',
              pinned: true,
            },
            'file:README.md': {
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
            'fork:polluted': {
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
            'fork:blank_id': {
              id: 'fork:blank_id',
              kind: 'fork',
              title: '空 ID',
              forkTab: {
                id: '   ',
                kind: 'fork',
                sideSessionId: 'sess_drop_1',
              },
            },
            'fork:wrong_kind': {
              id: 'fork:wrong_kind',
              kind: 'fork',
              title: '错误类型',
              forkTab: {
                id: 'code:1',
                kind: 'code',
                file: 'src/app.ts',
              },
            },
            'fork:nan_seq': {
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
          },
          focusedGroupIdBySessionId: { 'home:bot_dirty_fork': 'g-2' },
        },
      },
    });

    const space = snapshot.spacesByKey[key];
    // Non-fork tab strips forkTab
    expect(space?.tabsById['file:README.md']?.forkTab).toBeUndefined();

    // Polluted fork tab retains only whitelisted fork fields, drops file/pr/unknownKey and non-finite sourceSeq
    const polluted = space?.tabsById['fork:polluted'];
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
    expect(space?.tabsById['fork:blank_id']?.forkTab).toBeUndefined();
    expect(space?.tabsById['fork:wrong_kind']?.forkTab).toBeUndefined();

    // NaN sourceSeq is dropped while valid sideSessionId is kept
    expect(space?.tabsById['fork:nan_seq']?.forkTab).toEqual({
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

  it('reorders tabs within a session layout group via reorderTabInGroup', () => {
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
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
    expect(beforeLayout?.type).toBe('split');
    const rightGroupId =
      beforeLayout?.type === 'split' && beforeLayout.b.type === 'group'
        ? beforeLayout.b.id
        : 'g-2';

    actions.reorderTabInGroup(key, sessionId, rightGroupId, browserTab.id, 0);

    const afterLayout =
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
    expect(
      afterLayout?.type === 'split' && afterLayout.b.type === 'group'
        ? afterLayout.b.tabs
        : [],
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
    expect(
      selectFocusedGroupAndTab(getWorkbenchState().spacesByKey[key])?.tab?.id,
    ).toBe(launcher1.id);

    // 2. Idempotent repeat call returns the exact same launcher tab without stacking duplicates
    const launcherRepeat = actions.openSessionLauncherTab(botId, sessionId);
    expect(launcherRepeat.id).toBe(launcher1.id);
    expect(getWorkbenchState().launcherFocusSeq).toBe(seqBefore + 2);
    const singleLayout =
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
    expect(singleLayout?.type === 'group' ? singleLayout.tabs : []).toEqual([
      `session:${sessionId}`,
      launcher1.id,
    ]);

    // 3. Transient launcher tabs are stripped on persistence
    flushWorkbenchSpacesPersist();
    const persistedRaw =
      localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY) ?? '';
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
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
    expect(afterInPlace?.type === 'group' ? afterInPlace.tabs : []).toEqual([
      `session:${sessionId}`,
      promotedTerm.id,
    ]);
    expect(
      getWorkbenchState().spacesByKey[key]?.tabsById[launcher1.id],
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
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
    expect(afterSplit && countPanes(afterSplit)).toBe(2);
    expect(
      getWorkbenchState().spacesByKey[key]?.tabsById[launcher2.id],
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
      getWorkbenchState().spacesByKey[key]?.focusedGroupIdBySessionId[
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
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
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
      getWorkbenchState().spacesByKey[key]?.layoutsBySessionId[sessionId];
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
      getWorkbenchState().spacesByKey[key]?.tabsById[browserA.id]?.url,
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
      actions.closeSpaceTab(key, browserB.id);
      actions.closeSpaceTab(key, fileB.id);
    } finally {
      unregister();
    }

    expect(disposedIds).toContain(browserB.id);
    expect(disposedIds).toContain(fileB.id);
    expect(disposedIds).not.toContain(browserA.id);
    expect(disposedIds).not.toContain(fileA.id);

    const spaceAfterClose = getWorkbenchState().spacesByKey[key];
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

  it('disposes terminal/browser resources with reason=prune on removeSession and strips dangling compare session tabs across spaces', () => {
    const actions = getWorkbenchActions();
    const disposedEvents: Array<{ reason: string; ids: string[] }> = [];
    const unsubscribe = registerWorkbenchTabDisposer((tabs, reason) => {
      disposedEvents.push({ reason, ids: tabs.map((t) => t.id) });
    });

    try {
      // Bot A has surviving parent session comparing against Bot B's session + same-bot deleted session
      actions.openSessionTab({
        botId: 'bot_a',
        sessionId: 'sess_parent_a',
        title: 'Parent A',
      });
      actions.openSessionTab({
        botId: 'bot_a',
        sessionId: 'sess_same_deleted',
        title: 'Same Bot Deleted',
      });
      actions.openSessionTab({
        botId: 'bot_b',
        sessionId: 'sess_peer_deleted',
        title: 'Peer Deleted',
      });
      const peerTerm = actions.openToolTab(
        'bot_b',
        {
          kind: 'terminal',
          title: 'Peer Term',
          terminalId: 'term_peer_del',
          sessionId: 'sess_peer_deleted',
        },
        'secondary',
      );
      const peerBrowser = actions.openToolTab(
        'bot_b',
        {
          kind: 'browser',
          title: 'Peer Browser',
          browserTabId: 'btab_peer_del',
          url: 'https://example.com/peer',
          sessionId: 'sess_peer_deleted',
        },
        'secondary',
      );
      actions.openSessionCompareTab(
        'bot_a',
        'sess_parent_a',
        'sess_peer_deleted',
        'Peer Deleted',
        { botId: 'bot_b', botName: 'Worker B' },
      );
      actions.openSessionCompareTab(
        'bot_a',
        'sess_parent_a',
        'sess_same_deleted',
        'Same Bot Deleted',
        { botId: 'bot_a', botName: 'Lead A' },
      );

      // 1. removeSession on Bot B's session must emit reason='prune' (not 'close') for owned tool tabs
      //    AND remove the cross-bot compare tab from Bot A's surviving parent session
      const removed = actions.removeSession('bot_b', 'sess_peer_deleted');
      expect(removed.map((t) => t.id)).toEqual(
        expect.arrayContaining([
          'session:sess_peer_deleted',
          peerTerm.id,
          peerBrowser.id,
        ]),
      );
      expect(disposedEvents).toHaveLength(1);
      expect(disposedEvents[0]?.reason).toBe('prune');
      expect(disposedEvents[0]?.ids).toEqual(
        expect.arrayContaining([peerTerm.id, peerBrowser.id]),
      );

      const botAAfterRemove =
        getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
      expect(
        botAAfterRemove?.tabsById['session:sess_peer_deleted'],
      ).toBeUndefined();
      const parentTabsAfterRemove = botAAfterRemove?.layoutsBySessionId
        .sess_parent_a
        ? listGroups(botAAfterRemove.layoutsBySessionId.sess_parent_a).flatMap(
            (g) => g.tabs,
          )
        : [];
      expect(parentTabsAfterRemove).not.toContain('session:sess_peer_deleted');
      expect(parentTabsAfterRemove).toContain('session:sess_same_deleted');

      // 2. pruneDeletedEntities removes dangling compare tabs inside surviving sessions and collapses split pane
      actions.pruneDeletedEntities({
        validBotIds: new Set(['bot_a', 'bot_b']),
        validSessionIds: new Set(['sess_parent_a']),
      });

      const botAAfterPrune =
        getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
      expect(
        botAAfterPrune?.tabsById['session:sess_same_deleted'],
      ).toBeUndefined();
      const finalParentLayout =
        botAAfterPrune?.layoutsBySessionId.sess_parent_a;
      expect(finalParentLayout && countPanes(finalParentLayout)).toBe(1);
      expect(
        finalParentLayout
          ? listGroups(finalParentLayout).flatMap((g) => g.tabs)
          : [],
      ).toEqual(['session:sess_parent_a']);
    } finally {
      unsubscribe();
    }
  });

  it('falls back activeSessionId cleanly when persisted activeSessionId is absent from sanitized layouts', () => {
    const keyWithFallback = botSpaceKey('bot_fallback');
    const keyEmpty = botSpaceKey('bot_empty_layouts');
    const snapshot = sanitizeWorkbenchSpacesSnapshot({
      version: 3,
      activeSpaceKey: keyWithFallback,
      lastBotSpaceKey: keyWithFallback,
      spacesByKey: {
        [keyWithFallback]: {
          activeSessionId: 'sess_missing_layout',
          layoutsBySessionId: {
            sess_surviving: {
              type: 'group',
              id: 'g-1',
              tabs: ['session:sess_surviving'],
              active: 'session:sess_surviving',
            },
          },
          tabsById: {
            'session:sess_surviving': {
              id: 'session:sess_surviving',
              kind: 'session',
              title: 'Surviving',
              botId: 'bot_fallback',
              sessionId: 'sess_surviving',
            },
          },
          focusedGroupIdBySessionId: { sess_surviving: 'g-1' },
        },
        [keyEmpty]: {
          activeSessionId: 'sess_gone_all',
          layoutsBySessionId: {},
          tabsById: {},
          focusedGroupIdBySessionId: {},
        },
      },
    });

    expect(snapshot.spacesByKey[keyWithFallback]?.activeSessionId).toBe(
      'sess_surviving',
    );
    expect(snapshot.spacesByKey[keyEmpty]?.activeSessionId).toBeNull();
  });
});
