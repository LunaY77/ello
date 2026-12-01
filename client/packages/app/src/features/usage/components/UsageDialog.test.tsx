import { fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { UsageDialog } from './UsageDialog';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('UsageDialog FinOps (Cost / Tokens / Limits)', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getUiState().openDialog('usage');
  });

  it('highlights Prompt Cache Savings USD, daily trend chart, and switches Cost / Tokens / Limits + time ranges', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<UsageDialog />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('用量与成本分析')).toBeInTheDocument();
    expect(within(dialog).getByText('Prompt Cache 节省')).toBeInTheDocument();
    expect(
      within(dialog).getByRole('img', { name: '每日费用与缓存节省趋势' }),
    ).toBeInTheDocument();

    // Switch time range to 30d -> figures scale up
    const range30d = within(dialog).getByRole('button', { name: '30 天' });
    await user.click(range30d);
    expect(range30d).toHaveAttribute('aria-pressed', 'true');

    // Filter by Harness = claude
    await user.selectOptions(
      within(dialog).getByLabelText('按引擎筛选'),
      'claude',
    );
    expect(within(dialog).getByText('Claude Opus 5.5')).toBeInTheDocument();
    expect(within(dialog).queryByText('GPT-5.5 Codex')).toBeNull();

    // Switch to Tokens view via keyboard shortcut T -> 4 categories present
    fireEvent.keyDown(window, { key: 't' });
    expect(
      await within(dialog).findByText('四类 Token 构成'),
    ).toBeInTheDocument();
    expect(within(dialog).getAllByText('输入').length).toBeGreaterThan(0);
    expect(within(dialog).getAllByText('输出').length).toBeGreaterThan(0);
    expect(within(dialog).getAllByText('缓存读取').length).toBeGreaterThan(0);
    expect(within(dialog).getAllByText('缓存写入').length).toBeGreaterThan(0);

    // Switch to Limits view via keyboard shortcut L -> fully localized in zh-CN
    fireEvent.keyDown(window, { key: 'l' });
    expect(
      await within(dialog).findByText('引擎配额与速率窗口'),
    ).toBeInTheDocument();
    expect(within(dialog).getByText('5 小时滚动窗口')).toBeInTheDocument();
    expect(
      within(dialog).getByText('已用 42% 套餐突发配额'),
    ).toBeInTheDocument();
    expect(within(dialog).queryByText('5-hour rolling window')).toBeNull();
  });

  it('renders clean empty state with reset action when filters match no models', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<UsageDialog />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');
    await within(dialog).findByRole('option', { name: '@daily-brief' });
    await user.selectOptions(
      within(dialog).getByLabelText('按 Bot 筛选'),
      'daily-brief',
    );
    await user.selectOptions(
      within(dialog).getByLabelText('按引擎筛选'),
      'claude',
    );

    expect(
      await within(dialog).findByText('当前筛选条件下无用量记录'),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: '重置筛选' }));
    expect(
      await within(dialog).findByText('Prompt Cache 节省'),
    ).toBeInTheDocument();
  });
});
