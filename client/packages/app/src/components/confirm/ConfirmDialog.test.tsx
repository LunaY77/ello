import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { confirm } from './confirm-store';
import { ConfirmDialog } from './ConfirmDialog';

import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('ConfirmDialog', () => {
  it('focuses cancel first so a stray Enter does not confirm', async () => {
    renderWithProviders(<ConfirmDialog />);
    const result = confirm({
      title: '删除会话“修复登录”',
      body: '删除后无法恢复。',
      confirmLabel: '删除',
      destructive: true,
    });
    const cancel = await screen.findByRole('button', { name: '取消' });
    await waitFor(() => expect(cancel).toHaveFocus());
    await userEvent.setup().keyboard('{Enter}');
    await expect(result).resolves.toBe(false);
  });

  it('resolves true when confirmed', async () => {
    renderWithProviders(<ConfirmDialog />);
    const result = confirm({
      title: '回退',
      body: '原会话保持不变。',
      confirmLabel: '回退',
    });
    await userEvent
      .setup()
      .click(await screen.findByRole('button', { name: '回退' }));
    await expect(result).resolves.toBe(true);
  });
});
