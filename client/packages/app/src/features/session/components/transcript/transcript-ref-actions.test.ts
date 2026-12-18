import { beforeEach, describe, expect, it } from 'vitest';

import { openInternalResource } from './transcript-ref-actions';

import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';

describe('transcript-ref-actions openInternalResource worktreeId & sessionId propagation', () => {
  beforeEach(() => {
    resetWorkbenchState();
  });

  it('propagates resolved worktreeId and sessionId when opening markdown/code file tabs', () => {
    getWorkbenchActions().activateBotSpace('bot_docs', 'Home');

    openInternalResource(
      { path: 'AGENTS.md', isDir: false },
      {
        filePaths: ['AGENTS.md'],
        activeWorktreeId: 'wt_repo_main',
        activeSessionId: 'sess_home_1',
        activeWorktreePath: '/Users/dev/repo',
        worktrees: [{ id: 'wt_repo_main', path: '/Users/dev/repo' }],
      },
    );

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_docs')];
    const mdTab = layout?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'AGENTS.md',
    );
    expect(mdTab).toBeDefined();
    expect(mdTab?.viewMode).toBe('preview');
    expect(mdTab?.worktreeId).toBe('wt_repo_main');
    expect(mdTab?.sessionId).toBe('sess_home_1');

    // 带行号的源码路径透传 worktreeId/sessionId 且打开 source 模式
    openInternalResource(
      { path: 'src/index.ts', isDir: false, startLine: 42 },
      {
        filePaths: ['src/index.ts'],
        activeWorktreeId: 'wt_repo_main',
        activeSessionId: 'sess_home_1',
      },
    );

    const updatedLayout =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_docs')];
    const codeTab = updatedLayout?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'src/index.ts',
    );
    expect(codeTab?.viewMode).toBe('source');
    expect(codeTab?.revealLine).toBe(42);
    expect(codeTab?.worktreeId).toBe('wt_repo_main');
    expect(codeTab?.sessionId).toBe('sess_home_1');
  });

  it('infers matching worktreeId from absolute path prefix across multiple worktrees and propagates on html/localhost tabs', () => {
    getWorkbenchActions().activateBotSpace('bot_multi', 'Home');

    openInternalResource(
      { path: '/Users/dev/repo-b/docs/AGENTS.md', isDir: false },
      {
        worktrees: [
          { id: 'wt_a', path: '/Users/dev/repo-a' },
          { id: 'wt_b', path: '/Users/dev/repo-b' },
        ],
        activeSessionId: 'sess_child_2',
      },
    );

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_multi')];
    const fileTab = layout?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'docs/AGENTS.md',
    );
    expect(fileTab?.worktreeId).toBe('wt_b');
    expect(fileTab?.sessionId).toBe('sess_child_2');

    // .html 与 localhost 浏览器标签同样透传 worktreeId 与 sessionId
    openInternalResource(
      { path: 'preview.html', isDir: false },
      {
        worktrees: [{ id: 'wt_b', path: '/Users/dev/repo-b' }],
        activeWorktreeId: 'wt_b',
        activeWorktreePath: '/Users/dev/repo-b',
        activeSessionId: 'sess_child_2',
      },
    );
    openInternalResource(
      { path: 'http://localhost:5173', isDir: false },
      {
        activeWorktreeId: 'wt_b',
        activeSessionId: 'sess_child_2',
      },
    );

    const afterBrowser =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_multi')];
    const htmlTab = afterBrowser?.secondary?.tabs.find(
      (t) => t.kind === 'browser' && t.filePath === 'preview.html',
    );
    const localhostTab = afterBrowser?.secondary?.tabs.find(
      (t) => t.kind === 'browser' && t.url === 'http://localhost:5173',
    );
    expect(htmlTab?.worktreeId).toBe('wt_b');
    expect(htmlTab?.sessionId).toBe('sess_child_2');
    expect(localhostTab?.worktreeId).toBe('wt_b');
    expect(localhostTab?.sessionId).toBe('sess_child_2');
  });

  it('never falls back to an unrelated single worktree when activeWorktreeId is explicitly null', () => {
    getWorkbenchActions().activateBotSpace('bot_unbound', 'Home');

    openInternalResource(
      { path: 'AGENTS.md', isDir: false },
      {
        activeWorktreeId: null,
        activeWorktreePath: null,
        activeSessionId: 'sess_unbound_home',
        worktrees: [{ id: 'wt_unrelated', path: '/Users/dev/unrelated-repo' }],
      },
    );

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_unbound')];
    const mdTab = layout?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'AGENTS.md',
    );
    expect(mdTab).toBeDefined();
    expect(mdTab?.worktreeId).toBeUndefined();
    expect(mdTab?.sessionId).toBe('sess_unbound_home');

    // 未绑定工作区下的相对 .html 引用也绝不借用无关工作区的 path 构造 file://
    openInternalResource(
      { path: 'preview.html', isDir: false },
      {
        activeWorktreeId: null,
        activeWorktreePath: null,
        activeSessionId: 'sess_unbound_home',
        worktrees: [{ id: 'wt_unrelated', path: '/Users/dev/unrelated-repo' }],
      },
    );
    const afterHtml =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_unbound')];
    const htmlTab = afterHtml?.secondary?.tabs.find(
      (t) => t.kind === 'browser' && t.filePath === 'preview.html',
    );
    expect(htmlTab?.worktreeId).toBeUndefined();
    expect(htmlTab?.allowedLocalRoot).toBeUndefined();
    expect(htmlTab?.url).toBe('');

    // 但显式绝对路径精确命中某工作区前缀时仍正常匹配该工作区
    openInternalResource(
      { path: '/Users/dev/unrelated-repo/README.md', isDir: false },
      {
        activeWorktreeId: null,
        activeWorktreePath: null,
        worktrees: [{ id: 'wt_unrelated', path: '/Users/dev/unrelated-repo' }],
      },
    );
    const afterAbs =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_unbound')];
    const absTab = afterAbs?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'README.md',
    );
    expect(absTab?.worktreeId).toBe('wt_unrelated');
  });
});
