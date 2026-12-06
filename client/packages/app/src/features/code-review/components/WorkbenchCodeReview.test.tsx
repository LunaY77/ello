import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { CodeBrowserPanel } from './CodeBrowserPanel';
import { WorkspaceDiffPanel } from './WorkspaceDiffPanel';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('WorkspaceDiffPanel 5-scope, Split view, Hide test files & Git actions', () => {
  beforeEach(() => {
    HTMLElement.prototype.hasPointerCapture = () => false;
    HTMLElement.prototype.releasePointerCapture = () => undefined;
    HTMLElement.prototype.scrollIntoView = () => undefined;
    getPrefsState().setLocale('zh-CN');
    getUiState().setCodeTreeOpen(false);
    getUiState().setCodeFlash(null);
  });

  it('switches across 5 scopes, filters test files, toggles Split view, and shows Strip AI Co-Authored-By checked by default', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: 'Diff 5-scope test',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });

    renderWithProviders(<WorkspaceDiffPanel sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('2 个文件');

    // Switch scope to Uncommitted via Radix Select -> includes python/tests/test_permissions.py
    const scopeTrigger = screen.getByRole('combobox', { name: '变更作用域' });
    await user.click(scopeTrigger);
    await user.click(await screen.findByRole('option', { name: '未提交' }));
    expect(
      await screen.findByText('python/tests/test_permissions.py'),
    ).toBeInTheDocument();

    // Toggle Hide test files -> test file hidden
    await user.click(screen.getByRole('button', { name: '隐藏测试' }));
    expect(screen.queryByText('python/tests/test_permissions.py')).toBeNull();
    expect(screen.getByText('已隐藏 1 个测试文件')).toBeInTheDocument();

    // Switch to Turn & Commits scopes
    await user.click(scopeTrigger);
    await user.click(await screen.findByRole('option', { name: '指定轮次' }));
    expect(screen.getByLabelText('指定轮次')).toBeInTheDocument();
    await user.click(scopeTrigger);
    await user.click(await screen.findByRole('option', { name: '指定提交' }));
    expect(screen.getByLabelText('指定提交')).toBeInTheDocument();

    // Switch to Split layout
    await user.click(screen.getByRole('button', { name: '并排' }));
    expect(document.querySelector('[data-diff-layout="split"]')).not.toBeNull();

    // Open collapsible file tree
    await user.click(screen.getByRole('button', { name: '变更文件树' }));
    expect(
      screen.getByRole('navigation', { name: '变更文件树' }),
    ).toBeInTheDocument();

    // Stage file & open Commit/Merge popover -> Strip AI Co-Authored-By checked by default
    const firstStageBtn = screen.getAllByRole('button', { name: '暂存' })[0];
    if (!firstStageBtn) throw new Error('missing stage button');
    await user.click(firstStageBtn);
    await user.click(screen.getByRole('button', { name: /提交与合并/ }));
    const stripCheckbox = await screen.findByRole('checkbox', {
      name: /剥离 AI Co-Authored-By/,
    });
    expect(stripCheckbox).toHaveAttribute('aria-checked', 'true');

    await user.type(
      within(screen.getByRole('dialog')).getByPlaceholderText(/feat\(app\)/),
      'feat(agents): enforce allowlist',
    );
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', { name: '提交' }),
    );
  });
});

describe('CodeBrowserPanel lazy directory tree & rg Contents search', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getUiState().setCodeTreeOpen(false);
    getUiState().setCodeFlash(null);
  });

  it('supports Contents (rg) search with Case Sensitive and Whole Word toggles and jumps to line on click', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <CodeBrowserPanel
        file="python/ello/agents/__init__.py"
        sessionId="s-acl"
        worktreeId={SEED_WORKTREE_IDS.elloMain}
      />,
    );

    await screen.findByRole('region', { name: '__init__.py' });

    // Click Contents search icon button in toolbar
    await user.click(screen.getByRole('button', { name: '全文搜索' }));
    const drawer = await screen.findByRole('navigation', { name: '工作区' });
    const searchInput = within(drawer).getByPlaceholderText(/rg 全文检索/);

    // Case-insensitive search for "permission" hits multiple lines
    await user.type(searchInput, 'permission');
    expect(await within(drawer).findByText(/处匹配/)).toBeInTheDocument();

    // Toggle Case Sensitive -> lowercase "permission" matches fewer/specific entries
    const caseBtn = within(drawer).getByRole('button', { name: '区分大小写' });
    await user.click(caseBtn);
    expect(caseBtn).toHaveAttribute('aria-pressed', 'true');

    // Toggle Whole Word
    const wholeWordBtn = within(drawer).getByRole('button', {
      name: '全词匹配',
    });
    await user.click(wholeWordBtn);
    expect(wholeWordBtn).toHaveAttribute('aria-pressed', 'true');

    // Search exact symbol PermissionMode and click hit in permissions.py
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
      expect(getUiState().activeTab).toBe(
        'file:python/ello/agents/permissions.py',
      );
    });
  });
});
