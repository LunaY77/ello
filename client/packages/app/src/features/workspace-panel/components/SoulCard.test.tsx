import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { SoulCard } from './SoulCard';

import { getPrefsState } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('SoulCard', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    useUiStore.setState({ soulMode: 'read' });
  });

  it('renders in Read mode by default with Streamdown markdown and saved status', () => {
    const backend = new FakeBackend();
    const bot = backend.workbench.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard bot={bot} />, {
      shell: createTestShell(backend),
    });

    expect(screen.getByText('SOUL.md')).toBeInTheDocument();
    expect(screen.getByText('已保存')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '阅读' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(screen.getByRole('button', { name: '编辑' })).toHaveAttribute(
      'aria-pressed',
      'false',
    );
    expect(screen.getByText('你是这个仓库的开发负责人。')).toBeInTheDocument();
  });

  it('switches to Edit mode, marks dirty on edit, and saves on Cmd+S', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.workbench.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard bot={bot} />, {
      shell: createTestShell(backend),
    });

    await user.click(screen.getByRole('button', { name: '编辑' }));
    const editor = screen.getByRole('textbox', { name: 'SOUL.md' });
    expect(editor).toHaveValue(bot.soul);

    await user.clear(editor);
    await user.type(editor, '# Updated Soul');

    expect(
      screen.getByRole('button', { name: '未保存 · 保存' }),
    ).toBeInTheDocument();

    await user.keyboard('{Meta>}s{/Meta}');

    await waitFor(() => {
      expect(backend.workbench.bots[0]?.soul).toBe('# Updated Soul');
    });
    expect(screen.getByText('已保存')).toBeInTheDocument();
  });

  it('auto-saves dirty edits when switching back from Edit to Read mode', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.workbench.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard bot={bot} />, {
      shell: createTestShell(backend),
    });

    await user.click(screen.getByRole('button', { name: '编辑' }));
    const editor = screen.getByRole('textbox', { name: 'SOUL.md' });
    await user.clear(editor);
    await user.type(editor, '# Auto Saved Soul');

    await user.click(screen.getByRole('button', { name: '阅读' }));

    await waitFor(() => {
      expect(backend.workbench.bots[0]?.soul).toBe('# Auto Saved Soul');
    });
    expect(screen.getByText('Auto Saved Soul')).toBeInTheDocument();
  });

  it('renders optional popout button and invokes callback', async () => {
    const user = userEvent.setup();
    const onPopout = vi.fn();
    const backend = new FakeBackend();
    const bot = backend.workbench.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard bot={bot} popout onPopout={onPopout} />, {
      shell: createTestShell(backend),
    });

    await user.click(screen.getByRole('button', { name: '在新标签页中打开' }));
    expect(onPopout).toHaveBeenCalledTimes(1);
  });
});
