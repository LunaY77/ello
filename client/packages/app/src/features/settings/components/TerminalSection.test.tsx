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

    const sidebar = screen.getByTestId('settings-sidebar');
    const navButtons = within(sidebar).getAllByRole('tab');
    expect(navButtons[2]).toHaveAttribute(
      'data-testid',
      'settings-nav-terminal',
    );
    expect(screen.getByTestId('settings-terminal-section')).toBeInTheDocument();

    // Search for "scrollback" filters down cleanly
    const searchInput = within(sidebar).getByRole('searchbox');
    await user.type(searchInput, 'scrollback');
    expect(
      screen.getByTestId('settings-search-section-terminal'),
    ).toBeInTheDocument();
  });

  it('validates custom shell path with aria-invalid and inline alert', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );

    // Switch to custom shell mode
    await user.click(screen.getByTestId('terminal-shell-mode-custom'));
    const pathInput = screen.getByTestId('terminal-custom-shell-input');
    expect(pathInput).toHaveAttribute('aria-invalid', 'false');

    // Empty path -> invalid
    await user.clear(pathInput);
    expect(pathInput).toHaveAttribute('aria-invalid', 'true');
    expect(
      screen.getByTestId('terminal-custom-shell-error'),
    ).toBeInTheDocument();

    // Path with whitespace -> invalid
    await user.type(pathInput, '/bin/zsh -l');
    expect(pathInput).toHaveAttribute('aria-invalid', 'true');
    expect(
      screen.getByTestId('terminal-custom-shell-error'),
    ).toBeInTheDocument();

    // Clean path -> valid
    await user.clear(pathInput);
    await user.type(pathInput, '/opt/homebrew/bin/fish');
    expect(pathInput).toHaveAttribute('aria-invalid', 'false');
    expect(
      screen.queryByTestId('terminal-custom-shell-error'),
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

  it('shows macOS Option-as-Meta row on macOS and hides it on non-macOS', () => {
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
        <TerminalSection isMacOverride={false} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    expect(
      screen.queryByTestId('terminal-mac-option-row'),
    ).not.toBeInTheDocument();
  });
});
