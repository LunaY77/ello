import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { CodeBrowserPanel } from './CodeBrowserPanel';

import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';
import { SEED_WORKTREE_IDS } from '@/testing/fake-seed';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('CodeBrowserPanel lazy directory tree & rg Contents search', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getWorkbenchActions().setCodeTreeOpen(false);
    getWorkbenchActions().setCodeFlash(null);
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
      expect(getWorkbenchState().activeTab).toBe(
        'file:python/ello/agents/permissions.py',
      );
    });
  });
});
