import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { BOT_TEMPLATES } from '../model/bot-templates';

import { NewBotDialog } from './NewBotDialog';

import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('NewBotDialog (P1-3 default tools & AGY web search lock)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().openDialog('new-bot');
  });

  it('defaults blank template tools to web/browser/terminal all enabled and submits them as true', async () => {
    const blank = BOT_TEMPLATES.find((tpl) => tpl.key === 'blank');
    expect(blank?.tools).toEqual({ web: true, browser: true, terminal: true });

    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    const webBtn = within(dialog).getByRole('button', { name: '联网搜索' });
    const browserBtn = within(dialog).getByRole('button', {
      name: '内嵌浏览器',
    });
    const termBtn = within(dialog).getByRole('button', { name: '终端命令' });

    expect(webBtn).toHaveAttribute('aria-pressed', 'true');
    expect(browserBtn).toHaveAttribute('aria-pressed', 'true');
    expect(termBtn).toHaveAttribute('aria-pressed', 'true');

    await user.type(within(dialog).getByLabelText('名称'), 'blank-default-bot');
    await user.click(within(dialog).getByRole('button', { name: '创建 Bot' }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'blank-default-bot')).toBe(
        true,
      );
    });
    const created = backend.bots.find((b) => b.name === 'blank-default-bot');
    expect(created?.tools_config).toEqual({
      web: true,
      browser: true,
      terminal: true,
      computer_use: false,
    });
  });

  it('locks web search enabled when engine is switched to Antigravity without gray subtext', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    // Turn off web search while on default native engine first
    const webBtn = within(dialog).getByRole('button', { name: '联网搜索' });
    await user.click(webBtn);
    expect(webBtn).toHaveAttribute('aria-pressed', 'false');

    // Switch engine to Antigravity (via Research template)
    await user.click(within(dialog).getByRole('button', { name: '深度调研' }));

    const lockedWrapper = within(dialog).getByTestId(
      'new-bot-tool-web-agy-locked',
    );
    expect(lockedWrapper).toHaveAttribute('title');
    const lockedWebBtn = within(lockedWrapper).getByRole('button', {
      name: '联网搜索',
    });
    expect(lockedWebBtn).toBeDisabled();
    expect(lockedWebBtn).toHaveAttribute('aria-pressed', 'true');

    // Submit and verify tools_config.web is forced true
    await user.click(within(dialog).getByRole('button', { name: '创建 Bot' }));
    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'deep-dive')).toBe(true);
    });
    const created = backend.bots.find((b) => b.name === 'deep-dive');
    expect(created?.default_harness_id).toBe('agy');
    expect(created?.tools_config.web).toBe(true);
  });
});
