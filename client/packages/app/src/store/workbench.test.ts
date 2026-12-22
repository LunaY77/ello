// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  botSpaceKey,
  flushWorkbenchSpacesPersist,
  getWorkbenchActions,
  getWorkbenchState,
  MAX_SPACE_PANE_TABS,
  rehydrateWorkbenchSpaces,
  resetWorkbenchState,
  SPACES_PERSIST_DEBOUNCE_MS,
  SPLIT_RATIO_DEFAULT,
  SPLIT_RATIO_MAX,
  SPLIT_RATIO_MIN,
  SPLIT_RATIO_RESET,
  WORKBENCH_SPACES_STORAGE_KEY,
} from './workbench';

beforeEach(() => {
  localStorage.clear();
  resetWorkbenchState();
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('workbench store (Bot Spaces v2)', () => {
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

    // Debounced persist fires after 200ms and strips unsent draft2
    expect(localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY)).toBeNull();
    vi.advanceTimersByTime(SPACES_PERSIST_DEBOUNCE_MS);
    const raw = localStorage.getItem(WORKBENCH_SPACES_STORAGE_KEY);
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

  it('handles 2-pane split toggle, cross-pane drag, ratio clamping/reset, and auto-collapse', () => {
    const actions = getWorkbenchActions();
    const key = botSpaceKey('bot_split');
    actions.openHomeTab('bot_split');
    const termTab = actions.openToolTab('bot_split', {
      kind: 'terminal',
      title: 'Term 1',
    });
    const fileTab = actions.openToolTab('bot_split', {
      kind: 'file',
      filePath: 'src/app.ts',
      title: 'app.ts',
    });

    // Toggle split opens secondary pane at default ratio 0.52 with active non-pinned tab
    actions.toggleSplit(key);
    let layout = getWorkbenchState().spacesByKey[key];
    expect(layout?.secondary).not.toBeNull();
    expect(layout?.secondary?.tabs[0]?.id).toBe(fileTab.id);
    expect(layout?.splitRatio).toBe(SPLIT_RATIO_DEFAULT);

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

    // Dragging a non-pinned primary tab into secondary when single-pane auto-opens split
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
});
