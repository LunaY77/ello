import { act, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { SettingsDialog } from './SettingsDialog';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('SettingsDialog workbench tabs', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('dark');
    getPrefsState().setAccent('indigo');
    getPrefsState().setNotification('enabled', true);
    getUiState().openDialog(null);
  });

  it('switches General controls and updates notification preference', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SettingsDialog />);
    act(() => {
      getUiState().openSettings('general');
    });

    const notifSwitch = await screen.findByRole('switch', { name: '系统通知' });
    expect(notifSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(notifSwitch);
    expect(getPrefsState().notifications.enabled).toBe(false);

    const turboBtn = screen.getByRole('button', { name: 'Turbo' });
    await user.click(turboBtn);
    expect(turboBtn).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByText('自动执行')).toBeInTheDocument();
  });

  it('updates theme wireframe, accent orb, and switches locale zh-CN <-> en', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SettingsDialog />);
    act(() => {
      getUiState().openSettings('appearance');
    });

    const lightBtn = await screen.findByRole('button', { name: '浅色' });
    await user.click(lightBtn);
    expect(getPrefsState().theme).toBe('light');

    const jadeBtn = screen.getByRole('button', { name: 'Jade' });
    await user.click(jadeBtn);
    expect(getPrefsState().accent).toBe('jade');

    await user.click(screen.getByRole('button', { name: 'English' }));
    expect(getPrefsState().locale).toBe('en');
    expect(
      await screen.findByRole('heading', { name: 'Settings' }),
    ).toBeInTheDocument();

    // Restore locale
    await user.click(screen.getByRole('button', { name: '简体中文' }));
    expect(getPrefsState().locale).toBe('zh-CN');
  });

  it('tests search provider API keys and checks engine updates', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SettingsDialog />);
    act(() => {
      getUiState().openSettings('search');
    });

    expect(
      await screen.findByText('Google Gemini Grounding'),
    ).toBeInTheDocument();
    expect(screen.getByText('DeepSeek 联网搜索')).toBeInTheDocument();

    const testButtons = screen.getAllByRole('button', { name: '测试' });
    const geminiTest = testButtons[0];
    const deepseekTest = testButtons[1];
    if (!geminiTest || !deepseekTest) throw new Error('missing test buttons');

    await user.click(geminiTest);
    expect(await screen.findByText('连接正常')).toBeInTheDocument();

    await user.click(deepseekTest);
    expect(await screen.findByText('请先填写 API Key')).toBeInTheDocument();

    // Switch to Engines tab
    await user.click(screen.getByRole('tab', { name: '引擎管理' }));
    expect(await screen.findByText('Claude Code')).toBeInTheDocument();
    expect(screen.getByText('Antigravity')).toBeInTheDocument();
    expect(screen.getByText('Codex')).toBeInTheDocument();
    expect(screen.getByText('Ello 内置')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '检查更新' }));
    await waitFor(() => {
      expect(screen.getByText('已是最新')).toBeInTheDocument();
    });
  });
});
