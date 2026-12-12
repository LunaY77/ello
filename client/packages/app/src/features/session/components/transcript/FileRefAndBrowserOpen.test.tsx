import { QueryClient } from '@tanstack/react-query';
import { fireEvent } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';

import { AssistantFileRefChip } from './AssistantRefChip';
import {
  openInternalResource,
  readScopedWorktreeTreePaths,
  resolveWorkspaceFilePath,
} from './transcript-ref-actions';

import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Wave 1 R2 B1: FileRef 3-tier resolution, iconless chip, and direct browser HTML open (UAT #5/#6/#12)', () => {
  beforeEach(() => {
    resetWorkbenchState();
  });

  it('UAT #12: renders AssistantFileRefChip without any leading file-type SVG icon', () => {
    const shell = createTestShell();
    const { container } = renderWithProviders(
      <AssistantFileRefChip path="index.html" isDir={false} />,
      { shell },
    );

    const chip = container.querySelector<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    expect(chip).not.toBeNull();
    expect(chip?.textContent).toBe('index.html');
    expect(chip?.querySelector('svg')).toBeNull();
  });

  it('UAT #5: resolves bare index.html with 3-tier priority and never lets stale demo/index.html hijack root index.html', () => {
    // 1. Tier 1: 本轮工具写入路径优先级最高
    expect(
      resolveWorkspaceFilePath('index.html', false, {
        recentTurnTouchedPaths: ['index.html'],
        filePaths: ['demo/index.html'],
        treeStale: false,
      }),
    ).toEqual({ file: 'index.html', isDir: false });

    // 2. Tier 2: 当前 Worktree 根精确匹配严格优于子目录 demo/index.html
    expect(
      resolveWorkspaceFilePath('/index.html', false, {
        filePaths: ['demo/index.html', 'index.html'],
        treeStale: false,
      }),
    ).toEqual({ file: 'index.html', isDir: false });

    // 3. Tier 2 防劫持护栏：树缓存尚未刷新完（treeStale: true）时，裸文件名原样保留绝不被 demo/index.html 劫持
    expect(
      resolveWorkspaceFilePath('index.html', false, {
        filePaths: ['demo/index.html'],
        treeStale: true,
      }),
    ).toEqual({ file: 'index.html', isDir: false });

    // 4. Tier 3: 目录树已确认刷新且根路径确实不存在时，取最浅层级的后缀匹配
    expect(
      resolveWorkspaceFilePath('index.html', false, {
        filePaths: ['apps/web/deep/index.html', 'demo/index.html'],
        treeStale: false,
      }),
    ).toEqual({ file: 'demo/index.html', isDir: false });
  });

  it('UAT #5: readScopedWorktreeTreePaths strictly reads only the active worktreeId cache', () => {
    const qc = new QueryClient();
    qc.setQueryData(['worktree', 'wt_other', 'tree', ''], {
      worktree_id: 'wt_other',
      path: '',
      entries: [
        {
          name: 'demo',
          path: 'demo',
          kind: 'dir',
          children: [
            { name: 'index.html', path: 'demo/index.html', kind: 'file' },
          ],
        },
      ],
    });
    qc.setQueryData(['worktree', 'wt_active', 'tree', ''], {
      worktree_id: 'wt_active',
      path: '',
      entries: [{ name: 'index.html', path: 'index.html', kind: 'file' }],
    });

    const scoped = readScopedWorktreeTreePaths(qc, 'wt_active');
    expect(scoped.filePaths).toEqual(['index.html']);
    expect(scoped.filePaths).not.toContain('demo/index.html');
  });

  it('UAT #6: opens .html without line number directly in right split BrowserTab (file://) and .html:line in Code viewer', () => {
    getWorkbenchActions().activateBotSpace('bot_alpha', 'Home');

    openInternalResource(
      { path: 'index.html', isDir: false },
      {
        filePaths: ['index.html', 'demo/index.html'],
        activeWorktreePath: '/tmp/my-repo',
        worktrees: [{ id: 'wt_1', path: '/tmp/my-repo' }],
      },
    );

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')];
    const browserTab = layout?.secondary?.tabs.find(
      (t) => t.kind === 'browser' && t.filePath === 'index.html',
    );
    expect(browserTab).toBeDefined();
    expect(browserTab?.url).toBe('file:///tmp/my-repo/index.html');
    expect(browserTab?.allowedLocalRoot).toBe('/tmp/my-repo');

    // 带行号的 .html:12 仍打开代码查看器并定位源码行
    openInternalResource(
      { path: 'index.html', isDir: false, startLine: 12 },
      {
        filePaths: ['index.html'],
        activeWorktreePath: '/tmp/my-repo',
      },
    );
    const updatedLayout =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_alpha')];
    const fileTab = updatedLayout?.secondary?.tabs.find(
      (t) => t.kind === 'file' && t.filePath === 'index.html',
    );
    expect(fileTab).toBeDefined();
    expect(fileTab?.viewMode).toBe('source');
    expect(fileTab?.revealLine).toBe(12);
  });

  it('clicking AssistantFileRefChip for root index.html opens BrowserTab for root index.html', () => {
    const shell = createTestShell();
    getWorkbenchActions().activateBotSpace('bot_chip', 'Home');

    const { container } = renderWithProviders(
      <AssistantFileRefChip path="index.html" isDir={false} />,
      { shell },
    );

    const chip = container.querySelector<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    expect(chip).not.toBeNull();
    if (chip) fireEvent.click(chip);

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_chip')];
    const opened = layout?.secondary?.tabs.find(
      (t) => t.kind === 'browser' && t.filePath === 'index.html',
    );
    expect(opened).toBeDefined();
  });
});
