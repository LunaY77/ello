import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  SpaceTabBar,
  type BackgroundProcessItem,
  type PendingCloseTerminalTarget,
} from './SpaceTabBar';

import { getPrefsActions } from '@/store/prefs';
import type { BotSpaceLayout } from '@/store/workbench';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_LAYOUT: BotSpaceLayout = {
  primary: {
    tabs: [
      { id: 'home', kind: 'home', title: 'Home', pinned: true },
      {
        id: 'term-1',
        kind: 'terminal',
        title: 'dev-server',
        terminalId: 'term_live_1',
        hasActiveProcess: true,
      },
    ],
    activeTabId: 'term-1',
  },
  secondary: null,
  focusedPane: 'primary',
  splitRatio: 0.5,
};

describe('SpaceTabBar active terminal close popover & background process pill', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders anchored close confirmation popover on the tab close button with view-only and terminate actions', async () => {
    const user = userEvent.setup();
    const onViewOnly = vi.fn();
    const onTerminate = vi.fn();
    const pending: PendingCloseTerminalTarget = {
      pane: 'primary',
      tabId: 'term-1',
      commandLabel: 'node dev-server',
      pid: 48219,
      ports: [18765],
    };

    renderWithProviders(
      <SpaceTabBar
        spaceKind="bot"
        layout={SAMPLE_LAYOUT}
        pendingCloseTerminal={pending}
        onCloseTerminalViewOnly={onViewOnly}
        onTerminateAndCloseTerminal={onTerminate}
        onSelectTab={vi.fn()}
        onCloseTab={vi.fn()}
        onReorderTab={vi.fn()}
        onMoveTabAcrossPanes={vi.fn()}
        onToggleSplit={vi.fn()}
        onFocusPane={vi.fn()}
      />,
    );

    const popover = await screen.findByTestId('terminal-close-confirm-popover');
    expect(popover).toHaveTextContent('终端有运行中进程');
    expect(
      within(popover).getByTestId('terminal-close-confirm-summary'),
    ).toHaveTextContent('node dev-server · PID 48219 · :18765');

    await user.click(
      within(popover).getByTestId('terminal-close-view-only-btn'),
    );
    expect(onViewOnly).toHaveBeenCalledWith(pending);

    await user.click(
      within(popover).getByTestId('terminal-close-terminate-btn'),
    );
    expect(onTerminate).toHaveBeenCalledWith(pending);
  });

  it('renders topbar background process pill and interactive list popover with open/stop/stop-all actions', async () => {
    const user = userEvent.setup();
    const onFocus = vi.fn();
    const onStop = vi.fn();
    const onStopAll = vi.fn();
    const procs: BackgroundProcessItem[] = [
      {
        id: 'bg-1',
        terminalId: 'term_live_1',
        label: 'node dev-server',
        pid: 48219,
        ports: [18765],
        hasOpenTab: false,
      },
      {
        id: 'bg-2',
        terminalId: 'term_live_2',
        tabId: 'term-2',
        pane: 'primary',
        label: 'pnpm storybook',
        pid: 51002,
        ports: [6006],
        hasOpenTab: true,
      },
    ];

    renderWithProviders(
      <SpaceTabBar
        spaceKind="bot"
        layout={SAMPLE_LAYOUT}
        backgroundProcesses={procs}
        onFocusBackgroundProcess={onFocus}
        onStopBackgroundProcess={onStop}
        onStopAllBackgroundProcesses={onStopAll}
        onSelectTab={vi.fn()}
        onCloseTab={vi.fn()}
        onReorderTab={vi.fn()}
        onMoveTabAcrossPanes={vi.fn()}
        onToggleSplit={vi.fn()}
        onFocusPane={vi.fn()}
      />,
    );

    const pill = screen.getByTestId('space-bg-processes-pill');
    expect(pill).toHaveTextContent('2 后台进程');

    await user.click(pill);
    const popover = await screen.findByTestId('space-bg-processes-popover');
    expect(popover).toHaveTextContent('后台进程 (2)');
    expect(popover).toHaveTextContent('node dev-server');
    expect(popover).toHaveTextContent('PID 48219 · :18765');

    await user.click(within(popover).getByTestId('space-bg-process-stop-bg-1'));
    expect(onStop).toHaveBeenCalledWith(procs[0]);

    await user.click(
      within(popover).getByTestId('space-bg-processes-stop-all'),
    );
    expect(onStopAll).toHaveBeenCalledTimes(1);
  });
});
