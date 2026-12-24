import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type {
  LauncherRecentSession,
  LauncherWorkspaceFile,
} from './new-tab-launcher-helpers';
import { NewTabLauncher } from './NewTabLauncher';

import { getPrefsActions, getPrefsState } from '@/store/prefs';

const SAMPLE_RECENTS: readonly LauncherRecentSession[] = [
  {
    id: 'sess-1',
    title: 'OneBot 连接器拆分',
    status: 'needs_you',
    ageLabel: '2m',
  },
  {
    id: 'sess-2',
    title: '侧栏对齐检查',
    status: 'running',
    ageLabel: '8m',
  },
  {
    id: 'sess-3',
    title: '发布说明整理',
    status: 'idle',
    ageLabel: '1h',
  },
];

const SAMPLE_FILES: readonly LauncherWorkspaceFile[] = [
  {
    path: 'client/src/AppSidebar.tsx',
    fileName: 'AppSidebar.tsx',
    dirTail: 'src',
    flag: 'M',
  },
  {
    path: 'client/src/TopBar.tsx',
    fileName: 'TopBar.tsx',
    dirTail: 'src',
    flag: 'M',
  },
  {
    path: 'client/src/NewTabLauncher.tsx',
    fileName: 'NewTabLauncher.tsx',
    dirTail: 'src',
    flag: 'A',
  },
  {
    path: 'client/src/workbench.ts',
    fileName: 'workbench.ts',
    dirTail: 'src',
    flag: 'M',
  },
];

const CJK_RE = /[\u4e00-\u9fff]/;

describe('NewTabLauncher', () => {
  const originalLocale = getPrefsState().locale;

  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  afterEach(() => {
    cleanup();
    getPrefsActions().setLocale(originalLocale);
  });

  it('auto-focuses Omnibox, re-focuses and selects query on focusSignal, navigates with 0ms transition-none arrows, and handles Escape two-step dismiss', async () => {
    const user = userEvent.setup();
    const onNewChat = vi.fn();
    const onOpenTerminal = vi.fn();
    const onOpenBrowser = vi.fn();
    const onOpenCode = vi.fn();
    const onOpenRecentSession = vi.fn();
    const onViewAllChats = vi.fn();
    const onDismiss = vi.fn();

    const { container, rerender } = render(
      <NewTabLauncher
        botName="@后端"
        defaultModel="claude-opus-4-6"
        worktreePath="/Users/alice/Documents/Code/ello"
        branch="feat/launcher"
        detectedPortLabel="localhost:5173"
        recentSessions={SAMPLE_RECENTS}
        totalRecentCount={12}
        changedFiles={SAMPLE_FILES}
        totalChangedCount={4}
        isActive
        focusSignal={0}
        compactOverride={false}
        isMac
        onNewChat={onNewChat}
        onOpenTerminal={onOpenTerminal}
        onOpenBrowser={onOpenBrowser}
        onOpenCode={onOpenCode}
        onOpenRecentSession={onOpenRecentSession}
        onViewAllChats={onViewAllChats}
        onDismiss={onDismiss}
      />,
    );

    // 1. Auto-focused Pill Omnibox & zero nested buttons
    const input = screen.getByTestId<HTMLInputElement>(
      'new-tab-launcher-input',
    );
    expect(document.activeElement).toBe(input);
    expect(container.querySelectorAll('button button')).toHaveLength(0);

    // 2. Strips @ prefix on bot name, shows model metadata in full-width mode, and renders zero avatars in recents
    expect(
      screen.getByTestId('launcher-action-meta-new-chat'),
    ).toHaveTextContent('后端 · claude-opus-4-6');
    const recentsSection = screen.getByTestId('new-tab-launcher-recents');
    expect(recentsSection.textContent).not.toContain('@');
    expect(
      recentsSection.querySelectorAll('[data-slot="bot-avatar"]'),
    ).toHaveLength(0);

    // 3. Keyboard ↑/↓ switches selection instantaneously with transition-none
    const rowNewChat = screen.getByTestId('launcher-row-action-new-chat');
    const rowTerminal = screen.getByTestId('launcher-row-action-terminal');
    expect(rowNewChat).toHaveAttribute('data-selected', 'true');
    expect(rowNewChat.className).toContain('transition-none');
    expect(rowTerminal).toHaveAttribute('data-selected', 'false');

    fireEvent.keyDown(input, { key: 'ArrowDown' });
    expect(rowNewChat).toHaveAttribute('data-selected', 'false');
    expect(rowTerminal).toHaveAttribute('data-selected', 'true');

    // Enter activates currently highlighted item in-place
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onOpenTerminal).toHaveBeenCalledWith({ openInRightSplit: false });

    // Cmd+Enter activates item in right split
    fireEvent.keyDown(input, { key: 'Enter', metaKey: true });
    expect(onOpenTerminal).toHaveBeenLastCalledWith({ openInRightSplit: true });

    // 4. Row-end Columns2 button splits directly to the right
    await user.click(screen.getByTestId('launcher-action-split-code'));
    expect(onOpenCode).toHaveBeenCalledWith({ openInRightSplit: true });

    // 5. Cmd+Click on recent session opens in right split; normal click opens in-place
    const recentBtn = screen.getByTestId('launcher-recent-sess-1');
    fireEvent.click(recentBtn, { metaKey: true });
    expect(onOpenRecentSession).toHaveBeenCalledWith(SAMPLE_RECENTS[0], {
      openInRightSplit: true,
    });
    fireEvent.click(recentBtn);
    expect(onOpenRecentSession).toHaveBeenLastCalledWith(SAMPLE_RECENTS[0], {
      openInRightSplit: false,
    });

    // 6. All chats button triggers onViewAllChats
    await user.click(screen.getByTestId('new-tab-launcher-all-chats'));
    expect(onViewAllChats).toHaveBeenCalledTimes(1);

    // 7. Typing a URL prepends dynamic "打开网址" row at index 0 & Enter opens browser with normalized URL
    await user.type(input, 'localhost:5173');
    expect(screen.getByTestId('launcher-row-action-open-url')).toHaveAttribute(
      'data-selected',
      'true',
    );
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onOpenBrowser).toHaveBeenCalledWith({
      url: 'http://localhost:5173',
      openInRightSplit: false,
    });

    // 8. Idempotent focusSignal increment re-focuses and selects existing query
    input.blur();
    expect(document.activeElement).not.toBe(input);
    rerender(
      <NewTabLauncher
        botName="@后端"
        defaultModel="claude-opus-4-6"
        worktreePath="/Users/alice/Documents/Code/ello"
        branch="feat/launcher"
        detectedPortLabel="localhost:5173"
        recentSessions={SAMPLE_RECENTS}
        totalRecentCount={12}
        changedFiles={SAMPLE_FILES}
        totalChangedCount={4}
        isActive
        focusSignal={1}
        compactOverride={false}
        isMac
        onNewChat={onNewChat}
        onOpenTerminal={onOpenTerminal}
        onOpenBrowser={onOpenBrowser}
        onOpenCode={onOpenCode}
        onOpenRecentSession={onOpenRecentSession}
        onViewAllChats={onViewAllChats}
        onDismiss={onDismiss}
      />,
    );
    expect(document.activeElement).toBe(input);
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe('localhost:5173'.length);

    // 9. First Escape clears query without dismissing; second Escape on empty input dismisses tab
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(input.value).toBe('');
    expect(onDismiss).not.toHaveBeenCalled();

    fireEvent.keyDown(input, { key: 'Escape' });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it('adapts cleanly to < 640px compact split pane mode and renders zero CJK leakage in English locale', async () => {
    getPrefsActions().setLocale('en');
    const user = userEvent.setup();
    const onOpenCode = vi.fn();

    const { container } = render(
      <NewTabLauncher
        botName="Backend"
        defaultModel="claude-opus-4-6"
        worktreePath="/Users/alice/Code/ello"
        branch="feat/launcher"
        detectedPortLabel="localhost:5173"
        recentSessions={[
          {
            id: 'en-s1',
            title: 'OneBot Connector Split',
            status: 'running',
            ageLabel: '2m',
          },
        ]}
        totalRecentCount={8}
        changedFiles={SAMPLE_FILES}
        totalChangedCount={4}
        compactOverride
        isMac={false}
        onNewChat={vi.fn()}
        onOpenTerminal={vi.fn()}
        onOpenBrowser={vi.fn()}
        onOpenCode={onOpenCode}
        onOpenRecentSession={vi.fn()}
        onViewAllChats={vi.fn()}
        onDismiss={vi.fn()}
      />,
    );

    const root = screen.getByTestId('new-tab-launcher');
    expect(root).toHaveAttribute('data-compact', 'true');
    expect(root.className).toContain('pt-[32px]');
    expect(root.className).toContain('px-[20px]');

    // Compact mode hides row-end split buttons, shortens New Chat meta, and caps files at 3
    expect(
      screen.queryByTestId('launcher-action-split-new-chat'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('launcher-action-meta-new-chat'),
    ).toHaveTextContent('Backend');
    expect(
      screen.getByTestId('launcher-action-meta-new-chat').textContent,
    ).not.toContain('claude-opus-4-6');
    expect(screen.getAllByTestId(/^launcher-row-file-/)).toHaveLength(3);

    // Clicking a changed file opens it in CodeBrowserPanel
    await user.click(screen.getByTestId('launcher-file-AppSidebar.tsx'));
    expect(onOpenCode).toHaveBeenCalledWith({
      filePath: 'client/src/AppSidebar.tsx',
      openInRightSplit: false,
    });

    // Zero Chinese characters in English locale (text + attributes)
    expect(container.textContent).not.toMatch(CJK_RE);
    for (const el of container.querySelectorAll(
      '[aria-label], [title], [placeholder]',
    )) {
      for (const attr of ['aria-label', 'title', 'placeholder']) {
        const val = el.getAttribute(attr);
        if (val) {
          expect(val).not.toMatch(CJK_RE);
        }
      }
    }

    // Empty filter state
    const input = screen.getByTestId('new-tab-launcher-input');
    await user.type(input, 'no-such-match-xyz');
    expect(screen.getByTestId('new-tab-launcher-empty')).toBeVisible();
    expect(container.textContent).not.toMatch(CJK_RE);
  });
});
