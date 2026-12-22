import { beforeEach, describe, expect, it } from 'vitest';

import {
  INITIAL_NAV_HISTORY_SNAPSHOT,
  MAX_NAV_HISTORY_ENTRIES,
  canStepBack,
  canStepForward,
  formatNavLocation,
  getNavHistoryActions,
  getNavHistoryState,
  matchNavHistoryShortcut,
  matchNavMouseButton,
  normalizeNavPath,
  recordNavLocation,
  resetNavHistoryState,
  stepBackNavHistory,
  stepForwardNavHistory,
} from './nav-history';

describe('nav-history (pure logic)', () => {
  beforeEach(() => {
    resetNavHistoryState();
  });

  it('normalizes paths consistently while preserving search queries and hashes', () => {
    expect(normalizeNavPath('')).toBe('/');
    expect(normalizeNavPath('/')).toBe('/');
    expect(normalizeNavPath('/b/dev-lead/')).toBe('/b/dev-lead');
    expect(normalizeNavPath('settings/agents/?view=skills#top')).toBe(
      '/settings/agents?view=skills#top',
    );
    expect(
      formatNavLocation({
        pathname: '/settings/agents/',
        search: '?view=skills',
        hash: '',
      }),
    ).toBe('/settings/agents?view=skills');
  });

  it('pushes routes, deduplicates consecutive duplicates, and truncates forward stack on branch navigation', () => {
    let state = recordNavLocation(INITIAL_NAV_HISTORY_SNAPSHOT, '/b/dev-lead');
    expect(canStepBack(state)).toBe(false);
    expect(canStepForward(state)).toBe(false);

    // 连续相同路径去重
    state = recordNavLocation(state, '/b/dev-lead/');
    expect(state.entries).toEqual(['/b/dev-lead']);
    expect(state.index).toBe(0);

    state = recordNavLocation(state, '/mission-control');
    state = recordNavLocation(state, '/settings/agents?view=skills');
    expect(state.entries).toEqual([
      '/b/dev-lead',
      '/mission-control',
      '/settings/agents?view=skills',
    ]);
    expect(state.index).toBe(2);
    expect(canStepBack(state)).toBe(true);
    expect(canStepForward(state)).toBe(false);

    // 后退一步并由路由器回传落地：绝不重复入栈
    const back1 = stepBackNavHistory(state);
    expect(back1.target).toBe('/mission-control');
    state = recordNavLocation(back1.state, '/mission-control');
    expect(state.entries).toEqual([
      '/b/dev-lead',
      '/mission-control',
      '/settings/agents?view=skills',
    ]);
    expect(state.index).toBe(1);
    expect(state.pendingTraversalTarget).toBeNull();
    expect(canStepBack(state)).toBe(true);
    expect(canStepForward(state)).toBe(true);

    // 前进一步并落地：绝不重复入栈
    const fwd1 = stepForwardNavHistory(state);
    expect(fwd1.target).toBe('/settings/agents?view=skills');
    state = recordNavLocation(fwd1.state, '/settings/agents?view=skills');
    expect(state.index).toBe(2);
    expect(canStepForward(state)).toBe(false);

    // 退回中间后跳转新分支：截断前方历史
    const back2 = stepBackNavHistory(state);
    state = recordNavLocation(back2.state, '/mission-control');
    state = recordNavLocation(state, '/connectors');
    expect(state.entries).toEqual([
      '/b/dev-lead',
      '/mission-control',
      '/connectors',
    ]);
    expect(state.index).toBe(2);
    expect(canStepForward(state)).toBe(false);
  });

  it('replaces current slot on REPLACE redirects and tracks POP adjacent steps', () => {
    let state = recordNavLocation(INITIAL_NAV_HISTORY_SNAPSHOT, '/');
    state = recordNavLocation(state, '/b/dev-lead', 'REPLACE');
    expect(state.entries).toEqual(['/b/dev-lead']);
    expect(state.index).toBe(0);
    expect(canStepBack(state)).toBe(false);

    state = recordNavLocation(state, '/s/sess-1', 'PUSH');
    state = recordNavLocation(state, '/b/dev-lead', 'POP');
    expect(state.entries).toEqual(['/b/dev-lead', '/s/sess-1']);
    expect(state.index).toBe(0);
    expect(canStepForward(state)).toBe(true);

    state = recordNavLocation(state, '/s/sess-1', 'POP');
    expect(state.index).toBe(1);
    expect(canStepForward(state)).toBe(false);
  });

  it('caps history length at MAX_NAV_HISTORY_ENTRIES and supports Zustand store actions', () => {
    const actions = getNavHistoryActions();
    for (let i = 0; i < MAX_NAV_HISTORY_ENTRIES + 15; i += 1) {
      actions.record(`/s/session-${String(i)}`);
    }
    const snap = getNavHistoryState();
    expect(snap.entries).toHaveLength(MAX_NAV_HISTORY_ENTRIES);
    expect(snap.index).toBe(MAX_NAV_HISTORY_ENTRIES - 1);
    expect(snap.entries[0]).toBe('/s/session-15');
    expect(snap.entries.at(-1)).toBe(
      `/s/session-${String(MAX_NAV_HISTORY_ENTRIES + 14)}`,
    );

    expect(actions.stepBack()).toBe(
      `/s/session-${String(MAX_NAV_HISTORY_ENTRIES + 13)}`,
    );
    expect(actions.stepForward()).toBe(
      `/s/session-${String(MAX_NAV_HISTORY_ENTRIES + 14)}`,
    );
    expect(actions.stepForward()).toBeNull();
  });

  it('matches Cmd+[/] on macOS, Alt+Left/Right on non-macOS, and ignores inputs/IME', () => {
    const base = {
      key: '[',
      code: 'BracketLeft',
      metaKey: false,
      ctrlKey: false,
      altKey: false,
      shiftKey: false,
      repeat: false,
      isComposing: false,
      defaultPrevented: false,
      target: { tagName: 'DIV' },
    };

    // macOS Cmd+[ / Cmd+]
    expect(
      matchNavHistoryShortcut({ ...base, metaKey: true }, { mac: true }),
    ).toBe('back');
    expect(
      matchNavHistoryShortcut(
        { ...base, key: ']', code: 'BracketRight', metaKey: true },
        { mac: true },
      ),
    ).toBe('forward');
    // macOS 下不响应 Alt+ArrowLeft
    expect(
      matchNavHistoryShortcut(
        { ...base, key: 'ArrowLeft', code: 'ArrowLeft', altKey: true },
        { mac: true },
      ),
    ).toBeNull();

    // Windows / Linux Alt+Left / Alt+Right
    expect(
      matchNavHistoryShortcut(
        { ...base, key: 'ArrowLeft', code: 'ArrowLeft', altKey: true },
        { mac: false },
      ),
    ).toBe('back');
    expect(
      matchNavHistoryShortcut(
        { ...base, key: 'ArrowRight', code: 'ArrowRight', altKey: true },
        { mac: false },
      ),
    ).toBe('forward');
    // 非 macOS 下不响应 Meta+[
    expect(
      matchNavHistoryShortcut({ ...base, metaKey: true }, { mac: false }),
    ).toBeNull();

    // 输入框、文本域、富文本、终端与 IME 组字期间严禁误抢
    expect(
      matchNavHistoryShortcut(
        { ...base, metaKey: true, target: { tagName: 'INPUT' } },
        { mac: true },
      ),
    ).toBeNull();
    expect(
      matchNavHistoryShortcut(
        { ...base, metaKey: true, target: { tagName: 'TEXTAREA' } },
        { mac: true },
      ),
    ).toBeNull();
    expect(
      matchNavHistoryShortcut(
        {
          ...base,
          metaKey: true,
          target: { tagName: 'DIV', isContentEditable: true },
        },
        { mac: true },
      ),
    ).toBeNull();
    expect(
      matchNavHistoryShortcut(
        {
          ...base,
          metaKey: true,
          target: {
            tagName: 'DIV',
            closest: (sel: string) => sel.includes('.xterm'),
          },
        },
        { mac: true },
      ),
    ).toBeNull();
    expect(
      matchNavHistoryShortcut(
        { ...base, metaKey: true, isComposing: true },
        { mac: true },
      ),
    ).toBeNull();
    expect(
      matchNavHistoryShortcut(
        { ...base, metaKey: true, keyCode: 229 },
        { mac: true },
      ),
    ).toBeNull();
  });

  it('skips deleted Bots and Sessions during back/forward traversal and computes browser history delta without stack inversion', () => {
    const actions = getNavHistoryActions();
    actions.record('/b/bot-live', 'PUSH', 0);
    actions.record('/s/sess-deleted', 'PUSH', 1);
    actions.record('/b/bot-deleted', 'PUSH', 2);
    actions.record('/mission-control', 'PUSH', 3);

    actions.setLiveCatalog({
      validBotIds: new Set(['bot-live']),
      validSessionIds: new Set(['sess-live']),
    });

    const backPlan = actions.stepBackPlan();
    expect(backPlan).toEqual({
      target: '/b/bot-live',
      targetHistoryIdx: 0,
    });
    actions.record('/b/bot-live', 'POP', 0);
    expect(canStepBack(getNavHistoryState())).toBe(false);
    expect(canStepForward(getNavHistoryState())).toBe(true);

    const fwdPlan = actions.stepForwardPlan();
    expect(fwdPlan).toEqual({
      target: '/mission-control',
      targetHistoryIdx: 3,
    });

    expect(matchNavMouseButton({ button: 3, defaultPrevented: false })).toBe(
      'back',
    );
    expect(matchNavMouseButton({ button: 4, defaultPrevented: false })).toBe(
      'forward',
    );
    expect(
      matchNavMouseButton({ button: 3, defaultPrevented: true }),
    ).toBeNull();
    expect(
      matchNavMouseButton({ button: 0, defaultPrevented: false }),
    ).toBeNull();
  });
});
