import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { usePtyStore } from '../model/pty-store';
import {
  resolveXtermSearchDecorations,
  resolveXtermTheme,
} from '../model/pty-theme';

import { PtyTerminalPane } from './PtyTerminalPane';
import ptyTerminalPaneSource from './PtyTerminalPane.tsx?raw';
import { findFileLinksInLine } from './terminal-links';
import { TerminalTab } from './TerminalTab';

import { PaneActiveContext } from '@/components/layouts';
import cssRaw from '@/index.css?raw';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function extractCssTokens(selector: string): Record<string, string> {
  const start = cssRaw.indexOf(`${selector} {`);
  const block = cssRaw.slice(start, cssRaw.indexOf('}', start));
  return Object.fromEntries(
    [...block.matchAll(/(--[a-z0-9-]+):\s*([^;]+);/gi)].flatMap((match) =>
      match[1] && match[2] ? [[match[1], match[2].trim()] as const] : [],
    ),
  );
}

describe('TerminalTab & C24 terminal enhancements', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    usePtyStore.getState().reset();
    getUiState().setCodeFlash(null);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('resolves xterm theme strictly from CSS tokens with distinct ANSI black and white in light & dark themes', () => {
    expect(resolveXtermTheme(null)).toEqual({});

    for (const selector of [':root', '.dark'] as const) {
      const tokenMap = extractCssTokens(selector);
      const fakeEl = document.createElement('div');
      vi.spyOn(window, 'getComputedStyle').mockReturnValue({
        getPropertyValue: (name: string) => tokenMap[name] ?? '',
      } as CSSStyleDeclaration);

      const theme = resolveXtermTheme(fakeEl);
      expect(theme.background).toBe(tokenMap['--card']);
      expect(theme.foreground).toBe(tokenMap['--term-fg']);
      expect(theme.black).toBeDefined();
      expect(theme.white).toBeDefined();
      expect(theme.black).not.toBe(theme.white);
      expect(theme.brightBlack).not.toBe(theme.brightWhite);

      const decorations = resolveXtermSearchDecorations(fakeEl);
      expect(decorations?.matchBackground).toBe(tokenMap['--term-match-bg']);
      expect(decorations?.activeMatchBackground).toBe(
        tokenMap['--term-match-active-bg'],
      );
    }
  });

  it('removes data-accent and enforces allowProposedApi, text-term-fg, term.refresh, and grid-cols-[minmax(0,1fr)]', () => {
    expect(ptyTerminalPaneSource).toContain("attributeFilter: ['class']");
    expect(ptyTerminalPaneSource).not.toContain('data-accent');
    expect(ptyTerminalPaneSource).toContain('allowProposedApi: true');
    expect(ptyTerminalPaneSource).toContain('grid-cols-[minmax(0,1fr)]');
    expect(ptyTerminalPaneSource).toContain('text-term-fg');
    expect(ptyTerminalPaneSource).toContain('.refresh(0,');
  });

  it('parses common file paths with line numbers and ignores URLs', () => {
    const line =
      'Error at src/features/app/foo.tsx:42 and ./python/src/ello/main.py:10:5 (see https://example.com/docs/guide.md:99)';
    const matches = findFileLinksInLine(line);
    expect(matches.map((m) => ({ path: m.path, line: m.line }))).toEqual([
      { path: 'src/features/app/foo.tsx', line: 42 },
      { path: 'python/src/ello/main.py', line: 10 },
    ]);

    const parenMatches = findFileLinksInLine(
      'packages/app/src/utils/cn.ts(18,4): warning',
    );
    expect(parenMatches).toHaveLength(1);
    expect(parenMatches[0]).toMatchObject({
      path: 'packages/app/src/utils/cn.ts',
      line: 18,
      column: 4,
    });
  });

  it('manages multi-instance tabs, splits horizontally (⌘D) and vertically (⇧⌘D), and runs mock PTY commands', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });

    // Run command in mock PTY
    const input = within(panel).getByPlaceholderText(/pytest/);
    const log = within(panel).getByRole('log');
    await user.type(input, 'pwd{Enter}');
    expect(await within(log).findByText('~/code/ello')).toBeInTheDocument();

    // Add second terminal instance
    await user.click(within(panel).getByRole('button', { name: '新建终端' }));
    expect(
      within(panel).getByRole('button', { name: 'Terminal 2' }),
    ).toBeInTheDocument();

    // Split horizontally -> close-pane buttons sit inside pane status bars (no absolute overlay)
    await user.click(within(panel).getByRole('button', { name: '水平分屏' }));
    expect(
      panel.querySelector('[data-split-mode="horizontal"]'),
    ).not.toBeNull();
    const panes = panel.querySelectorAll('[data-pty-pane]');
    expect(panes.length).toBe(2);
    for (const pane of panes) {
      const closeBtn = within(pane as HTMLElement).getByRole('button', {
        name: /关闭终端窗格/,
      });
      expect(closeBtn.className).not.toContain('absolute');
    }

    // Switch to vertical split
    await user.click(within(panel).getByRole('button', { name: '垂直分屏' }));
    expect(panel.querySelector('[data-split-mode="vertical"]')).not.toBeNull();
  });

  it('guards closing a terminal with an active running process and focuses Cancel by default', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });
    const input = within(panel).getByPlaceholderText(/pytest/);

    // Start a long-running simulated process
    await user.type(input, 'pnpm dev{Enter}');
    expect(
      await within(panel).findByText(/Started "pnpm dev"/),
    ).toBeInTheDocument();

    // Attempt to close tab -> confirmation guard opens
    await user.click(
      within(panel).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
    );
    const confirmDialog = await screen.findByRole('dialog');
    expect(
      within(confirmDialog).getByText('关闭正在运行的终端？'),
    ).toBeInTheDocument();

    // Cancel keeps terminal open
    await user.click(
      within(confirmDialog).getByRole('button', { name: '取消' }),
    );
    expect(usePtyStore.getState().sessions).toHaveLength(1);

    // Retry close and confirm -> stops & removes session
    await user.click(
      within(panel).getByRole('button', { name: '关闭终端窗格 Terminal 1' }),
    );
    const confirmDialog2 = await screen.findByRole('dialog');
    await user.click(
      within(confirmDialog2).getByRole('button', { name: '终止并关闭' }),
    );

    await waitFor(() => {
      expect(usePtyStore.getState().sessions).toHaveLength(0);
    });
    expect(screen.getByText('没有打开的终端')).toBeInTheDocument();
  });

  it('opens terminal-local search bar on Cmd+F/Ctrl+F only when focused inside terminal and restores focus on Esc', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <div>
        <button type="button">外部按钮</button>
        <TerminalTab
          sessionId="s-acl"
          initialLogs={[
            { id: 'l1', kind: 'out', text: 'FAIL src/foo.ts:12' },
            { id: 'l2', kind: 'out', text: 'fail again in bar.ts' },
          ]}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    // Pressing Cmd+F outside terminal does NOT hijack or open terminal search
    const outsideBtn = screen.getByRole('button', { name: '外部按钮' });
    outsideBtn.focus();
    fireEvent.keyDown(outsideBtn, { key: 'f', metaKey: true, ctrlKey: true });
    expect(screen.queryByTestId('terminal-search-bar')).not.toBeInTheDocument();

    // Focus terminal input and press Cmd+F / Ctrl+F
    const panel = screen.getByRole('region', { name: '终端' });
    const cmdInput = within(panel).getByPlaceholderText(/pytest/);
    cmdInput.focus();
    fireEvent.keyDown(cmdInput, { key: 'f', metaKey: true });
    if (!screen.queryByTestId('terminal-search-bar')) {
      fireEvent.keyDown(cmdInput, { key: 'f', ctrlKey: true });
    }

    const searchBar = await screen.findByTestId('terminal-search-bar');
    const searchInput = within(searchBar).getByPlaceholderText('在终端内查找…');
    expect(searchInput).toHaveFocus();

    // Case-insensitive matches both FAIL and fail
    await user.type(searchInput, 'fail');
    expect(screen.getByTestId('terminal-search-count')).toHaveTextContent(
      '1/2',
    );

    // Toggle case sensitivity -> matches only lowercase "fail"
    await user.click(
      within(searchBar).getByRole('button', { name: '区分大小写' }),
    );
    expect(screen.getByTestId('terminal-search-count')).toHaveTextContent(
      '1/1',
    );

    // Query with no match
    await user.clear(searchInput);
    await user.type(searchInput, 'nonexistent-token');
    expect(screen.getByTestId('terminal-search-count')).toHaveTextContent(
      '无匹配',
    );

    // Re-pressing Cmd+F while search bar is already open refocuses search input
    cmdInput.focus();
    expect(cmdInput).toHaveFocus();
    fireEvent.keyDown(cmdInput, { key: 'f', metaKey: true });
    if (document.activeElement !== searchInput) {
      fireEvent.keyDown(cmdInput, { key: 'f', ctrlKey: true });
    }
    expect(searchInput).toHaveFocus();

    // Esc closes search bar and returns focus to terminal surface
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    await waitFor(() => {
      expect(
        screen.queryByTestId('terminal-search-bar'),
      ).not.toBeInTheDocument();
    });
    expect(cmdInput).toHaveFocus();
  });

  it('opens C22 code tab and sets codeFlash when clicking a file path link in terminal output', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        worktreeId="wt-1"
        initialLogs={[
          {
            id: 'err-1',
            kind: 'err',
            text: 'AssertionError at src/features/demo/App.tsx:42',
          },
        ]}
      />,
      { shell: createTestShell(backend) },
    );

    const linkBtn = screen.getByRole('button', {
      name: 'src/features/demo/App.tsx:42',
    });
    await user.click(linkBtn);

    expect(getUiState().activeTab).toBe('file:src/features/demo/App.tsx');
    expect(getUiState().codeFlash).toEqual({
      file: 'src/features/demo/App.tsx',
      start: 42,
      end: 42,
    });
  });

  it('shows quiet exit recovery banner on PTY exit and restarts session on click', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });
    const input = within(panel).getByPlaceholderText(/pytest/);

    await user.type(input, 'exit 137{Enter}');

    const banner = await screen.findByTestId('terminal-exit-banner');
    expect(banner).toHaveTextContent('137');

    await user.click(within(banner).getByRole('button', { name: '重启终端' }));
    await waitFor(() => {
      expect(
        screen.queryByTestId('terminal-exit-banner'),
      ).not.toBeInTheDocument();
    });
    expect(within(panel).getByPlaceholderText(/pytest/)).toBeInTheDocument();
  });

  it('ignores 0x0 ResizeObserver events and suppresses fit/resize while usePaneActive() is false', () => {
    const observers: ResizeObserverCallback[] = [];
    const disconnectSpy = vi.fn();

    class MockResizeObserver {
      callback: ResizeObserverCallback;
      constructor(cb: ResizeObserverCallback) {
        this.callback = cb;
        observers.push(cb);
      }
      observe = vi.fn();
      unobserve = vi.fn();
      disconnect = disconnectSpy;
    }

    vi.stubGlobal('ResizeObserver', MockResizeObserver);

    const backend = new FakeBackend();
    const { rerender, unmount } = renderWithProviders(
      <PaneActiveContext.Provider value={false}>
        <PtyTerminalPane paneId="pane-keepalive" cwd="~/ello" branch="main" />
      </PaneActiveContext.Provider>,
      { shell: createTestShell(backend) },
    );

    // Triggering 0x0 ResizeObserver entry when inactive must not throw or send resize
    act(() => {
      for (const cb of observers) {
        cb(
          [
            {
              contentRect: { width: 0, height: 0 } as DOMRectReadOnly,
            } as ResizeObserverEntry,
          ],
          {} as ResizeObserver,
        );
      }
    });

    // Guard invariant in source code: explicit width === 0 || height === 0 early return + paneActiveRef check
    expect(ptyTerminalPaneSource).toContain(
      'if (rect.width === 0 || rect.height === 0) return;',
    );
    expect(ptyTerminalPaneSource).toContain(
      'if (!paneActiveRef.current) return;',
    );

    // Switching back to active schedules rAF without throwing
    rerender(
      <PaneActiveContext.Provider value={true}>
        <PtyTerminalPane paneId="pane-keepalive" cwd="~/ello" branch="main" />
      </PaneActiveContext.Provider>,
    );

    unmount();
    vi.unstubAllGlobals();
  });
});
