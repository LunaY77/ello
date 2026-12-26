import { describe, expect, it } from 'vitest';

import {
  extractLauncherGitChanges,
  filterLauncherEntries,
  formatShortWorktreePath,
  isLauncherUrlInput,
  resolveLauncherUrlInput,
  splitWorkspaceFilePath,
  type LauncherCoreActionItem,
  type LauncherRecentSession,
  type LauncherWorkspaceFile,
} from './new-tab-launcher-helpers';

import type { GitStatusResult } from '@/lib/api';

const BASE_ACTIONS: readonly LauncherCoreActionItem[] = [
  {
    id: 'new-chat',
    kind: 'chat',
    label: 'New Chat',
    meta: 'Lead · claude-opus-4-6',
    monoMeta: false,
    shortcut: '⌘N',
    canSplit: true,
  },
  {
    id: 'terminal',
    kind: 'terminal',
    label: 'Terminal',
    meta: '~/ello · feat/launcher',
    monoMeta: true,
    shortcut: '⌘J',
    canSplit: true,
  },
  {
    id: 'browser',
    kind: 'browser',
    label: 'Browser',
    meta: 'localhost:5173',
    monoMeta: true,
    shortcut: '⌘⇧B',
    canSplit: true,
  },
  {
    id: 'code',
    kind: 'code',
    label: 'Code & Changes',
    meta: 'feat/launcher · 4 changed',
    monoMeta: true,
    shortcut: '⌘⇧G',
    canSplit: true,
  },
];

const SAMPLE_RECENTS: readonly LauncherRecentSession[] = [
  {
    id: 's-1',
    title: 'OneBot Connector Split',
    status: 'needs_you',
    ageLabel: '2m',
  },
  {
    id: 's-2',
    title: 'Sidebar Lock-Axis Check',
    status: 'running',
    ageLabel: '8m',
  },
  { id: 's-3', title: 'Release Notes', status: 'idle', ageLabel: '1h' },
  { id: 's-4', title: 'Nightly CI Triage', status: 'failed', ageLabel: '3h' },
  { id: 's-5', title: 'Older Archive', status: 'idle', ageLabel: '2d' },
];

const SAMPLE_FILES: readonly LauncherWorkspaceFile[] = [
  {
    path: 'src/components/AppSidebar.tsx',
    fileName: 'AppSidebar.tsx',
    dirTail: 'components',
    flag: 'M',
  },
  {
    path: 'src/components/TopBar.tsx',
    fileName: 'TopBar.tsx',
    dirTail: 'components',
    flag: 'M',
  },
  {
    path: 'src/features/NewTabLauncher.tsx',
    fileName: 'NewTabLauncher.tsx',
    dirTail: 'features',
    flag: 'A',
  },
  {
    path: 'src/store/workbench.ts',
    fileName: 'workbench.ts',
    dirTail: 'store',
    flag: 'M',
  },
  {
    path: 'src/lib/keymap.ts',
    fileName: 'keymap.ts',
    dirTail: 'lib',
    flag: 'M',
  },
];

describe('new-tab-launcher-helpers (Node pure logic)', () => {
  it('detects valid URLs/localhost/ports while rejecting source file names, credentials, and unsafe schemes', () => {
    expect(resolveLauncherUrlInput('localhost:5173')).toBe(
      'http://localhost:5173',
    );
    expect(resolveLauncherUrlInput('127.0.0.1:8080/health')).toBe(
      'http://127.0.0.1:8080/health',
    );
    expect(resolveLauncherUrlInput(':3000')).toBe('http://localhost:3000');
    expect(resolveLauncherUrlInput('https://github.com/LunaY77/ello')).toBe(
      'https://github.com/LunaY77/ello',
    );
    expect(resolveLauncherUrlInput('docs.example.dev/guide')).toBe(
      'https://docs.example.dev/guide',
    );
    expect(isLauncherUrlInput('localhost:5173')).toBe(true);

    // Code filenames must NOT falsely trigger Open URL
    expect(resolveLauncherUrlInput('AppSidebar.tsx')).toBeNull();
    expect(resolveLauncherUrlInput('workbench.ts')).toBeNull();
    expect(resolveLauncherUrlInput('package.json')).toBeNull();
    expect(resolveLauncherUrlInput('README.md')).toBeNull();
    expect(resolveLauncherUrlInput('onebot.go')).toBeNull();

    // Unsafe schemes, credentials, and whitespace are rejected
    expect(
      resolveLauncherUrlInput('https://user:pass@evil.example/'),
    ).toBeNull();
    expect(resolveLauncherUrlInput('javascript:alert(1)')).toBeNull();
    expect(resolveLauncherUrlInput('file:///etc/passwd')).toBeNull();
    expect(resolveLauncherUrlInput('hello world')).toBeNull();
    expect(resolveLauncherUrlInput('')).toBeNull();
  });

  it('compresses worktree paths cleanly across macOS, Linux, and Windows', () => {
    expect(formatShortWorktreePath('/Users/alice/Documents/Code/ello')).toBe(
      '~/ello',
    );
    expect(formatShortWorktreePath('/home/bob/work/ello/')).toBe('~/ello');
    expect(formatShortWorktreePath('C:\\Users\\alice\\code\\ello')).toBe(
      '~/ello',
    );
    expect(formatShortWorktreePath('/Users/alice')).toBe('~');
    expect(formatShortWorktreePath('/opt/workspaces/team/ello')).toBe(
      'team/ello',
    );
    expect(
      formatShortWorktreePath(
        '/private/tmp/oacp-502/run-abc/user-home/repos/nebula-core',
      ),
    ).toBe('nebula-core');
    expect(formatShortWorktreePath(null)).toBe('');
  });

  it('splits workspace relative paths and deduplicates git status entries cleanly', () => {
    expect(
      splitWorkspaceFilePath('client/packages/app/src/TopBar.tsx'),
    ).toEqual({
      fileName: 'TopBar.tsx',
      dirTail: 'src',
    });
    expect(splitWorkspaceFilePath('README.md')).toEqual({
      fileName: 'README.md',
      dirTail: '',
    });

    const gitStatus: GitStatusResult = {
      ahead: 0,
      behind: 0,
      branch: 'feat/launcher',
      is_clean: false,
      repo_path: '/Users/alice/Code/ello',
      worktree_id: 'wt-1',
      conflicted: [
        {
          path: 'src/conflict.ts',
          status: 'unmerged',
          index_code: 'U',
          worktree_code: 'U',
        },
      ],
      staged: [
        {
          path: 'src/AppSidebar.tsx',
          status: 'modified',
          index_code: 'M',
          worktree_code: ' ',
        },
        {
          path: 'src/NewTabLauncher.tsx',
          status: 'added',
          index_code: 'A',
          worktree_code: ' ',
        },
        {
          path: 'src/old.ts',
          status: 'deleted',
          index_code: 'D',
          worktree_code: ' ',
        },
        {
          path: 'src/moved.ts',
          status: 'renamed',
          index_code: 'R',
          worktree_code: ' ',
        },
      ],
      unstaged: [
        {
          path: 'src/AppSidebar.tsx',
          status: 'modified',
          index_code: ' ',
          worktree_code: 'M',
        },
      ],
      untracked: ['src/untracked.ts', 'src/NewTabLauncher.tsx'],
    };

    const changes = extractLauncherGitChanges(gitStatus);
    expect(changes).toEqual([
      {
        path: 'src/conflict.ts',
        fileName: 'conflict.ts',
        dirTail: 'src',
        flag: 'M',
      },
      {
        path: 'src/AppSidebar.tsx',
        fileName: 'AppSidebar.tsx',
        dirTail: 'src',
        flag: 'M',
      },
      {
        path: 'src/NewTabLauncher.tsx',
        fileName: 'NewTabLauncher.tsx',
        dirTail: 'src',
        flag: 'A',
      },
      { path: 'src/old.ts', fileName: 'old.ts', dirTail: 'src', flag: 'D' },
      { path: 'src/moved.ts', fileName: 'moved.ts', dirTail: 'src', flag: 'R' },
      {
        path: 'src/untracked.ts',
        fileName: 'untracked.ts',
        dirTail: 'src',
        flag: 'A',
      },
    ]);
  });

  it('prioritizes workspace actions and changed files, caps full-width recents at 2, and hides recents in compact split mode when idle', () => {
    // Full width: actions (4) -> workspace files (4) -> compact bot recents (2)
    const full = filterLauncherEntries({
      query: '',
      openUrlLabel: 'Open URL',
      baseActions: BASE_ACTIONS,
      recentSessions: SAMPLE_RECENTS,
      changedFiles: SAMPLE_FILES,
      isCompact: false,
    });
    expect(full.actions).toHaveLength(4);
    expect(full.files).toHaveLength(4);
    expect(full.recents).toHaveLength(2);
    expect(full.flat).toHaveLength(10);
    expect(full.flat[4]?.section).toBe('file');
    expect(full.flat[8]?.section).toBe('recent');

    // Compact split pane: focuses purely on actions + 3 changed files (hides idle recent sessions)
    const compact = filterLauncherEntries({
      query: '',
      openUrlLabel: 'Open URL',
      baseActions: BASE_ACTIONS,
      recentSessions: SAMPLE_RECENTS,
      changedFiles: SAMPLE_FILES,
      isCompact: true,
    });
    expect(compact.files).toHaveLength(3);
    expect(compact.recents).toHaveLength(0);

    // URL query dynamically prepends open-url row at flat[0]
    const urlFiltered = filterLauncherEntries({
      query: 'localhost:5173',
      openUrlLabel: 'Open URL',
      baseActions: BASE_ACTIONS,
      recentSessions: SAMPLE_RECENTS,
      changedFiles: SAMPLE_FILES,
      isCompact: false,
    });
    expect(urlFiltered.actions[0]).toMatchObject({
      id: 'open-url',
      kind: 'url',
      label: 'Open URL',
      url: 'http://localhost:5173',
      canSplit: true,
    });
    expect(urlFiltered.flat[0]).toEqual({
      section: 'action',
      item: urlFiltered.actions[0],
    });

    // Filename search matches file without triggering Open URL
    const fileFiltered = filterLauncherEntries({
      query: 'AppSidebar.tsx',
      openUrlLabel: 'Open URL',
      baseActions: BASE_ACTIONS,
      recentSessions: SAMPLE_RECENTS,
      changedFiles: SAMPLE_FILES,
      isCompact: false,
    });
    expect(fileFiltered.actions).toHaveLength(0);
    expect(fileFiltered.files.map((f) => f.fileName)).toEqual([
      'AppSidebar.tsx',
    ]);

    // Unmatched query returns empty flat list
    const empty = filterLauncherEntries({
      query: 'zzzz-no-match',
      openUrlLabel: 'Open URL',
      baseActions: BASE_ACTIONS,
      recentSessions: SAMPLE_RECENTS,
      changedFiles: SAMPLE_FILES,
      isCompact: false,
    });
    expect(empty.flat).toHaveLength(0);
  });
});
