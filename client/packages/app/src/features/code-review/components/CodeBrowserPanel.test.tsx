import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { CodeBrowserPanel } from './CodeBrowserPanel';
import { CodeTreeDrawer } from './CodeTreeDrawer';

import { Composer } from '@/features/session';
import type { TreeNode } from '@/lib/api';
import {
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_FILE = 'python/ello/agents/__init__.py';

function resetStores() {
  getPrefsActions().setLocale('zh-CN');
  resetWorkbenchState();
  getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead);
  getWorkbenchActions().setCodeTreeOpen(false);
  getWorkbenchActions().setCodeFlash(null);
  getComposerDraftsActions().clearComposerChips('s-acl', false);
  getComposerDraftsActions().clearComposerChips('new', false);
  getComposerDraftsActions().clearComposerChips('__new__', false);
}

describe('CodeBrowserPanel', () => {
  beforeEach(() => {
    resetStores();
  });

  it('renders breadcrumb, syntax tokens, and supports free drag-selection to quote lines', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="14"]')).not.toBeNull();
    });

    // Breadcrumb segments
    expect(screen.getByText('__init__.py')).toBeInTheDocument();

    const line14 = region.querySelector('.code-line[data-line="14"]');
    const line18 = region.querySelector('.code-line[data-line="18"]');
    if (!line14 || !line18) throw new Error('missing expected code lines');

    // Drag-select L14 -> L18
    fireEvent.pointerDown(line14, { button: 0 });
    fireEvent.pointerEnter(line18);
    fireEvent.pointerUp(window);

    // Floating glass pill appears with Comment & Quote (no printed shortcuts)
    const toolbar = await screen.findByRole('toolbar', { name: 'L14-18' });
    expect(toolbar.querySelector('kbd')).toBeNull();
    const quoteBtn = within(toolbar).getByRole('button', { name: '引用' });
    expect(quoteBtn.textContent).toBe('引用');

    await user.click(quoteBtn);

    const chips = getComposerDraftsState().composerChips['s-acl'] ?? [];
    expect(chips).toContainEqual({
      id: `file:${SAMPLE_FILE}#L14-18`,
      type: 'file',
      label: '@__init__.py#L14-18',
    });
  });

  it('supports Shift+Click extension and single-line toggle clear', async () => {
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="10"]')).not.toBeNull();
    });

    const line10 = region.querySelector('.code-line[data-line="10"]');
    const line13 = region.querySelector('.code-line[data-line="13"]');
    if (!line10 || !line13) throw new Error('missing code lines');

    fireEvent.pointerDown(line10, { button: 0 });
    fireEvent.pointerUp(window);
    expect(screen.getByRole('toolbar', { name: 'L10' })).toBeInTheDocument();

    // Shift+Click extends selection to L10-13
    fireEvent.pointerDown(line13, { button: 0, shiftKey: true });
    expect(screen.getByRole('toolbar', { name: 'L10-13' })).toBeInTheDocument();

    // Click single line again to select L10, then click L10 again to clear
    fireEvent.pointerDown(line10, { button: 0 });
    fireEvent.pointerUp(window);
    expect(screen.getByRole('toolbar', { name: 'L10' })).toBeInTheDocument();

    fireEvent.pointerDown(line10, { button: 0 });
    expect(screen.queryByRole('toolbar')).toBeNull();
  });

  it('adds and deletes inline code comments and persists to backend', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
      { shell: createTestShell(backend) },
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="20"]')).not.toBeNull();
    });

    // Seeded comment for s-acl exists at L44-48
    expect(await screen.findByText(/这里改成显式白名单后/)).toBeInTheDocument();

    const line20 = region.querySelector('.code-line[data-line="20"]');
    const line22 = region.querySelector('.code-line[data-line="22"]');
    if (!line20 || !line22) throw new Error('missing lines 20-22');

    fireEvent.pointerDown(line20, { button: 0 });
    fireEvent.pointerEnter(line22);
    fireEvent.pointerUp(window);

    await user.click(screen.getByRole('button', { name: '批注' }));
    const editor = screen.getByPlaceholderText('写下批注…');
    await user.type(editor, '请确认这里的异常处理');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(await screen.findByText('请确认这里的异常处理')).toBeInTheDocument();
    expect(
      backend.codeComments.some(
        (c) => c.body === '请确认这里的异常处理' && c.start_line === 20,
      ),
    ).toBe(true);
    // Persisted DB comments render via CommentChipPopover; no duplicate client-side note chip
    expect(
      (getComposerDraftsState().composerChips['s-acl'] ?? []).some(
        (c) => c.type === 'note',
      ),
    ).toBe(false);

    // Delete the newly created comment
    const createdText = screen.getByText('请确认这里的异常处理');
    const createdCard = createdText.closest('[data-note-id]');
    if (!(createdCard instanceof HTMLElement)) {
      throw new Error('missing created comment card');
    }
    await user.click(
      within(createdCard).getByRole('button', { name: '移除批注' }),
    );

    await waitFor(() => {
      expect(screen.queryByText('请确认这里的异常处理')).toBeNull();
    });
  });

  it('toggles right file tree drawer and switches file tab on click', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    await screen.findByRole('region', { name: '__init__.py' });
    expect(screen.queryByRole('navigation', { name: '工作区' })).toBeNull();

    await user.click(screen.getByRole('button', { name: '目录树' }));
    const treeNav = await screen.findByRole('navigation', { name: '工作区' });
    await user.click(
      within(treeNav).getByRole('button', { name: /permissions\.py/ }),
    );

    expect(
      selectFocusedGroupAndTab(
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)],
      )?.tab?.id,
    ).toBe('file:python/ello/agents/permissions.py');
  });

  it('flashes lines when codeFlash targets the current file', async () => {
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    await waitFor(() => {
      expect(region.querySelector('.code-line[data-line="44"]')).not.toBeNull();
    });

    act(() => {
      getWorkbenchActions().setCodeFlash({
        file: SAMPLE_FILE,
        start: 44,
        end: 46,
      });
    });

    await waitFor(() => {
      expect(
        region
          .querySelector('.code-line[data-line="44"]')
          ?.getAttribute('data-flashing'),
      ).toBe('true');
    });
    expect(getWorkbenchState().codeFlash).toBeNull();
  });

  it('renders quiet empty state with Bind working directory action when worktreeId is null (no wrong-repo fallback)', async () => {
    const user = userEvent.setup();
    const onBind = vi.fn();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-unbound"
        worktreeId={null}
        onBindWorktree={onBind}
      />,
    );

    expect(screen.getByTestId('code-browser-unbound')).toBeInTheDocument();
    expect(screen.getByText('当前会话未绑定工作目录')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '绑定工作目录' }));
    expect(onBind).toHaveBeenCalledTimes(1);
  });

  it('supports >5-level deep tree indentation, 24px rows, and monochrome M/A/D badges in CodeTreeDrawer', () => {
    const deepTree: TreeNode[] = [
      {
        name: 'l0',
        path: 'l0',
        kind: 'dir',
        has_children: true,
        ignored: false,
        children: [
          {
            name: 'l1',
            path: 'l0/l1',
            kind: 'dir',
            has_children: true,
            ignored: false,
            children: [
              {
                name: 'l2',
                path: 'l0/l1/l2',
                kind: 'dir',
                has_children: true,
                ignored: false,
                children: [
                  {
                    name: 'l3',
                    path: 'l0/l1/l2/l3',
                    kind: 'dir',
                    has_children: true,
                    ignored: false,
                    children: [
                      {
                        name: 'l4',
                        path: 'l0/l1/l2/l3/l4',
                        kind: 'dir',
                        has_children: true,
                        ignored: false,
                        children: [
                          {
                            name: 'l5',
                            path: 'l0/l1/l2/l3/l4/l5',
                            kind: 'dir',
                            has_children: true,
                            ignored: false,
                            children: [
                              {
                                name: 'deep.ts',
                                path: 'l0/l1/l2/l3/l4/l5/deep.ts',
                                kind: 'file',
                                has_children: false,
                                ignored: false,
                                children: [],
                              },
                            ],
                          },
                        ],
                      },
                    ],
                  },
                ],
              },
            ],
          },
        ],
      },
    ];

    renderWithProviders(
      <CodeTreeDrawer
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        tree={deepTree}
        fileStatuses={new Map([['l0/l1/l2/l3/l4/l5/deep.ts', 'A']])}
        activeFile="l0/l1/l2/l3/l4/l5/deep.ts"
        onSelectFile={() => {}}
      />,
    );

    const deepBtn = screen.getByRole('button', { name: /deep\.ts/ });
    // Depth 6 -> 8 + 6 * 12 = 80px
    expect(deepBtn).toHaveStyle({ paddingLeft: '80px' });
    expect(deepBtn).toHaveAttribute('title', 'l0/l1/l2/l3/l4/l5/deep.ts');
    expect(deepBtn.className).toContain('h-6');
    expect(within(deepBtn).getByText('A')).toHaveAttribute(
      'data-git-status',
      'A',
    );
  });

  it('triggers composer-worktree-trigger and falls back to overlays.requestOpenWorktreePicker when clicking Bind working directory without custom onBindWorktree', async () => {
    const user = userEvent.setup();
    const fakeTrigger = document.createElement('button');
    fakeTrigger.setAttribute('data-testid', 'composer-worktree-trigger');
    const triggerClickSpy = vi.fn();
    fakeTrigger.addEventListener('click', triggerClickSpy);
    document.body.appendChild(fakeTrigger);
    resetOverlaysState();

    try {
      const { unmount } = renderWithProviders(
        <CodeBrowserPanel
          file={SAMPLE_FILE}
          sessionId="s-unbound-default"
          worktreeId={null}
        />,
      );

      await user.click(screen.getByRole('button', { name: '绑定工作目录' }));
      expect(triggerClickSpy).toHaveBeenCalledTimes(1);
      expect(getOverlaysState().openWorktreePickerRequestSeq).toBe(0);

      // When no trigger DOM node exists, falls back to overlays.requestOpenWorktreePicker()
      fakeTrigger.remove();
      unmount();
      renderWithProviders(
        <CodeBrowserPanel
          file={SAMPLE_FILE}
          sessionId="s-unbound-default-2"
          worktreeId={null}
        />,
      );
      await user.click(screen.getByRole('button', { name: '绑定工作目录' }));
      expect(getOverlaysState().openWorktreePickerRequestSeq).toBe(1);
    } finally {
      resetOverlaysState();
      fakeTrigger.remove();
    }
  });

  it('focuses scroll container on line pointerDown so keyboard C opens inline comment editor and Cmd+L quotes lines', async () => {
    const backend = new FakeBackend();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
      { shell: createTestShell(backend) },
    );

    const region = await screen.findByRole('region', { name: '__init__.py' });
    const line10 = await waitFor(() => {
      const el = region.querySelector<HTMLElement>(
        '.code-line[data-line="10"]',
      );
      if (!el) throw new Error('line 10 not rendered');
      return el;
    });

    fireEvent.pointerDown(line10, { button: 0 });
    fireEvent.pointerUp(window);

    // Keyboard 'c' immediately opens inline comment composer
    fireEvent.keyDown(document.activeElement ?? region, { key: 'c' });
    const commentBox = await screen.findByPlaceholderText('写下批注…');
    expect(commentBox).toBeInTheDocument();

    // Cancel comment box via Escape on the textarea, select line 11, and test Meta+L quoting into composer chips
    fireEvent.keyDown(commentBox, { key: 'Escape' });
    const line11 = region.querySelector<HTMLElement>(
      '.code-line[data-line="11"]',
    );
    if (!line11) throw new Error('line 11 not rendered');
    fireEvent.pointerDown(line11, { button: 0 });
    fireEvent.pointerUp(window);
    fireEvent.keyDown(document.activeElement ?? region, {
      key: 'l',
      metaKey: true,
    });
    await waitFor(() => {
      const chips = getComposerDraftsState().composerChips['s-acl'] ?? [];
      expect(chips.some((c) => c.id === `file:${SAMPLE_FILE}#L11`)).toBe(true);
    });
  });

  it('supports Contents (rg) search with Case Sensitive and Whole Word toggles and jumps to line on click', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    await screen.findByRole('region', { name: '__init__.py' });

    await user.click(screen.getByRole('button', { name: '全文搜索' }));
    const drawer = await screen.findByRole('navigation', { name: '工作区' });
    const searchInput = within(drawer).getByPlaceholderText(/rg 全文检索/);

    await user.type(searchInput, 'permission');
    expect(await within(drawer).findByText(/处匹配/)).toBeInTheDocument();

    const caseBtn = within(drawer).getByRole('button', { name: '区分大小写' });
    await user.click(caseBtn);
    expect(caseBtn).toHaveAttribute('aria-pressed', 'true');

    const wholeWordBtn = within(drawer).getByRole('button', {
      name: '全词匹配',
    });
    await user.click(wholeWordBtn);
    expect(wholeWordBtn).toHaveAttribute('aria-pressed', 'true');

    await user.clear(searchInput);
    await user.type(searchInput, 'PermissionMode');
    await within(drawer).findByText(/StrEnum/);
    const hitButtons = within(drawer)
      .getAllByRole('button')
      .filter((btn) => btn.textContent.includes('StrEnum'));
    expect(hitButtons.length).toBeGreaterThan(0);
    const firstHit = hitButtons[0];
    if (!firstHit) throw new Error('missing search hit button');
    await user.click(firstHit);

    await waitFor(() => {
      expect(
        selectFocusedGroupAndTab(
          getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)],
        )?.tab?.id,
      ).toBe('file:python/ello/agents/permissions.py');
    });
  });

  it('switches to Diff mode with single merged top toolbar (no duplicate file header), inline hunk header actions, and inline CodeCommentCard review', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        panelWidthOverride={960}
      />,
      { shell: createTestShell(backend) },
    );

    const diffTab = await screen.findByTestId('code-browser-mode-diff');
    await user.click(diffTab);

    const diffViewer = await screen.findByTestId('code-browser-pierre-diff');
    expect(diffViewer).toHaveAttribute('data-diff-style', 'unified');
    // Embedded PierreDiffViewer hides duplicate file path header and floating HunkActionStrip
    expect(
      within(diffViewer).queryByTestId('diff-standalone-header'),
    ).toBeNull();
    expect(within(diffViewer).queryByTestId('diff-hunk-actions')).toBeNull();

    // Toggle to Split view and back via the single merged top toolbar
    const layoutToggle = screen.getByTestId('code-browser-diff-layout-toggle');
    await user.click(within(layoutToggle).getByTestId('diff-mode-split'));
    expect(diffViewer).toHaveAttribute('data-diff-style', 'split');
    await user.click(within(layoutToggle).getByTestId('diff-mode-unified'));
    expect(diffViewer).toHaveAttribute('data-diff-style', 'unified');

    // Select an addition line in Diff mode and add an inline CodeCommentCard
    const addRow = diffViewer.querySelector<HTMLElement>(
      'tr[data-diff-line="add"]',
    );
    if (!addRow) throw new Error('missing diff add row');
    fireEvent.click(addRow);

    await user.click(screen.getByRole('button', { name: '批注' }));
    const editor = screen.getByPlaceholderText('写下批注…');
    await user.type(editor, 'Diff 行内审阅意见');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(await screen.findByText('Diff 行内审阅意见')).toBeInTheDocument();

    // Select a deletion line in Diff mode, open inline comment editor on deletions side, and save
    const delRow = diffViewer.querySelector<HTMLElement>(
      'tr[data-diff-line="del"]',
    );
    if (!delRow) throw new Error('missing diff del row');
    fireEvent.click(delRow);

    await user.click(screen.getByRole('button', { name: '批注' }));
    const delEditor = await screen.findByPlaceholderText('写下批注…');
    expect(delEditor).toBeVisible();
    await user.type(delEditor, '删除行批注回显验证');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(await screen.findByText('删除行批注回显验证')).toBeInTheDocument();
    expect(
      backend.codeComments.some(
        (c) => c.body === '删除行批注回显验证' && c.side === 'old',
      ),
    ).toBe(true);

    // Hunk-level Stage -> Unstage -> Discard against FakeBackend
    await user.click(
      within(diffViewer).getByRole('button', { name: '暂存变更块 #1' }),
    );
    await waitFor(() => {
      expect(
        within(diffViewer).getByRole('button', { name: '取消暂存变更块 #1' }),
      ).toBeInTheDocument();
    });

    await user.click(
      within(diffViewer).getByRole('button', { name: '取消暂存变更块 #1' }),
    );
    await waitFor(() => {
      expect(
        within(diffViewer).getByRole('button', { name: '暂存变更块 #1' }),
      ).toBeInTheDocument();
    });

    await user.click(
      within(diffViewer).getByRole('button', { name: '丢弃变更块 #1' }),
    );
    await waitFor(() => {
      expect(
        within(diffViewer).getByTestId('diff-empty-placeholder'),
      ).toBeInTheDocument();
    });
  });

  it('auto-hides Split diff toggle below 760px and opens CodeTreeDrawer as overlay below 820px (closing on file select)', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="diff"
        panelWidthOverride={720}
      />,
      { shell: createTestShell(backend) },
    );

    const diffViewer = await screen.findByTestId('code-browser-pierre-diff');
    expect(screen.queryByTestId('code-browser-diff-layout-toggle')).toBeNull();
    expect(diffViewer).toHaveAttribute('data-diff-style', 'unified');
    expect(screen.queryByTestId('diff-mode-split')).toBeNull();

    // Opening file tree below 820px uses overlay drawer and auto-closes upon selecting a file
    await user.click(screen.getByRole('button', { name: '目录树' }));
    const drawer = await screen.findByTestId('code-tree-drawer');
    expect(drawer).toHaveAttribute('data-drawer-layout', 'overlay');

    await user.click(
      within(drawer).getByRole('button', { name: /permissions\.py/ }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('code-tree-drawer')).toBeNull();
    });
  });

  it('stages draft code comments locally without calling POST /v1/code-comments until session creation and serializes multi-line selection quotes into structured start_line/end_line segments', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const onSubmit = vi.fn();

    renderWithProviders(
      <div>
        <CodeBrowserPanel
          file={SAMPLE_FILE}
          sessionId={null}
          worktreeId={SEED_WORKTREE_IDS.elloMain}
        />
        <Composer
          sessionId={null}
          defaultWorktreeId={SEED_WORKTREE_IDS.elloMain}
          onSubmit={onSubmit}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    // __new__ must never have pre-seeded @dev-lead mock chips
    expect(getComposerDraftsState().composerChips['__new__'] ?? []).toEqual([]);

    const region = await screen.findByRole('region', { name: '__init__.py' });
    const line14 = await waitFor(() => {
      const el = region.querySelector<HTMLElement>(
        '.code-line[data-line="14"]',
      );
      if (!el) throw new Error('missing line 14');
      return el;
    });
    const line16 = region.querySelector<HTMLElement>(
      '.code-line[data-line="16"]',
    );
    if (!line16) throw new Error('missing line 16');

    // 1. Add a code comment while sessionId is null -> staged locally (ZERO POST /v1/code-comments that would 422 on real backend!)
    fireEvent.pointerDown(line14, { button: 0 });
    fireEvent.pointerUp(window);
    await user.click(screen.getByRole('button', { name: '批注' }));
    const editor = screen.getByPlaceholderText('写下批注…');
    await user.type(editor, '无会话草稿态代码批注');
    await user.click(screen.getByRole('button', { name: '保存' }));

    expect(
      backend.requests.filter(
        (req) => req.method === 'POST' && req.path === '/v1/code-comments',
      ),
    ).toHaveLength(0);
    expect(screen.getByText('无会话草稿态代码批注')).toBeInTheDocument();

    // 2. Also quote multi-line range L14-16 via Quote button
    fireEvent.pointerDown(line14, { button: 0 });
    fireEvent.pointerEnter(line16);
    fireEvent.pointerUp(window);
    await user.click(screen.getByRole('button', { name: '引用' }));

    // 3. Send button is enabled even without editor text and emits structured start_line/end_line + draftCodeComments
    const sendBtn = await waitFor(() => {
      const btn = screen.getByRole('button', { name: '发送' });
      expect(btn).toBeEnabled();
      return btn;
    });
    await user.click(sendBtn);

    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [submittedText, , submittedMeta] = onSubmit.mock.calls[0] as [
      string,
      unknown,
      {
        codeCommentIds?: string[];
        draftCodeComments?: Array<{
          file_path: string;
          start_line: number;
          end_line: number;
          body: string;
        }>;
        apiSegments?: Array<Record<string, unknown>>;
      },
    ];
    expect(submittedText).toContain(`@${SAMPLE_FILE}#L14-L16`);
    expect(submittedMeta.codeCommentIds).toBeUndefined();
    expect(submittedMeta.draftCodeComments).toEqual([
      expect.objectContaining({
        file_path: SAMPLE_FILE,
        start_line: 14,
        end_line: 14,
        body: '无会话草稿态代码批注',
      }),
    ]);
    expect(submittedMeta.apiSegments).toEqual([
      {
        type: 'file',
        path: SAMPLE_FILE,
        start_line: 14,
        end_line: 16,
      },
    ]);
  });

  it('auto-switches from clean uncommitted tree to branch diff (base...HEAD) and exposes 3-scope switcher', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/git/status')) {
        return new Response(
          JSON.stringify({
            worktree_id: SEED_WORKTREE_IDS.elloMain,
            branch: 'feat/demo',
            ahead: 2,
            behind: 0,
            staged: [],
            unstaged: [],
            untracked: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/git/diff')) {
        const parsed = new URL(url, 'http://127.0.0.1');
        const scope = parsed.searchParams.get('scope') ?? 'uncommitted';
        if (scope === 'branch') {
          return new Response(
            JSON.stringify({
              worktree_id: SEED_WORKTREE_IDS.elloMain,
              scope: 'branch',
              base_ref: 'dev',
              files: [
                {
                  path: SAMPLE_FILE,
                  status: 'modified',
                  added: 2,
                  deleted: 1,
                  is_binary: false,
                  hunks: [
                    {
                      old_start: 1,
                      old_count: 1,
                      new_start: 1,
                      new_count: 2,
                      header: '@@ -1,1 +1,2 @@',
                      lines: [
                        { kind: 'del', old_line: 1, text: 'old_val = 1' },
                        { kind: 'add', new_line: 1, text: 'new_val = 2' },
                        { kind: 'add', new_line: 2, text: 'extra = 3' },
                      ],
                    },
                  ],
                },
              ],
              total_added: 2,
              total_deleted: 1,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({
            worktree_id: SEED_WORKTREE_IDS.elloMain,
            scope,
            base_ref: 'dev',
            files: [],
            total_added: 0,
            total_deleted: 0,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (!origFetch) {
        throw new Error('missing origFetch');
      }
      return origFetch(input, init);
    };

    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="diff"
      />,
      { shell },
    );

    const panel = await screen.findByTestId('code-browser-panel');
    await waitFor(() => {
      expect(panel).toHaveAttribute('data-diff-scope', 'branch');
    });
    expect(screen.getByTestId('diff-scope-branch')).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(screen.getByTestId('diff-scope-branch')).toHaveTextContent(
      '分支累计 (dev...HEAD)',
    );

    // User can explicitly switch to latest_turn and uncommitted
    await user.click(screen.getByTestId('diff-scope-latest_turn'));
    expect(panel).toHaveAttribute('data-diff-scope', 'latest_turn');
    await user.click(screen.getByTestId('diff-scope-uncommitted'));
    expect(panel).toHaveAttribute('data-diff-scope', 'uncommitted');
  });

  it('auto-collapses permanent file tree below 560px into a compact top-bar file dropdown selector', async () => {
    const user = userEvent.setup();
    const onNavigateFile = vi.fn();
    getWorkbenchActions().setCodeTreeOpen(true);

    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        panelWidthOverride={520}
        onNavigateFile={onNavigateFile}
      />,
    );

    const panel = await screen.findByTestId('code-browser-panel');
    expect(panel).toHaveAttribute('data-compact-pane', 'true');
    // Left permanent tree drawer is hidden under <560px
    expect(screen.queryByRole('navigation', { name: '工作区' })).toBeNull();

    const trigger = screen.getByTestId('code-compact-file-dropdown-trigger');
    await user.click(trigger);
    const dropdown = await screen.findByTestId('code-compact-file-dropdown');
    const options = within(dropdown).getAllByTestId('code-compact-file-option');
    expect(options.length).toBeGreaterThan(0);

    const targetOption =
      options.find((el) => el.getAttribute('data-file-path') !== SAMPLE_FILE) ??
      options[0];
    if (!targetOption) {
      throw new Error('expected at least one compact file option');
    }
    const targetPath = targetOption.getAttribute('data-file-path');
    await user.click(targetOption);

    expect(onNavigateFile).toHaveBeenCalledWith(targetPath, {
      preserveDiff: false,
    });
    await waitFor(() => {
      expect(screen.queryByTestId('code-compact-file-dropdown')).toBeNull();
    });
  });

  it('keeps 480px narrow Diff toolbar overflow-free by hiding single-mode layout toggle and DiffStats, collapsing secondary actions, and preserving Diff mode on file switch', async () => {
    const user = userEvent.setup();
    const onNavigateFile = vi.fn();

    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="diff"
        panelWidthOverride={480}
        onNavigateFile={onNavigateFile}
      />,
    );

    const panel = await screen.findByTestId('code-browser-panel');
    expect(panel).toHaveAttribute('data-compact-pane', 'true');

    // !canSplitDiff (480px < 760px) hides redundant single-button Unified layout toggle
    expect(screen.queryByTestId('code-browser-diff-layout-toggle')).toBeNull();
    // Secondary actions collapse behind compact overflow trigger
    expect(
      screen.getByTestId('code-compact-actions-trigger'),
    ).toBeInTheDocument();
    // File dropdown trigger maintains readable min-width
    const trigger = screen.getByTestId('code-compact-file-dropdown-trigger');
    expect(trigger.className).toContain('min-w-[110px]');

    await user.click(trigger);
    const dropdown = await screen.findByTestId('code-compact-file-dropdown');
    const options = within(dropdown).getAllByTestId('code-compact-file-option');
    const nextOption =
      options.find((el) => el.getAttribute('data-file-path') !== SAMPLE_FILE) ??
      options[0];
    if (!nextOption) {
      throw new Error('expected compact diff file option');
    }
    const nextPath = nextOption.getAttribute('data-file-path');
    await user.click(nextOption);

    expect(onNavigateFile).toHaveBeenCalledWith(nextPath, {
      preserveDiff: true,
    });
  });

  it('auto-selects first branch changed file in diff mode, never hijacks unchanged file in code mode, and formats 40-char SHA vs slash branch base_ref cleanly', async () => {
    const mockGitFetch = (baseRef: string, branchFilePath: string) => {
      const backend = new FakeBackend();
      const shell = createTestShell(backend);
      const origFetch = shell.shellOptions.fetch;
      shell.shellOptions.fetch = async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        if (url.includes('/git/status')) {
          return new Response(
            JSON.stringify({
              worktree_id: SEED_WORKTREE_IDS.elloMain,
              branch: 'feat/demo',
              ahead: 1,
              behind: 0,
              staged: [],
              unstaged: [],
              untracked: [],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/git/diff')) {
          const parsed = new URL(url, 'http://127.0.0.1');
          const scope = parsed.searchParams.get('scope') ?? 'uncommitted';
          if (scope === 'branch') {
            return new Response(
              JSON.stringify({
                worktree_id: SEED_WORKTREE_IDS.elloMain,
                scope: 'branch',
                base_ref: baseRef,
                files: [
                  {
                    path: branchFilePath,
                    status: 'modified',
                    added: 1,
                    deleted: 1,
                    is_binary: false,
                    hunks: [
                      {
                        old_start: 1,
                        old_count: 1,
                        new_start: 1,
                        new_count: 1,
                        header: '@@ -1,1 +1,1 @@',
                        lines: [
                          { kind: 'del', old_line: 1, text: 'old = 1' },
                          { kind: 'add', new_line: 1, text: 'new = 2' },
                        ],
                      },
                    ],
                  },
                ],
                total_added: 1,
                total_deleted: 1,
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            );
          }
          return new Response(
            JSON.stringify({
              worktree_id: SEED_WORKTREE_IDS.elloMain,
              scope,
              base_ref: baseRef,
              files: [],
              total_added: 0,
              total_deleted: 0,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (!origFetch) throw new Error('missing origFetch');
        return origFetch(input, init);
      };
      return shell;
    };

    // 1. defaultViewMode="diff" auto-switches to branch and navigates to first branch changed file with preserveDiff=true,
    //    shortening 40-char hex SHA in button text while keeping full 40-char SHA in title.
    const fullSha = '1224078666a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5';
    const onNavigateDiff = vi.fn();
    const { unmount: unmountDiff } = renderWithProviders(
      <CodeBrowserPanel
        file="README.md"
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="diff"
        panelWidthOverride={900}
        onNavigateFile={onNavigateDiff}
      />,
      { shell: mockGitFetch(fullSha, SAMPLE_FILE) },
    );

    const diffPanel = await screen.findByTestId('code-browser-panel');
    await waitFor(() => {
      expect(diffPanel).toHaveAttribute('data-diff-scope', 'branch');
    });
    expect(onNavigateDiff).toHaveBeenCalledWith(SAMPLE_FILE, {
      preserveDiff: true,
    });
    const shaBranchBtn = screen.getByTestId('diff-scope-branch');
    expect(shaBranchBtn).toHaveTextContent('分支累计 (1224078...HEAD)');
    expect(shaBranchBtn).toHaveAttribute(
      'title',
      `分支累计变更 (${fullSha}...HEAD)`,
    );
    unmountDiff();

    // 2. defaultViewMode="code" opening an unchanged file MUST NOT hijack navigation
    const onNavigateCode = vi.fn();
    const { unmount: unmountCode } = renderWithProviders(
      <CodeBrowserPanel
        file="README.md"
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="code"
        panelWidthOverride={900}
        onNavigateFile={onNavigateCode}
      />,
      { shell: mockGitFetch(fullSha, SAMPLE_FILE) },
    );

    const codePanel = await screen.findByTestId('code-browser-panel');
    await waitFor(() => {
      expect(codePanel).toHaveAttribute('data-diff-scope', 'branch');
    });
    expect(onNavigateCode).not.toHaveBeenCalled();
    unmountCode();

    // 3. Long slash-containing branch ref stays untruncated in label text and title, clipped only via CSS truncate class
    const slashRef = 'origin/feat/ux-ax-denoise';
    renderWithProviders(
      <CodeBrowserPanel
        file={SAMPLE_FILE}
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
        defaultViewMode="diff"
        panelWidthOverride={900}
      />,
      { shell: mockGitFetch(slashRef, SAMPLE_FILE) },
    );

    const slashPanel = await screen.findByTestId('code-browser-panel');
    await waitFor(() => {
      expect(slashPanel).toHaveAttribute('data-diff-scope', 'branch');
    });
    const slashBranchBtn = screen.getByTestId('diff-scope-branch');
    expect(slashBranchBtn).toHaveTextContent(`分支累计 (${slashRef}...HEAD)`);
    expect(slashBranchBtn).toHaveAttribute(
      'title',
      `分支累计变更 (${slashRef}...HEAD)`,
    );
    expect(slashBranchBtn.querySelector('span')?.className).toContain(
      'max-w-[140px]',
    );
    expect(slashBranchBtn.querySelector('span')?.className).toContain(
      'truncate',
    );
  });
});
