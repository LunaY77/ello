import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { SoulCard } from './SoulCard';

import { getPrefsActions } from '@/store/prefs';
import { patchWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('SoulCard', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    patchWorkbenchState({ soulMode: 'read' });
  });

  it('renders in Read mode by default with Streamdown markdown and saved status', async () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard botId={bot.id} />, {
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
    expect(await screen.findByText(/开发负责人/)).toBeInTheDocument();
  });

  it('switches to Edit mode, marks dirty on edit, and saves on Cmd+S', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard botId={bot.id} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText(/开发负责人/);
    await user.click(screen.getByRole('button', { name: '编辑' }));
    const editor = screen.getByRole('textbox', { name: 'SOUL.md' });
    expect(editor).toHaveValue(backend.souls[bot.id]);

    await user.clear(editor);
    await user.type(editor, '# Updated Soul');

    expect(
      screen.getByRole('button', { name: '未保存 · 保存' }),
    ).toBeInTheDocument();

    await user.keyboard('{Meta>}s{/Meta}');

    await waitFor(() => {
      expect(backend.souls[bot.id]).toBe('# Updated Soul');
    });
    expect(screen.getByText('已保存')).toBeInTheDocument();
  });

  it('auto-saves dirty edits when switching back from Edit to Read mode', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(<SoulCard botId={bot.id} />, {
      shell: createTestShell(backend),
    });

    await screen.findByText(/开发负责人/);
    await user.click(screen.getByRole('button', { name: '编辑' }));
    const editor = screen.getByRole('textbox', { name: 'SOUL.md' });
    await user.clear(editor);
    await user.type(editor, '# Auto Saved Soul');

    await user.click(screen.getByRole('button', { name: '阅读' }));

    await waitFor(() => {
      expect(backend.souls[bot.id]).toBe('# Auto Saved Soul');
    });
    expect(screen.getByText('Auto Saved Soul')).toBeInTheDocument();
  });

  it('renders optional popout button and invokes callback', async () => {
    const user = userEvent.setup();
    const onPopout = vi.fn();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(
      <SoulCard botId={bot.id} popout onPopout={onPopout} />,
      {
        shell: createTestShell(backend),
      },
    );

    await user.click(screen.getByRole('button', { name: '在新标签页中打开' }));
    expect(onPopout).toHaveBeenCalledTimes(1);
  });
});
