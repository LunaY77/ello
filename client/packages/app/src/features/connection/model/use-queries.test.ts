import { describe, expect, it } from 'vitest';

import {
  isVirtualFileScopeRootId,
  resolveWorkspaceFileTarget,
} from './use-queries';

describe('resolveWorkspaceFileTarget & isVirtualFileScopeRootId', () => {
  const worktrees = [
    { id: 'wt_repo_1', path: '/Users/alice/code/ello' },
    { id: 'wt_repo_2', path: '/Users/alice/.ello/worktrees/proj_a/feat-x' },
  ];

  it('resolves all four explicit canonical File-Scope Root prefixes cleanly', () => {
    expect(
      resolveWorkspaceFileTarget(
        null,
        'worktree:wt_repo_1/src/main.ts',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'wt_repo_1',
      targetPath: 'src/main.ts',
      isExternalAbsolute: false,
    });

    expect(
      resolveWorkspaceFileTarget(
        'wt_repo_1',
        'bot_workspace:bot_peer/reports/audit.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'botws_bot_peer',
      targetPath: 'reports/audit.md',
      isExternalAbsolute: false,
    });

    expect(
      resolveWorkspaceFileTarget(
        null,
        'item_artifacts:wi_42/design/spec.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'item_wi_42',
      targetPath: 'design/spec.md',
      isExternalAbsolute: false,
    });

    expect(
      resolveWorkspaceFileTarget(
        null,
        'session_scratch:sess_7/draft.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'scratch_sess_7',
      targetPath: 'draft.md',
      isExternalAbsolute: false,
    });
  });

  it('recognizes ~/ paths for managed Ello scopes and external home files instead of guessing a git worktree', () => {
    expect(
      resolveWorkspaceFileTarget(
        'wt_repo_1',
        '~/.ello/bots/bot_peer/workspace/summary.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'botws_bot_peer',
      targetPath: 'summary.md',
      isExternalAbsolute: false,
    });

    expect(
      resolveWorkspaceFileTarget(
        'wt_repo_1',
        '~/.ello/items/wi_9/artifacts/plan.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'item_wi_9',
      targetPath: 'plan.md',
      isExternalAbsolute: false,
    });

    expect(
      resolveWorkspaceFileTarget(
        'wt_repo_1',
        '~/.ello/attachments/wi_9/note.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'item_wi_9',
      targetPath: 'note.md',
      isExternalAbsolute: false,
    });

    // External ~/ file outside managed Ello scopes routes to safe local read rather than worktree relative lookup
    expect(
      resolveWorkspaceFileTarget(
        'wt_repo_1',
        '~/Documents/notes.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: null,
      targetPath: '~/Documents/notes.md',
      isExternalAbsolute: true,
    });

    // Absolute path under managed bots/<id>/workspace resolves to virtual root (works on Web + Electron)
    expect(
      resolveWorkspaceFileTarget(
        null,
        '/Users/alice/.ello/bots/bot_alpha/workspace/notes.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'botws_bot_alpha',
      targetPath: 'notes.md',
      isExternalAbsolute: false,
    });

    // Bootstrap worktree absolute path maps to that worktree directly
    expect(
      resolveWorkspaceFileTarget(
        null,
        '/Users/alice/code/ello/README.md',
        worktrees,
      ),
    ).toEqual({
      targetWorktreeId: 'wt_repo_1',
      targetPath: 'README.md',
      isExternalAbsolute: false,
    });
  });

  it('identifies virtual file-scope root IDs so git status/diff hooks stay disabled for non-git roots', () => {
    expect(isVirtualFileScopeRootId('botws_bot_1')).toBe(true);
    expect(isVirtualFileScopeRootId('item_wi_1')).toBe(true);
    expect(isVirtualFileScopeRootId('scratch_sess_1')).toBe(true);
    expect(isVirtualFileScopeRootId('bot_workspace:bot_1')).toBe(true);
    expect(isVirtualFileScopeRootId('item_artifacts:wi_1')).toBe(true);
    expect(isVirtualFileScopeRootId('session_scratch:sess_1')).toBe(true);
    expect(isVirtualFileScopeRootId('wt_repo_1')).toBe(false);
    expect(isVirtualFileScopeRootId(null)).toBe(false);
  });
});
