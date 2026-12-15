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

    // 默认系统模式不硬编码 /bin/zsh
    expect(screen.getByTestId('terminal-shell-mode-system')).toHaveTextContent(
      '系统默认',
    );
    expect(
      screen.getByTestId('terminal-shell-mode-system').textContent,
    ).not.toContain('/bin/zsh');

    // Switch to custom shell mode (default customShellPath is empty -> invalid until filled)
    await user.click(screen.getByTestId('terminal-shell-mode-custom'));
    const pathInput = screen.getByTestId('terminal-custom-shell-input');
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

    // Empty path -> invalid again
    await user.clear(pathInput);
    expect(pathInput).toHaveAttribute('aria-invalid', 'true');
    expect(
      screen.getByTestId('terminal-custom-shell-error'),
    ).toBeInTheDocument();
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
        <TerminalSection isMacOverride={false} isWindowsOverride={true} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    expect(
      screen.queryByTestId('terminal-mac-option-row'),
    ).not.toBeInTheDocument();
  });

  it('uses platform-appropriate shell placeholders and avoids /bin/zsh hardcoding on Windows and Linux', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    // Windows 平台：系统默认不显示 /bin/zsh，占位符为 pwsh.exe，默认参数不强加 -l
    const { unmount } = renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride={false} isWindowsOverride={true} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    expect(
      screen.getByTestId('terminal-shell-mode-system').textContent,
    ).not.toContain('/bin/zsh');
    await user.click(screen.getByTestId('terminal-shell-mode-custom'));
    expect(screen.getByTestId('terminal-custom-shell-input')).toHaveAttribute(
      'placeholder',
      'pwsh.exe',
    );
    expect(screen.getByTestId('terminal-shell-args-login')).toHaveTextContent(
      '默认',
    );
    expect(
      screen.getByTestId('terminal-shell-args-login').textContent,
    ).not.toContain('-l');
    await user.click(screen.getByTestId('terminal-shell-args-custom'));
    expect(screen.getByTestId('terminal-custom-shell-args')).toHaveAttribute(
      'placeholder',
      '-NoLogo',
    );
    unmount();

    // Linux 平台：占位符为 /usr/bin/fish，保留 -l 默认
    getPrefsActions().resetTerminalPrefs();
    renderWithProviders(
      <SettingsSearchProvider query="">
        <TerminalSection isMacOverride={false} isWindowsOverride={false} />
      </SettingsSearchProvider>,
      { shell: createTestShell(backend) },
    );
    await user.click(screen.getByTestId('terminal-shell-mode-custom'));
    expect(screen.getByTestId('terminal-custom-shell-input')).toHaveAttribute(
      'placeholder',
      '/usr/bin/fish',
    );
    expect(screen.getByTestId('terminal-shell-args-login')).toHaveTextContent(
      '-l 默认',
    );
  });

  it('does not misclassify Darwin userAgent as Windows', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const origUserAgent = Object.getOwnPropertyDescriptor(
      navigator,
      'userAgent',
    );
    const origUserAgentData = Object.getOwnPropertyDescriptor(
      navigator,
      'userAgentData',
    );
    Object.defineProperty(navigator, 'userAgentData', {
      configurable: true,
      value: undefined,
    });
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Darwin/24.0.0',
    });

    try {
      const { unmount } = renderWithProviders(
        <SettingsSearchProvider query="">
          <TerminalSection />
        </SettingsSearchProvider>,
        { shell: createTestShell(backend) },
      );

      expect(screen.getByTestId('terminal-mac-option-row')).toBeInTheDocument();
      await user.click(screen.getByTestId('terminal-shell-mode-custom'));
      expect(screen.getByTestId('terminal-custom-shell-input')).toHaveAttribute(
        'placeholder',
        '/opt/homebrew/bin/fish',
      );
      expect(screen.getByTestId('terminal-shell-args-login')).toHaveTextContent(
        '-l 默认',
      );
      unmount();

      // 即便 UA 仅含 Darwin（不含 Macintosh），也绝不能被误判为 Windows
      getPrefsActions().resetTerminalPrefs();
      Object.defineProperty(navigator, 'userAgent', {
        configurable: true,
        value: 'Darwin/24.0.0',
      });
      renderWithProviders(
        <SettingsSearchProvider query="">
          <TerminalSection />
        </SettingsSearchProvider>,
        { shell: createTestShell(backend) },
      );
      await user.click(screen.getByTestId('terminal-shell-mode-custom'));
      expect(screen.getByTestId('terminal-custom-shell-input')).toHaveAttribute(
        'placeholder',
        '/usr/bin/fish',
      );
      expect(screen.getByTestId('terminal-shell-args-login')).toHaveTextContent(
        '-l 默认',
      );
    } finally {
      if (origUserAgent) {
        Object.defineProperty(navigator, 'userAgent', origUserAgent);
      } else {
        delete (navigator as unknown as Record<string, unknown>).userAgent;
      }
      if (origUserAgentData) {
        Object.defineProperty(navigator, 'userAgentData', origUserAgentData);
      } else {
        delete (navigator as unknown as Record<string, unknown>).userAgentData;
      }
    }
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
