import { act, cleanup, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SessionWorkbench } from './SessionWorkbench';

import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('SessionWorkbench (Diff file switching preservation & staged preview lifecycle)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetWorkbenchState();
  });

  afterEach(() => {
    cleanup();
  });

  it('preserves Diff viewMode when switching to .html or .ts files in CodeBrowserPanel without hijacking .html into BrowserTab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_wb_diff_nav',
      bot_id: SEED_BOT_IDS.devLead,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      title: 'Diff 切文件保态',
    });
    const spaceKey = botSpaceKey(SEED_BOT_IDS.devLead);
    const wb = getWorkbenchActions();
    wb.activateBotSpace(SEED_BOT_IDS.devLead, 'Dev Lead');
    wb.openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: session.id,
      title: session.title,
    });
    wb.openToolTab(
      SEED_BOT_IDS.devLead,
      {
        kind: 'file',
        title: 'app.ts',
        filePath: 'src/app.ts',
        sessionId: session.id,
        worktreeId: SEED_WORKTREE_IDS.elloMain,
        viewMode: 'diff',
      },
      'secondary',
    );
    wb.setCodeTreeOpen(true);

    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      if (!origFetch) throw new Error('missing origFetch');
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/tree')) {
        return new Response(
          JSON.stringify({
            entries: [
              {
                path: 'src/app.ts',
                name: 'app.ts',
                kind: 'file',
                children: [],
              },
              {
                path: 'preview.html',
                name: 'preview.html',
                kind: 'file',
                children: [],
              },
              {
                path: 'src/other.ts',
                name: 'other.ts',
                kind: 'file',
                children: [],
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/git/diff')) {
        const parsed = new URL(url, 'http://127.0.0.1');
        const reqPath = parsed.searchParams.get('path');
        const files = [
          {
            path: 'src/app.ts',
            status: 'modified',
            added: 1,
            deleted: 0,
            is_binary: false,
            hunks: [
              {
                old_start: 1,
                old_count: 1,
                new_start: 1,
                new_count: 2,
                header: '@@ -1,1 +1,2 @@',
                lines: [
                  { kind: 'ctx', old_line: 1, new_line: 1, text: 'export {};' },
                  { kind: 'add', new_line: 2, text: 'export const x = 1;' },
                ],
              },
            ],
          },
          {
            path: 'preview.html',
            status: 'modified',
            added: 1,
            deleted: 0,
            is_binary: false,
            hunks: [
              {
                old_start: 1,
                old_count: 1,
                new_start: 1,
                new_count: 2,
                header: '@@ -1,1 +1,2 @@',
                lines: [
                  { kind: 'ctx', old_line: 1, new_line: 1, text: '<html>' },
                  { kind: 'add', new_line: 2, text: '<body>ok</body>' },
                ],
              },
            ],
          },
          {
            path: 'src/other.ts',
            status: 'modified',
            added: 1,
            deleted: 0,
            is_binary: false,
            hunks: [
              {
                old_start: 1,
                old_count: 1,
                new_start: 1,
                new_count: 2,
                header: '@@ -1,1 +1,2 @@',
                lines: [
                  { kind: 'ctx', old_line: 1, new_line: 1, text: 'export {};' },
                  { kind: 'add', new_line: 2, text: 'export const y = 2;' },
                ],
              },
            ],
          },
        ];
        return new Response(
          JSON.stringify({
            worktree_id: SEED_WORKTREE_IDS.elloMain,
            scope: parsed.searchParams.get('scope') ?? 'uncommitted',
            base_ref: 'dev',
            files: reqPath ? files.filter((f) => f.path === reqPath) : files,
            total_added: 3,
            total_deleted: 0,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return origFetch(input, init);
    };

    renderWithProviders(
      <SessionWorkbench
        spaceKey={spaceKey}
        botId={SEED_BOT_IDS.devLead}
        sessionId={session.id}
        onCreateTab={vi.fn()}
      />,
      { route: `/s/${session.id}`, shell },
    );

    const codePanel = await screen.findByTestId('code-browser-panel');
    await within(codePanel).findByTestId('code-browser-diff-view');

    // Switch to preview.html from the file tree while in Diff mode: MUST stay in Diff, NEVER hijack to BrowserTab
    const htmlTreeItem = await within(codePanel).findByText('preview.html');
    await user.click(htmlTreeItem);

    await waitFor(() => {
      const space = getWorkbenchState().spacesByKey[spaceKey];
      const fileTabs = selectSpaceTabsByKind(space, 'file');
      expect(fileTabs).toHaveLength(1);
      expect(fileTabs[0]?.filePath).toBe('preview.html');
      expect(fileTabs[0]?.viewMode).toBe('diff');
      expect(selectSpaceTabsByKind(space, 'browser')).toHaveLength(0);
    });
    expect(
      within(codePanel).getByTestId('code-browser-diff-view'),
    ).toBeInTheDocument();

    // Switch to src/other.ts while in Diff mode: MUST also stay in Diff mode
    const tsTreeItem = await within(codePanel).findByText('other.ts');
    await user.click(tsTreeItem);

    await waitFor(() => {
      const space = getWorkbenchState().spacesByKey[spaceKey];
      const fileTabs = selectSpaceTabsByKind(space, 'file');
      expect(fileTabs[0]?.filePath).toBe('src/other.ts');
      expect(fileTabs[0]?.viewMode).toBe('diff');
    });
  });

  it('forwards allowedLocalRoot when activating persistent preview-ready chip and clears dead chip when staged browser tab closes', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_wb_preview_lifecycle',
      bot_id: SEED_BOT_IDS.devLead,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      title: '预览就绪清理与安全根透传',
    });
    const spaceKey = botSpaceKey(SEED_BOT_IDS.devLead);
    const wb = getWorkbenchActions();
    wb.activateBotSpace(SEED_BOT_IDS.devLead, 'Dev Lead');
    wb.openSessionTab({
      botId: SEED_BOT_IDS.devLead,
      sessionId: session.id,
      title: session.title,
    });
    const stagedBrowser = wb.openToolTab(
      SEED_BOT_IDS.devLead,
      {
        kind: 'browser',
        title: 'report.html',
        filePath: 'report.html',
        url: 'file:///Users/dev/.ello/bots/bot_dev/workspace/report.html',
        allowedLocalRoot: '/Users/dev/.ello/bots/bot_dev/workspace',
        sessionId: session.id,
      },
      'secondary',
    );
    wb.setStageReadyNotice({
      id: 'stage_local_html_1',
      botId: SEED_BOT_IDS.devLead,
      botName: 'Dev Lead',
      spaceKey,
      tabId: stagedBrowser.id,
      summary: '已打开 report.html',
      targetLabel: 'report.html',
      createdAt: Date.now(),
    });
    wb.dismissStageReadyNotice('stage_local_html_1');

    renderWithProviders(
      <SessionWorkbench
        spaceKey={spaceKey}
        botId={SEED_BOT_IDS.devLead}
        sessionId={session.id}
        onCreateTab={vi.fn()}
      />,
      { route: `/s/${session.id}`, shell: createTestShell(backend) },
    );

    const previewBtn = await screen.findByTestId('pane-header-preview-ready');
    expect(previewBtn).toHaveTextContent('预览就绪 · report.html');

    // Clicking preview-ready reopens/activates browser tab while preserving allowedLocalRoot
    await user.click(previewBtn);
    const spaceAfterClick = getWorkbenchState().spacesByKey[spaceKey];
    const browserTabs = selectSpaceTabsByKind(spaceAfterClick, 'browser');
    expect(
      browserTabs.some(
        (t) => t.allowedLocalRoot === '/Users/dev/.ello/bots/bot_dev/workspace',
      ),
    ).toBe(true);

    // Closing the staged browser tab clears stagePreviewBySpaceKey so dead button disappears
    act(() => {
      wb.closeSpaceTab(spaceKey, stagedBrowser.id);
    });
    await waitFor(() => {
      expect(screen.queryByTestId('pane-header-preview-ready')).toBeNull();
    });
    expect(
      getWorkbenchState().stagePreviewBySpaceKey[spaceKey],
    ).toBeUndefined();
  });
});
