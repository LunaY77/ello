import { cleanup, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ChangedFilesCard } from './ChangedFilesCard';

import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { SEED_BOT_IDS } from '@/testing/fake-backend';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('ChangedFilesCard (diff-first default & HTML secondary preview)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetWorkbenchState();
    getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead, 'Dev');
  });

  afterEach(() => {
    cleanup();
  });

  it('opens CodeBrowserPanel Diff on filename click (including .html) and opens BrowserTab only on secondary [预览 ↗] click', async () => {
    const user = userEvent.setup();
    const worktrees = [{ id: 'wt_1', path: '/workspace/demo' }];

    renderWithProviders(
      <ChangedFilesCard
        files={[
          { path: 'preview/index.html', added: 24, deleted: 4 },
          { path: 'src/app.ts', added: 10, deleted: 2 },
        ]}
        worktrees={worktrees}
        worktreeId="wt_1"
        sessionId="sess_1"
      />,
    );

    // Primary click on .html filename opens CodeBrowserPanel in Diff mode
    const rows = screen.getAllByTestId('changed-file-row');
    expect(rows).toHaveLength(2);
    const firstRow = rows[0];
    if (!firstRow) throw new Error('expected changed file row');
    await user.click(firstRow);

    const spaceAfterDiff =
      getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)];
    const fileTabs = selectSpaceTabsByKind(spaceAfterDiff, 'file');
    expect(fileTabs).toHaveLength(1);
    expect(fileTabs[0]?.filePath).toBe('preview/index.html');
    expect(fileTabs[0]?.viewMode).toBe('diff');
    expect(selectSpaceTabsByKind(spaceAfterDiff, 'browser')).toHaveLength(0);

    // Only .html gets the secondary [预览 ↗] button (not .ts)
    const previewBtns = screen.getAllByTestId('changed-file-preview-btn');
    expect(previewBtns).toHaveLength(1);
    expect(previewBtns[0]).toHaveAttribute(
      'data-file-path',
      'preview/index.html',
    );
    expect(previewBtns[0]).toHaveTextContent('预览');

    // Clicking [预览 ↗] opens built-in BrowserTab with file:// URL and allowedLocalRoot
    const previewBtn = previewBtns[0];
    if (!previewBtn) throw new Error('expected preview button');
    await user.click(previewBtn);
    const spaceAfterPreview =
      getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)];
    const browserTabs = selectSpaceTabsByKind(spaceAfterPreview, 'browser');
    expect(browserTabs).toHaveLength(1);
    expect(browserTabs[0]?.filePath).toBe('preview/index.html');
    expect(browserTabs[0]?.allowedLocalRoot).toBe('/workspace/demo');
  });

  it('deduplicates duplicate file paths so header count matches rendered rows plus overflow count', async () => {
    const user = userEvent.setup();
    const onPreviewHtml = vi.fn();

    renderWithProviders(
      <ChangedFilesCard
        files={[
          { path: 'a.html', added: 5, deleted: 1 },
          { path: 'a.html', added: 3, deleted: 0 },
          { path: 'b.ts', added: 1, deleted: 0 },
          { path: 'c.ts', added: 1, deleted: 0 },
          { path: 'd.ts', added: 1, deleted: 0 },
          { path: 'e.ts', added: 1, deleted: 0 },
          { path: 'f.ts', added: 1, deleted: 0 },
        ]}
        onPreviewHtml={onPreviewHtml}
      />,
    );

    // 6 unique files: 5 visible + 1 hidden
    expect(screen.getByTestId('changed-files-toggle')).toHaveTextContent(
      '6 个已修改文件',
    );
    expect(screen.getAllByTestId('changed-file-row')).toHaveLength(5);
    expect(screen.getByTestId('changed-files-show-more')).toHaveTextContent(
      '展开其余 1 个文件',
    );

    await user.click(screen.getByTestId('changed-file-preview-btn'));
    expect(onPreviewHtml).toHaveBeenCalledWith('a.html');
  });
});
