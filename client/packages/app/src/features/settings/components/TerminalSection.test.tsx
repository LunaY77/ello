import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { SettingsPage } from './SettingsPage';
import { SettingsSearchProvider } from './SettingsParts';
import { TerminalSection } from './TerminalSection';

import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Settings → Terminal (TerminalSection)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().resetTerminalPrefs();
  });

  it('mounts Terminal in WORKSPACE nav at position 3 (after Appearance) and filters via search', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsPage activeTab="terminal" viewportWidthOverride={1280} />,
      { shell: createTestShell(backend) },
    );

    const sidebar = screen.getByTestId('chrome-settings-nav');
    const workspaceGroup = within(sidebar).getByTestId(
      'chrome-settings-group-workspace',
    );
    const navButtons = within(workspaceGroup).getAllByRole('button');
    expect(navButtons[2]).toHaveAttribute(
      'data-testid',
      'chrome-settings-item-terminal',
    );
    expect(screen.getByTestId('settings-terminal-section')).toBeInTheDocument();

    // Search for "scrollback" filters down cleanly
    const searchInput = within(sidebar).getByTestId('chrome-settings-search');
    await user.type(searchInput, 'scrollback');
    expect(
      screen.getByTestId('settings-search-section-terminal'),
    ).toBeInTheDocument();
  });

  it('hides unwired custom shell path and launch argument inputs', () => {
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );

    expect(
      screen.queryByTestId('terminal-shell-mode-system'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('terminal-shell-mode-custom'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('terminal-custom-shell-input'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('terminal-shell-args-login'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('terminal-shell-args-custom'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('terminal-custom-shell-args'),
    ).not.toBeInTheDocument();
  });

  it('live-syncs font size, line height, cursor style, and cursor blink to prefs.terminal and mini preview', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );

    // Increase font size 13 -> 14
    await user.click(screen.getByTestId('terminal-font-size-inc'));
    expect(getPrefsState().terminal.fontSize).toBe(14);
    expect(screen.getByTestId('terminal-font-size-value')).toHaveTextContent(
      '14px',
    );

    // Change line height to 1.65
    await user.click(screen.getByTestId('terminal-line-height-1.65'));
    expect(getPrefsState().terminal.lineHeight).toBe(1.65);

    // Switch cursor style to bar
    await user.click(screen.getByTestId('terminal-cursor-style-bar'));
    expect(getPrefsState().terminal.cursorStyle).toBe('bar');
    expect(screen.getByTestId('terminal-preview-cursor')).toHaveAttribute(
      'data-cursor-style',
      'bar',
    );

    // Toggle cursor blink off
    await user.click(screen.getByTestId('terminal-cursor-blink'));
    expect(getPrefsState().terminal.cursorBlink).toBe(false);
    expect(screen.getByTestId('terminal-preview-cursor')).toHaveAttribute(
      'data-cursor-blink',
      'false',
    );

    // Toggle scrollback to custom and verify clamping
    await user.click(screen.getByTestId('terminal-scrollback-custom'));
    const sbInput = screen.getByTestId('terminal-scrollback-input');
    await user.clear(sbInput);
    await user.type(sbInput, '999999');
    expect(getPrefsState().terminal.scrollback).toBe(50_000);
  });

  it('shows macOS Option-as-Meta row on macOS (including Darwin userAgent) and hides it on Windows/Linux', () => {
    const backend = new FakeBackend();
    const { unmount } = renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride={true} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    expect(screen.getByTestId('terminal-mac-option-row')).toBeInTheDocument();
    unmount();

    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride={false} isWindowsOverride={true} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    expect(
      screen.queryByTestId('terminal-mac-option-row'),
    ).not.toBeInTheDocument();
  });

  it('exposes terminalRenderer feature flag defaulting to xterm with zero gray description sub-line', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride={false} isWindowsOverride={true} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );

    expect(getPrefsState().terminal.terminalRenderer).toBe('xterm');
    const row = screen.getByTestId('terminal-renderer-engine-row');
    // 严格遵守 Owner 视觉铁律：新增开关行标题列仅含主标题，严禁渲染灰字说明副标题
    const labelCol = row.firstElementChild;
    expect(labelCol?.children).toHaveLength(1);
    expect(labelCol?.querySelector('.text-muted-foreground')).toBeNull();

    const xtermBtn = screen.getByTestId('terminal-renderer-engine-xterm');
    const ghosttyBtn = screen.getByTestId('terminal-renderer-engine-ghostty');
    expect(xtermBtn).toHaveAttribute('aria-pressed', 'true');
    expect(ghosttyBtn).toHaveAttribute('aria-pressed', 'false');

    await user.click(ghosttyBtn);
    expect(getPrefsState().terminal.terminalRenderer).toBe('ghostty');
    expect(ghosttyBtn).toHaveAttribute('aria-pressed', 'true');

    await user.click(xtermBtn);
    expect(getPrefsState().terminal.terminalRenderer).toBe('xterm');
    expect(xtermBtn).toHaveAttribute('aria-pressed', 'true');
  });
});
