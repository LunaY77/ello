import { describe, expect, it } from 'vitest';

import {
  resolveCodeWorktreeId,
  resolveSessionRouteOwnership,
} from './space-route-helpers';

import type { Worktree } from '@/lib/api';

describe('space-route-helpers', () => {
  it('never falls back to bots[0] when /s/:sessionId is still loading on first frame', () => {
    const bots = [
      { id: 'bot_a', home_session_id: 'home_a' },
      { id: 'bot_b', home_session_id: 'home_b' },
    ];

    // Unknown session still loading -> strictly botId: null (must NOT pollute bot_a)
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'sess_b_side_unloaded',
        routeSession: undefined,
        cachedSessions: [],
        bots,
      }),
    ).toEqual({ botId: null, isHome: false, title: null });

    // Bot B home session resolved synchronously via bots[].home_session_id before useSession returns
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'home_b',
        routeSession: undefined,
        cachedSessions: [],
        bots,
      }),
    ).toEqual({ botId: 'bot_b', isHome: true, title: null });

    // Bot B session resolved synchronously via cachedSessions with session_kind === 'home'
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'home_b_2',
        routeSession: undefined,
        cachedSessions: [
          {
            id: 'home_b_2',
            bot_id: 'bot_b',
            session_kind: 'home',
            title: 'Beta Home',
          },
        ],
        bots,
      }),
    ).toEqual({ botId: 'bot_b', isHome: true, title: 'Beta Home' });
  });

  it('returns null worktreeId for an unbound bot instead of falling back to bootstrapWorktrees[0]', () => {
    const worktrees: Pick<Worktree, 'id' | 'project_id' | 'is_primary'>[] = [
      { id: 'wt_repo_1', project_id: 'proj_1', is_primary: true },
      { id: 'wt_repo_2', project_id: 'proj_2', is_primary: true },
    ];
    const bots = [
      { id: 'bot_unbound', project_ids: [] },
      { id: 'bot_bound', project_ids: ['proj_2'] },
    ];

    // Unbound bot must get null so CodeBrowserPanel renders "Bind working directory" empty state
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: null, project_id: null },
        botId: 'bot_unbound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBeNull();

    // Bound bot resolves its project's primary worktree
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: null, project_id: null },
        botId: 'bot_bound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBe('wt_repo_2');

    // Explicit session worktree_id wins over bot default
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: 'wt_repo_1', project_id: 'proj_1' },
        botId: 'bot_bound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBe('wt_repo_1');
  });
});
