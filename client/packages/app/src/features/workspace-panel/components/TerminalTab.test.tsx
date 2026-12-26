import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { type ReactNode, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { destroyAllPtyEntries } from '../model/pty-pool';
import { usePtyStore } from '../model/pty-store';
import {
  resolveXtermSearchDecorations,
  resolveXtermTheme,
} from '../model/pty-theme';
import { registerOfflineMockShellFactory } from '../model/pty-transport';

import { PtyTerminalPane, type PtyTerminalPaneProps } from './PtyTerminalPane';
import { findFileLinksInLine } from './terminal-links';
import { TerminalPortPill } from './TerminalPortPill';
import { TerminalTab } from './TerminalTab';

import { PaneActiveContext } from '@/components/layouts';
import { ConnectionProvider } from '@/features/connection';
import cssRaw from '@/index.css?raw';
import type { ListeningPortListResponse } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import { createMockZshSession } from '@/testing/mock-zsh';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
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

describe('Mock zsh character-level state machine', () => {
  it('supports char-by-char echo, backspace, delete, cursor movement, history, tab completion, Ctrl+C, and exit', () => {
    const chunks: string[] = [];
    const logs: Array<{ kind: string; text: string }> = [];
    let exitCode: number | null = null;
    let activeProc: { active: boolean; label?: string } = { active: false };

    const zsh = createMockZshSession({
      cwd: '~/code/ello',
      branch: 'dev',
      onOutput: (chunk) => {
        chunks.push(chunk);
      },
      onLog: (entry) => {
        logs.push(entry);
      },
      onActiveProcessChange: (active, label) => {
        activeProc = { active, label };
      },
      onExit: (code) => {
        exitCode = code;
      },
    });

    zsh.writePrompt(false);
    expect(chunks.join('')).toContain('~/code/ello');
    expect(chunks.join('')).toContain('(dev)');

    // Char-by-char typing + Backspace + Left arrow + insert + Delete
    zsh.feed('pwxd');
    expect(zsh.getLineBuffer()).toBe('pwxd');
    zsh.feed('\x1b[D'); // Left before 'd'
    zsh.feed('\x7f'); // Backspace deletes 'x' -> 'pwd'
    expect(zsh.getLineBuffer()).toBe('pwd');
    zsh.feed('\x01'); // Ctrl+A -> offset 0
    expect(zsh.getCursorOffset()).toBe(0);
    zsh.feed('\x05'); // Ctrl+E -> end
    expect(zsh.getCursorOffset()).toBe(3);

    // Execute pwd
    zsh.feed('\r');
    expect(chunks.join('')).toContain('~/code/ello');
    expect(zsh.getHistory()).toEqual(['pwd']);

    // Unknown command reports zsh: command not found (never "$ cmd\nok")
    chunks.length = 0;
    zsh.feed('lsadwa\r');
    const unknownOut = chunks.join('');
    expect(unknownOut).toContain('zsh: command not found: lsadwa');
    expect(unknownOut).not.toContain('\r\nok\r\n');

    // History ArrowUp / ArrowDown
    zsh.feed('\x1b[A');
    expect(zsh.getLineBuffer()).toBe('lsadwa');
    zsh.feed('\x1b[A');
    expect(zsh.getLineBuffer()).toBe('pwd');
    zsh.feed('\x1b[B');
    expect(zsh.getLineBuffer()).toBe('lsadwa');

    // Ctrl+C clears line buffer
    zsh.feed('\x03');
    expect(zsh.getLineBuffer()).toBe('');

    // Tab completion
    zsh.feed('pyt\t');
    expect(zsh.getLineBuffer()).toBe('pytest');
    zsh.feed('\r');
    expect(chunks.join('')).toContain('42 passed');

    // Long-running process + Ctrl+C interrupt
    zsh.feed('pnpm dev\r');
    expect(activeProc).toEqual({ active: true, label: 'pnpm dev' });
    zsh.feed('\x03');
    expect(activeProc.active).toBe(false);

    // Exit triggers onExit callback with numeric code
    zsh.feed('exit 137\r');
    expect(exitCode).toBe(137);
    zsh.dispose();
  });
});

describe('TerminalTab & C24 minimalist terminal', () => {
  beforeEach(() => {
    destroyAllPtyEntries();
    registerOfflineMockShellFactory(createMockZshSession);
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().resetTerminalPrefs();
    usePtyStore.getState().reset();
    getWorkbenchActions().setCodeFlash(null);
  });

  afterEach(() => {
    destroyAllPtyEntries();
    registerOfflineMockShellFactory(null);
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

    const rootMatches = findFileLinksInLine(
      'See README.md:12 and Makefile:34 (ignore 12:30)',
    );
    expect(rootMatches.map((m) => ({ path: m.path, line: m.line }))).toEqual([
      { path: 'README.md', line: 12 },
    ]);
  });

  it('eliminates all 3 red-box UI elements (no inner tab bar, no header search button, no bottom command input or status pill)', () => {
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" offlineMock />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });

    // Red Box 1: no inner nested tab bar or inner "+" new terminal button
    expect(
      within(panel).queryByRole('button', { name: '新建终端' }),
    ).not.toBeInTheDocument();
    expect(
      within(panel).queryByRole('button', { name: 'Terminal 1' }),
    ).not.toBeInTheDocument();

    // Red Box 2: no header search magnifying glass button
    expect(
      within(panel).queryByRole('button', { name: '查找' }),
    ).not.toBeInTheDocument();

    // Red Box 3: no bottom command input form and no persistent PTY status pill
    expect(
      within(panel).queryByPlaceholderText(/pytest/),
    ).not.toBeInTheDocument();
    expect(within(panel).queryByText('PTY 已连接')).not.toBeInTheDocument();
    expect(within(panel).queryByText('离线 PTY 模拟')).not.toBeInTheDocument();

    // Single-pane 28px microbar displays short repo/dir name · branch (never raw long path) + Columns2 + Rows2
    const microbar = within(panel).getByTestId('terminal-microbar');
    expect(microbar).toHaveTextContent('ello · dev');
    expect(
      within(microbar).getByRole('button', { name: '水平分屏' }),
    ).toBeInTheDocument();
    expect(
      within(microbar).getByRole('button', { name: '垂直分屏' }),
    ).toBeInTheDocument();
  });

  it('displays short repo name and branch in terminal header while keeping long temp path in tooltip data', async () => {
    const backend = new FakeBackend();
    const longTmpPath =
      '/private/tmp/oacp-502/64fbb33c/run-mVNhoX/ello-docs-capture-6hbbfog0/user-home/repos/nebula-core';
    if (backend.worktrees[0]) {
      backend.worktrees[0].path = longTmpPath;
      backend.worktrees[0].branch = 'feat/workbench-split';
    }
    renderWithProviders(
      <TerminalTab
        sessionId={null}
        worktreeId={backend.worktrees[0]?.id}
        offlineMock
      />,
      { shell: createTestShell(backend) },
    );

    const microbar = screen.getByTestId('terminal-microbar');
    await waitFor(() => {
      expect(microbar).toHaveTextContent('nebula-core · feat/workbench-split');
    });
    expect(microbar.textContent).not.toContain('/private/tmp');
    expect(
      within(microbar).getByTestId('terminal-header-path'),
    ).toHaveAttribute('data-full-path', longTmpPath);
  });

  it('preserves POSIX and Windows root paths cleanly without a leading middot', async () => {
    for (const { rawPath, expectedShort } of [
      { rawPath: '/', expectedShort: '/' },
      { rawPath: '\\', expectedShort: '/' },
      { rawPath: 'C:\\', expectedShort: 'C:/' },
    ]) {
      const backend = new FakeBackend();
      if (backend.worktrees[0]) {
        backend.worktrees[0].path = rawPath;
        backend.worktrees[0].branch = 'dev';
      }
      const view = renderWithProviders(
        <TerminalTab
          sessionId={null}
          worktreeId={backend.worktrees[0]?.id}
          offlineMock
        />,
        { shell: createTestShell(backend) },
      );

      const microbar = screen.getByTestId('terminal-microbar');
      await waitFor(() => {
        expect(microbar).toHaveTextContent(`${expectedShort} · dev`);
      });
      expect(
        within(microbar).getByTestId('terminal-header-path').textContent,
      ).toBe(`${expectedShort} · dev`);
      view.unmount();
    }
  });

  it('creates independent outer terminal tabs via openToolTab', () => {
    resetWorkbenchState();
    const wb = getWorkbenchActions();
    const t1 = wb.openToolTab(
      SEED_BOT_IDS.devLead,
      { kind: 'terminal', title: 'Terminal 1' },
      'secondary',
    );
    const t2 = wb.openToolTab(
      SEED_BOT_IDS.devLead,
      { kind: 'terminal', title: 'Terminal 2' },
      'secondary',
    );
    expect(t1.kind).toBe('terminal');
    expect(t1.title).toBe('Terminal 1');
    expect(t2.id).not.toBe(t1.id);
    expect(t2.title).toBe('Terminal 2');
  });

  it('splits into 2-4 panes with 24px focus headers and guards closing a pane with an active process', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" offlineMock />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });

    // Split horizontally from single-pane microbar
    await user.click(within(panel).getByRole('button', { name: '水平分屏' }));
    expect(
      panel.querySelector('[data-split-mode="horizontal"]'),
    ).not.toBeNull();
    const panes = panel.querySelectorAll('[data-pty-pane]');
    expect(panes.length).toBe(2);

    // Split headers show zsh · cwd (branch) and ONLY × close button (no search icon)
    for (const pane of panes) {
      const header = within(pane as HTMLElement).getByTestId(
        'terminal-split-header',
      );
      expect(header).toHaveTextContent('zsh ·');
      expect(
        within(header).queryByRole('button', { name: '查找' }),
      ).not.toBeInTheDocument();
      expect(
        within(header).getByRole('button', { name: /关闭终端窗格/ }),
      ).toBeInTheDocument();
    }

    // Type "pnpm dev" + Enter directly on first terminal surface
    const firstSurface = within(panes[0] as HTMLElement).getByTestId(
      'terminal-surface',
    );
    firstSurface.focus();
    for (const ch of 'pnpm dev') {
      fireEvent.keyDown(firstSurface, { key: ch });
    }
    fireEvent.keyDown(firstSurface, { key: 'Enter' });

    expect(
      await within(panes[0] as HTMLElement).findByText(/Started "pnpm dev"/),
    ).toBeInTheDocument();

    // Closing the active-process pane opens confirmation dialog (Cancel focused)
    await user.click(
      within(panes[0] as HTMLElement).getByRole('button', {
        name: /关闭终端窗格/,
      }),
    );
    const confirmDialog = await screen.findByRole('dialog');
    expect(
      within(confirmDialog).getByText('关闭正在运行的终端？'),
    ).toBeInTheDocument();

    // Cancel keeps 2 panes
    await user.click(
      within(confirmDialog).getByRole('button', { name: '取消' }),
    );
    expect(panel.querySelectorAll('[data-pty-pane]')).toHaveLength(2);

    // Confirm closes the pane -> back to single pane
    await user.click(
      within(panes[0] as HTMLElement).getByRole('button', {
        name: /关闭终端窗格/,
      }),
    );
    const confirmDialog2 = await screen.findByRole('dialog');
    await user.click(
      within(confirmDialog2).getByRole('button', { name: '终止并关闭' }),
    );
    await waitFor(() => {
      expect(panel.querySelectorAll('[data-pty-pane]')).toHaveLength(1);
    });
  });

  it('opens floating search bar on Cmd+F/Ctrl+F with Aa, .*, 1/N, and restores focus on Esc', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <div>
        <button type="button">外部按钮</button>
        <TerminalTab
          sessionId="s-acl"
          offlineMock
          initialLogs={[
            { id: 'l1', kind: 'out', text: 'FAIL src/foo.ts:12' },
            { id: 'l2', kind: 'out', text: 'fail again in bar.ts' },
          ]}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    // Pressing Cmd+F outside terminal does NOT open terminal search
    const outsideBtn = screen.getByRole('button', { name: '外部按钮' });
    outsideBtn.focus();
    fireEvent.keyDown(outsideBtn, { key: 'f', metaKey: true, ctrlKey: true });
    expect(screen.queryByTestId('terminal-search-bar')).not.toBeInTheDocument();

    // Focus terminal surface and press Cmd+F / Ctrl+F
    const panel = screen.getByRole('region', { name: '终端' });
    const surface = within(panel).getByTestId('terminal-surface');
    surface.focus();
    fireEvent.keyDown(surface, { key: 'f', metaKey: true });
    if (!screen.queryByTestId('terminal-search-bar')) {
      fireEvent.keyDown(surface, { key: 'f', ctrlKey: true });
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

    // Toggle regex `.*`
    await user.click(
      within(searchBar).getByRole('button', { name: '正则表达式' }),
    );
    await user.clear(searchInput);
    await user.type(searchInput, 'foo\\.ts:\\d+');
    expect(screen.getByTestId('terminal-search-count')).toHaveTextContent(
      '1/1',
    );

    // Query with no match shows 0/0
    await user.clear(searchInput);
    await user.type(searchInput, 'nonexistent-token');
    expect(screen.getByTestId('terminal-search-count')).toHaveTextContent(
      '0/0',
    );

    // Esc closes search bar and returns focus to terminal surface
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    await waitFor(() => {
      expect(
        screen.queryByTestId('terminal-search-bar'),
      ).not.toBeInTheDocument();
    });
    expect(surface).toHaveFocus();
  });

  it('opens code tab and sets codeFlash when clicking a file path link in terminal output', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    resetWorkbenchState();
    getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead);
    renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        worktreeId="wt-1"
        offlineMock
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

    expect(
      selectFocusedGroupAndTab(
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)],
      )?.tab?.id,
    ).toBe('file:src/features/demo/App.tsx');
    expect(getWorkbenchState().codeFlash).toEqual({
      file: 'src/features/demo/App.tsx',
      start: 42,
      end: 42,
    });
  });

  it('shows quiet exit recovery banner on PTY exit and restarts session on click', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<TerminalTab sessionId="s-acl" offlineMock />, {
      shell: createTestShell(backend),
    });

    const panel = screen.getByRole('region', { name: '终端' });
    const surface = within(panel).getByTestId('terminal-surface');
    surface.focus();
    for (const ch of 'exit 137') {
      fireEvent.keyDown(surface, { key: ch });
    }
    fireEvent.keyDown(surface, { key: 'Enter' });

    const banner = await screen.findByTestId('terminal-exit-banner');
    expect(banner).toHaveTextContent('137');

    await user.click(within(banner).getByRole('button', { name: '重启终端' }));
    await waitFor(() => {
      expect(
        screen.queryByTestId('terminal-exit-banner'),
      ).not.toBeInTheDocument();
    });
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
        <PtyTerminalPane
          paneId="pane-keepalive"
          cwd="~/ello"
          branch="main"
          offlineMock
        />
      </PaneActiveContext.Provider>,
      { shell: createTestShell(backend) },
    );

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

    rerender(
      <PaneActiveContext.Provider value={true}>
        <PtyTerminalPane
          paneId="pane-keepalive"
          cwd="~/ello"
          branch="main"
          offlineMock
        />
      </PaneActiveContext.Provider>,
    );

    expect(screen.getByTestId('terminal-surface')).toBeInTheDocument();
    unmount();
    vi.unstubAllGlobals();
  });

  it('parses real backend { worktree_id, items, next_cursor, has_more } payload in TerminalPortPill and opens preview URL', async () => {
    function extractRequestUrl(input: RequestInfo | URL): string {
      if (typeof input === 'string') return input;
      if (input instanceof URL) return input.toString();
      return input.url;
    }

    function renderWithInterceptedFetch(
      ui: ReactNode,
      interceptor?: (
        url: string,
        init?: RequestInit,
      ) => Response | Promise<Response> | null,
    ) {
      getPrefsActions().saveConnection({
        source: 'local',
        baseUrl: TEST_BASE_URL,
      });
      const shell = createTestShell();
      const baseFetch = shell.backend.fetch;
      const wrappedFetch: typeof fetch = async (input, init) => {
        const url = extractRequestUrl(input);
        const intercepted = interceptor ? await interceptor(url, init) : null;
        if (intercepted) return intercepted;
        return await baseFetch(input, init);
      };

      return render(
        <ConnectionProvider
          credentials={shell.credentials}
          shellOptions={{ ...shell.shellOptions, fetch: wrappedFetch }}
        >
          {ui}
        </ConnectionProvider>,
      );
    }

    const realPayload: ListeningPortListResponse = {
      worktree_id: 'wt_real_01',
      items: [
        {
          worktree_id: 'wt_real_01',
          host: '127.0.0.1',
          port: 8000,
          pid: 42100,
          process_name: 'python3',
          terminal_id: 'term_01',
          url: 'http://127.0.0.1:8000',
        },
        {
          worktree_id: 'wt_real_01',
          host: 'localhost',
          port: 5173,
          pid: 42101,
          process_name: 'vite',
          terminal_id: 'term_02',
          url: 'http://localhost:5173',
        },
      ],
      next_cursor: null,
      has_more: false,
    };

    const requestedUrls: string[] = [];
    const onOpenPreview = vi.fn();

    renderWithInterceptedFetch(
      <TerminalPortPill
        worktreeId="wt_real_01"
        onOpenPreview={onOpenPreview}
        pollIntervalMs={60_000}
      />,
      (url) => {
        if (url.includes('/v1/worktrees/wt_real_01/ports')) {
          requestedUrls.push(url);
          return new Response(JSON.stringify(realPayload), {
            status: 200,
            headers: { 'Content-Type': 'application/json; charset=utf-8' },
          });
        }
        return null;
      },
    );

    const pill8000 = await screen.findByTestId('terminal-port-pill-8000');
    const pill5173 = await screen.findByTestId('terminal-port-pill-5173');
    expect(pill8000).toBeInTheDocument();
    expect(pill5173).toBeInTheDocument();
    expect(requestedUrls.length).toBeGreaterThan(0);

    fireEvent.click(pill8000);
    expect(onOpenPreview).toHaveBeenCalledWith('http://127.0.0.1:8000');
    fireEvent.click(pill5173);
    expect(onOpenPreview).toHaveBeenCalledWith('http://localhost:5173');
  });

  it('silently falls back without console.error or unhandledrejection when terminalRenderer is ghostty in jsdom', () => {
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);
    const rejections: unknown[] = [];
    const onRejection = (reason: unknown) => {
      rejections.push(reason);
    };
    process.on('unhandledRejection', onRejection);

    try {
      getPrefsActions().setTerminalPrefs({ terminalRenderer: 'ghostty' });
      const backend = new FakeBackend();
      const { container, unmount } = renderWithProviders(
        <PtyTerminalPane
          paneId="pane-ghostty-fallback"
          cwd="~/code/ello"
          branch="dev"
          offlineMock
          initialLogs={[{ id: 'l1', kind: 'out', text: 'ghostty fallback ok' }]}
        />,
        { shell: createTestShell(backend) },
      );

      expect(screen.getByText('ghostty fallback ok')).toBeInTheDocument();
      const paneEl = container.querySelector(
        '[data-pty-pane="pane-ghostty-fallback"]',
      );
      expect(paneEl).not.toBeNull();
      unmount();
      expect(consoleErrorSpy).not.toHaveBeenCalled();
      expect(rejections).toHaveLength(0);
    } finally {
      process.off('unhandledRejection', onRejection);
      consoleErrorSpy.mockRestore();
      getPrefsActions().resetTerminalPrefs();
    }
  });

  it('attaches directly to backendTerminalId without calling createWorktreeTerminal, never kills backend PTY on unmount, and differentiates Close View Only vs Stop Process & Close', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const testShell = createTestShell(backend);

    const createTerminalCalls: string[] = [];
    const ticketCalls: string[] = [];
    const deleteTerminalCalls: string[] = [];
    const baseFetch = testShell.backend.fetch;
    testShell.shellOptions = {
      ...testShell.shellOptions,
      fetch: async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (
          init?.method ?? (input instanceof Request ? input.method : 'GET')
        ).toUpperCase();
        if (
          method === 'POST' &&
          url.includes('/v1/worktrees/') &&
          url.endsWith('/terminals')
        ) {
          createTerminalCalls.push(url);
          return new Response(
            JSON.stringify({ terminal: { id: 'term_unexpected' } }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (method === 'POST' && url.includes('/stream-ticket')) {
          ticketCalls.push(url);
          return new Response(
            JSON.stringify({
              ticket: 'ticket_attach_1',
              expires_at: '2026-12-20T12:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (
          method === 'DELETE' &&
          url.endsWith('/v1/terminals/term_01JSTAGE99')
        ) {
          deleteTerminalCalls.push(url);
          return new Response(
            JSON.stringify({ deleted: true, terminal_id: 'term_01JSTAGE99' }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return baseFetch(input, init);
      },
    };

    const onCloseViewOnly = vi.fn();
    const onStopAndClose = vi.fn();

    const { unmount } = renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        tabId="term:term_01JSTAGE99"
        backendTerminalId="term_01JSTAGE99"
        botId="dev-lead"
        worktreeId={null}
        leaseId="lease_acc_01"
        onCloseViewOnly={onCloseViewOnly}
        onStopAndClose={onStopAndClose}
      />,
      { shell: testShell },
    );

    await waitFor(() => {
      expect(ticketCalls.length).toBeGreaterThan(0);
    });
    expect(createTerminalCalls).toEqual([]);

    // Close button opens attached PTY modal with 3 choices
    await user.click(screen.getByTestId('terminal-attached-close-btn'));
    const dialog1 = await screen.findByRole('dialog');
    expect(dialog1).toBeInTheDocument();

    // Choice 1: Close View Only -> calls onCloseViewOnly and NEVER calls deleteTerminal (even after unmount!)
    await user.click(within(dialog1).getByTestId('terminal-close-view-only'));
    expect(onCloseViewOnly).toHaveBeenCalledTimes(1);
    expect(deleteTerminalCalls).toEqual([]);
    unmount();
    await Promise.resolve();
    expect(deleteTerminalCalls).toEqual([]);

    // Choice 2: Stop Process & Close -> explicitly calls DELETE + onStopAndClose
    renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        tabId="term:term_01JSTAGE99_2"
        backendTerminalId="term_01JSTAGE99"
        botId="dev-lead"
        worktreeId={null}
        onCloseViewOnly={onCloseViewOnly}
        onStopAndClose={onStopAndClose}
      />,
      { shell: testShell },
    );

    await user.click(await screen.findByTestId('terminal-attached-close-btn'));
    const dialog2 = await screen.findByRole('dialog');
    await user.click(within(dialog2).getByTestId('terminal-stop-and-close'));
    expect(onStopAndClose).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(deleteTerminalCalls).toHaveLength(1);
    });
  });

  it('shows ended banner on 4404 missing attached PTY and falls back to creating a new worktree terminal without sending DELETE', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const testShell = createTestShell(backend);
    const createTerminalCalls: string[] = [];
    const deleteTerminalCalls: string[] = [];
    let streamTicketAttempts = 0;
    const baseFetch = testShell.backend.fetch;
    testShell.shellOptions = {
      ...testShell.shellOptions,
      fetch: async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (
          init?.method ?? (input instanceof Request ? input.method : 'GET')
        ).toUpperCase();
        if (
          method === 'POST' &&
          url.includes('/v1/worktrees/') &&
          url.endsWith('/terminals')
        ) {
          createTerminalCalls.push(url);
          return new Response(
            JSON.stringify({
              id: 'term_01JFRESH99',
              worktree_id: 'wt-ello-main',
              status: 'running',
            }),
            { status: 201, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (method === 'POST' && url.includes('/stream-ticket')) {
          streamTicketAttempts += 1;
          if (streamTicketAttempts === 1) {
            return new Response(
              JSON.stringify({
                type: 'urn:ello:error:common.not_found',
                title: 'Not Found',
                status: 404,
                code: 'common.not_found',
                detail: 'Terminal not found',
                origin: 'client',
                retryable: false,
              }),
              {
                status: 404,
                headers: {
                  'Content-Type': 'application/problem+json; charset=utf-8',
                },
              },
            );
          }
          return new Response(
            JSON.stringify({
              ticket: 'ticket_fresh_99',
              expires_at: '2026-12-20T12:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (method === 'DELETE' && url.includes('/v1/terminals/')) {
          deleteTerminalCalls.push(url);
          return new Response(JSON.stringify({ deleted: false }), {
            status: 404,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return baseFetch(input, init);
      },
    };

    renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        tabId="term:term_01JMISSING404"
        backendTerminalId="term_01JMISSING404"
        botId="dev-lead"
        worktreeId="wt-ello-main"
      />,
      { shell: testShell },
    );

    const exitBanner = await screen.findByTestId('terminal-exit-banner');
    expect(exitBanner).toHaveAttribute('data-exit-reason', 'not_found');
    expect(exitBanner).toHaveTextContent(/原附着终端会话已结束或不存在/);
    expect(createTerminalCalls).toEqual([]);

    await user.click(screen.getByTestId('terminal-restart-new-btn'));
    await waitFor(() => {
      expect(createTerminalCalls).toHaveLength(1);
    });
    expect(deleteTerminalCalls).toEqual([]);
  });

  it('shows disconnected error state with Reconnect action and never fabricates mock shell output in production mode', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const testShell = createTestShell(backend);
    let createAttempts = 0;
    const baseFetch = testShell.backend.fetch;
    testShell.shellOptions = {
      ...testShell.shellOptions,
      fetch: async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (
          init?.method ?? (input instanceof Request ? input.method : 'GET')
        ).toUpperCase();
        if (
          method === 'POST' &&
          url.includes('/v1/worktrees/') &&
          url.endsWith('/terminals')
        ) {
          createAttempts += 1;
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'ello-server PTY daemon unavailable',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
        return baseFetch(input, init);
      },
    };

    renderWithProviders(
      <TerminalTab sessionId="s-acl" worktreeId="wt-ello-main" />,
      { shell: testShell },
    );

    await waitFor(() => {
      expect(createAttempts).toBe(1);
    });
    const errorAlert = await screen.findByTestId('terminal-error-state');
    expect(errorAlert).toHaveAttribute('role', 'alert');
    expect(errorAlert).toHaveTextContent('PTY 连接断开');

    // Typing on a disconnected production pane MUST NOT start mock zsh or echo fake shell output
    const surface = screen.getByTestId('terminal-surface');
    surface.focus();
    for (const ch of 'pnpm dev') {
      fireEvent.keyDown(surface, { key: ch });
    }
    fireEvent.keyDown(surface, { key: 'Enter' });
    expect(screen.queryByText(/Started "pnpm dev"/)).not.toBeInTheDocument();
    expect(screen.queryByText(/42 passed/)).not.toBeInTheDocument();

    // Clicking Reconnect retries creating the backend PTY
    await user.click(screen.getByTestId('terminal-reconnect-btn'));
    await waitFor(() => {
      expect(createAttempts).toBe(2);
    });
  });

  it('shows disconnected error state in keepAlive pooled mode when backend connectPty fails and retries on Reconnect', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const testShell = createTestShell(backend);
    let createAttempts = 0;
    const baseFetch = testShell.backend.fetch;
    testShell.shellOptions = {
      ...testShell.shellOptions,
      fetch: async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (
          init?.method ?? (input instanceof Request ? input.method : 'GET')
        ).toUpperCase();
        if (
          method === 'POST' &&
          url.includes('/v1/worktrees/') &&
          url.endsWith('/terminals')
        ) {
          createAttempts += 1;
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.service_unavailable',
              title: 'Service Unavailable',
              status: 503,
              code: 'common.service_unavailable',
              detail: 'PTY backend unreachable',
              origin: 'system',
              retryable: true,
            }),
            {
              status: 503,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
        return baseFetch(input, init);
      },
    };

    renderWithProviders(
      <TerminalTab
        sessionId="s-acl"
        tabId="terminal:prod-error-pool"
        worktreeId="wt-ello-main"
        keepAlive
      />,
      { shell: testShell },
    );

    await waitFor(() => {
      expect(createAttempts).toBe(1);
    });
    const errorAlert = await screen.findByTestId('terminal-error-state');
    expect(errorAlert).toHaveAttribute('role', 'alert');
    expect(errorAlert).toHaveTextContent('PTY 连接断开');

    await user.click(screen.getByTestId('terminal-reconnect-btn'));
    await waitFor(() => {
      expect(createAttempts).toBe(2);
    });
  });

  it('keeps xtermHostRef mounted while showing full-surface error and recovers cleanly when wsUrl transitions from null to ready', async () => {
    class StubWs {
      static readonly OPEN = 1;
      static instances: StubWs[] = [];
      readyState = 0;
      binaryType = 'blob';
      private readonly listeners = new Map<
        string,
        Array<(event?: unknown) => void>
      >();

      constructor(public readonly url: string) {
        StubWs.instances.push(this);
      }

      addEventListener(type: string, cb: (event?: unknown) => void): void {
        const list = this.listeners.get(type) ?? [];
        list.push(cb);
        this.listeners.set(type, list);
      }

      send(): void {
        // noop
      }

      close(): void {
        this.readyState = 3;
      }

      emit(type: string, event: unknown = {}): void {
        if (type === 'open') this.readyState = StubWs.OPEN;
        if (type === 'close') this.readyState = 3;
        for (const cb of this.listeners.get(type) ?? []) {
          cb(event);
        }
      }
    }

    vi.stubGlobal('WebSocket', StubWs);
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue(
      'Mozilla/5.0',
    );
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    try {
      let patchProps!: (patch: Partial<PtyTerminalPaneProps>) => void;
      function Harness(initial: PtyTerminalPaneProps) {
        const [props, setProps] = useState(initial);
        patchProps = (patch) => {
          setProps((prev) => ({ ...prev, ...patch }));
        };
        return <PtyTerminalPane {...props} />;
      }

      const backend = new FakeBackend();
      renderWithProviders(
        <Harness
          paneId="pane-recover"
          cwd="~/code/ello"
          branch="dev"
          wsUrl={null}
        />,
        { shell: createTestShell(backend) },
      );

      // Error overlay is visible, yet xterm host container remains mounted in DOM
      expect(
        await screen.findByTestId('terminal-error-state'),
      ).toBeInTheDocument();
      const hostNode = screen.getByLabelText('终端 pane-recover');
      expect(hostNode).toBeInTheDocument();

      // Transition wsUrl from null -> ready: resets mode/exitState and connects cleanly on the same host node
      act(() => {
        patchProps({
          wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_recover/ws?ticket=ok',
        });
      });

      await waitFor(() => {
        expect(StubWs.instances).toHaveLength(1);
      });
      expect(StubWs.instances[0]?.url).toContain('term_recover');

      act(() => {
        StubWs.instances[0]?.emit('open');
      });

      await waitFor(() => {
        expect(
          screen.queryByTestId('terminal-error-state'),
        ).not.toBeInTheDocument();
      });
      expect(screen.getByLabelText('终端 pane-recover')).toBe(hostNode);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('creates only one fresh WebSocket on non-pooled Reconnect without dialing stale wsUrl, and ignores branch/cwd updates in pooled mode after reconnect', async () => {
    class StubWs {
      static readonly OPEN = 1;
      static instances: StubWs[] = [];
      readyState = 0;
      binaryType = 'blob';
      private readonly listeners = new Map<
        string,
        Array<(event?: unknown) => void>
      >();

      constructor(public readonly url: string) {
        StubWs.instances.push(this);
      }

      addEventListener(type: string, cb: (event?: unknown) => void): void {
        const list = this.listeners.get(type) ?? [];
        list.push(cb);
        this.listeners.set(type, list);
      }

      send(): void {
        // noop
      }

      close(): void {
        this.readyState = 3;
      }

      emit(type: string, event: unknown = {}): void {
        if (type === 'open') this.readyState = StubWs.OPEN;
        if (type === 'close') this.readyState = 3;
        for (const cb of this.listeners.get(type) ?? []) {
          cb(event);
        }
      }
    }

    vi.stubGlobal('WebSocket', StubWs);
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue(
      'Mozilla/5.0',
    );
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    try {
      const user = userEvent.setup();
      const backend = new FakeBackend();

      // Part 1: non-pooled Reconnect must NEVER construct a zombie WebSocket for ticket=old
      let seq = 0;
      const connectNonPooled = vi.fn(() => {
        seq += 1;
        return Promise.resolve({
          wsUrl: `ws://127.0.0.1:8765/v1/terminals/term_${String(seq)}/ws?ticket=t${String(seq)}`,
          terminalId: `term_${String(seq)}`,
        });
      });

      const { unmount } = renderWithProviders(
        <PtyTerminalPane
          paneId="pane-no-zombie"
          cwd="~/code/ello"
          branch="dev"
          connectPty={connectNonPooled}
        />,
        { shell: createTestShell(backend) },
      );

      await waitFor(() => {
        expect(StubWs.instances).toHaveLength(1);
      });
      expect(StubWs.instances[0]?.url).toContain('ticket=t1');

      act(() => {
        StubWs.instances[0]?.emit('error');
      });
      await screen.findByTestId('terminal-error-state');

      await user.click(screen.getByTestId('terminal-reconnect-btn'));
      await waitFor(() => {
        expect(StubWs.instances).toHaveLength(2);
      });
      expect(StubWs.instances.map((s) => s.url)).toEqual([
        'ws://127.0.0.1:8765/v1/terminals/term_1/ws?ticket=t1',
        'ws://127.0.0.1:8765/v1/terminals/term_2/ws?ticket=t2',
      ]);
      unmount();

      // Part 2: pooled cold-start recovery + Reconnect must NOT re-trigger restartPtyEntry when branch/cwd later changes
      StubWs.instances = [];
      let poolSeq = 0;
      const connectPooled = vi.fn(() => {
        poolSeq += 1;
        return Promise.resolve({
          wsUrl: `ws://127.0.0.1:8765/v1/terminals/pool_${String(poolSeq)}/ws?ticket=p${String(poolSeq)}`,
          terminalId: `pool_${String(poolSeq)}`,
        });
      });
      const onDisconnectPty = vi.fn();

      let patchPoolProps!: (patch: Partial<PtyTerminalPaneProps>) => void;
      function PoolHarness(initial: PtyTerminalPaneProps) {
        const [props, setProps] = useState(initial);
        patchPoolProps = (patch) => {
          setProps((prev) => ({ ...prev, ...patch }));
        };
        return <PtyTerminalPane {...props} />;
      }

      renderWithProviders(
        <PoolHarness
          paneId="pane-pool-stable"
          poolKey="terminal:pool-stable:pane-1"
          cwd="~/code/ello"
          branch="dev"
          onDisconnectPty={onDisconnectPty}
        />,
        { shell: createTestShell(backend) },
      );

      // Cold start without connectPty shows error overlay while keeping xtermHostRef mounted
      await screen.findByTestId('terminal-error-state');
      const poolHostNode = screen.getByLabelText('终端 pane-pool-stable');
      expect(poolHostNode).toBeInTheDocument();

      // Late connectPty arrival connects cleanly on the exact same DOM host
      act(() => {
        patchPoolProps({ connectPty: connectPooled });
      });
      await waitFor(() => {
        expect(StubWs.instances).toHaveLength(1);
      });
      act(() => {
        StubWs.instances[0]?.emit('error');
      });
      await screen.findByTestId('terminal-error-state');

      await user.click(screen.getByTestId('terminal-reconnect-btn'));
      await waitFor(() => {
        expect(StubWs.instances).toHaveLength(2);
      });
      act(() => {
        StubWs.instances[1]?.emit('open');
      });
      await waitFor(() => {
        expect(
          screen.queryByTestId('terminal-error-state'),
        ).not.toBeInTheDocument();
      });
      expect(screen.getByLabelText('终端 pane-pool-stable')).toBe(poolHostNode);

      const disconnectsAfterReconnect = onDisconnectPty.mock.calls.length;

      // Updating branch / cwd genuinely re-renders PtyTerminalPane and must NOT falsely restart the live pooled PTY
      act(() => {
        patchPoolProps({
          cwd: '~/code/ello-wt2',
          branch: 'feat/branch-change',
        });
      });
      await waitFor(() => {
        expect(screen.getByTestId('terminal-microbar')).toHaveTextContent(
          'ello-wt2 · feat/branch-change',
        );
      });
      expect(connectPooled).toHaveBeenCalledTimes(2);
      expect(StubWs.instances).toHaveLength(2);
      expect(onDisconnectPty).toHaveBeenCalledTimes(disconnectsAfterReconnect);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
