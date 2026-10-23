import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { describe, expect, it } from 'vitest';

import { CommandPalette } from './CommandPalette';

import { getUiState } from '@/store/ui';
import { FakeServer } from '@/testing/fake-server';
import {
  createTestEnv,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

async function open() {
  const server = new FakeServer();
  const { env } = createTestEnv(server);
  await env.registry.get('local')!.client.connect();
  renderWithProviders(
    <>
      <button type="button">打开前的焦点</button>
      <CommandPalette />
    </>,
    { env, route: '/c/local' },
  );
  const before = screen.getByRole('button', { name: '打开前的焦点' });
  before.focus();
  getUiState().openPalette();
  const input = await screen.findByRole('combobox', {
    name: '搜索会话、页面与操作',
  });
  return { server, input, before, user: userEvent.setup() };
}

describe('CommandPalette', () => {
  it('opens focused with combobox/listbox roles and no network requests', async () => {
    const { server, input } = await open();
    await waitFor(() => expect(input).toHaveFocus());
    expect(input).toHaveAttribute('aria-expanded', 'true');
    const list = screen.getByRole('listbox', { name: '结果' });
    expect(input).toHaveAttribute('aria-controls', list.id);
    expect(
      screen.getByRole('dialog', { name: '命令面板' }),
    ).toBeInTheDocument();
    const requested = server.requests.map((request) => request.method);
    expect(requested).not.toContain('session.subscribe');
  });

  it('lists groups in fixed order and has no connection group with one connection', async () => {
    await open();
    // 组有可访问名称（cmdk 以 aria-labelledby 指向组标题）。
    await waitFor(() =>
      expect(
        screen
          .getAllByRole('group')
          .map(
            (group) =>
              group.getAttribute('aria-labelledby') &&
              document.getElementById(group.getAttribute('aria-labelledby')!)
                ?.textContent,
          ),
      ).toEqual(['新建', '前往', '外观']),
    );
  });

  it('filters by query and restores focus on escape', async () => {
    const { input, before, user } = await open();
    await user.type(input, '快捷');
    const options = within(screen.getByRole('listbox')).getAllByRole('option');
    expect(
      options.some((option) => option.textContent?.includes('键盘快捷键')),
    ).toBe(true);
    await user.keyboard('{Escape}');
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    expect(before).toHaveFocus();
  });

  it('opens the shortcuts dialog from its item', async () => {
    const { input, user } = await open();
    await user.type(input, 'shortcuts');
    await user.keyboard('{Enter}');
    await waitFor(() => expect(getUiState().dialog).toBe('shortcuts'));
    expect(getUiState().palette.open).toBe(false);
  });

  it('has no axe violations while open', async () => {
    await open();
    const result = await axe.run(document.body, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations.map((violation) => violation.id)).toEqual([]);
  });
});
