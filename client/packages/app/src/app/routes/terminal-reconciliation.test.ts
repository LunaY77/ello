// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  buildTerminalRuntimeIndex,
  reconcileBackgroundProcesses,
  resolveActiveSpaceWorktreeId,
  resolveTerminalRuntimeInfo,
} from './terminal-reconciliation';

import type { ListeningPort, TerminalSnapshot } from '@/lib/api';
import { createHomeTab, type BotSpace } from '@/store/workbench';

function makeTerm(overrides: Partial<TerminalSnapshot> = {}): TerminalSnapshot {
  return {
    id: 'term_backend_1',
    worktree_id: 'wt_1',
    title: 'zsh',
    shell: '/bin/zsh',
    cwd: '/repo',
    cols: 120,
    rows: 36,
    pid: 48200,
    pgid: 48200,
    status: 'running',
    attached_clients: 0,
    has_active_foreground_process: true,
    active_process_count: 1,
    foreground_process: {
      pid: 48219,
      name: 'node',
      cmdline: 'node dev-server',
    },
    created_at: '2026-12-20T10:00:00Z',
    exit_code: null,
    exited_at: null,
    ...overrides,
  };
}

function makePort(overrides: Partial<ListeningPort> = {}): ListeningPort {
  return {
    worktree_id: 'wt_1',
    terminal_id: 'term_backend_1',
    pid: 48219,
    port: 18765,
    host: '127.0.0.1',
    process_name: 'node',
    url: 'http://127.0.0.1:18765',
    ...overrides,
  };
}

describe('terminal-reconciliation', () => {
  it('resolves worktreeId prioritizing terminal tab, then session, then bot primary worktree', () => {
    const homeTab = createHomeTab('b1');
    const spaceWithTerminal: BotSpace = {
      activeSessionId: 'home:b1',
      layoutsBySessionId: {
        'home:b1': {
          type: 'group',
          id: 'g-primary',
          tabs: ['home:b1', 'term:1'],
          active: 'home:b1',
        },
      },
      tabsById: {
        [homeTab.id]: homeTab,
        'term:1': {
          id: 'term:1',
          kind: 'terminal',
          title: 'zsh',
          worktreeId: 'wt_term',
        },
      },
      focusedGroupIdBySessionId: { 'home:b1': 'g-primary' },
    };
    expect(
      resolveActiveSpaceWorktreeId({
        space: spaceWithTerminal,
        routeSessionWorktreeId: 'wt_ses',
        bot: { id: 'b1', project_ids: ['p1'] },
        bootstrapWorktrees: [
          { id: 'wt_primary', project_id: 'p1', is_primary: true },
        ],
      }),
    ).toBe('wt_term');

    expect(
      resolveActiveSpaceWorktreeId({
        space: null,
        routeSessionWorktreeId: null,
        bot: { id: 'b1', project_ids: ['p1'] },
        bootstrapWorktrees: [
          { id: 'wt_sec', project_id: 'p1', is_primary: false },
          { id: 'wt_primary', project_id: 'p1', is_primary: true },
        ],
      }),
    ).toBe('wt_primary');
  });

  it('populates real pid and sorted ports for open tabs, drops exited detached terminals, and recovers running headless terminals on refresh', () => {
    const runningOpen = makeTerm({
      id: 'term_open_1',
      pid: 1000,
      foreground_process: {
        pid: 1011,
        name: 'vite',
        cmdline: 'vite dev',
      },
    });
    const exitedDetached = makeTerm({
      id: 'term_exited_2',
      status: 'exited',
      has_active_foreground_process: false,
      active_process_count: 0,
      foreground_process: null,
    });
    const recoveredAfterReload = makeTerm({
      id: 'term_recovered_3',
      pid: 48200,
      foreground_process: {
        pid: 48219,
        name: 'node',
        cmdline: 'node dev-server',
      },
    });
    const idleBackendShell = makeTerm({
      id: 'term_idle_4',
      pid: 9999,
      has_active_foreground_process: false,
      active_process_count: 0,
      foreground_process: null,
    });

    const ports: ListeningPort[] = [
      makePort({ terminal_id: 'term_open_1', pid: 1011, port: 5173 }),
      // Matches recovered terminal via pid even when terminal_id is null
      makePort({ terminal_id: null, pid: 48219, port: 18765 }),
      makePort({ terminal_id: 'term_recovered_3', pid: 48219, port: 4173 }),
    ];

    const index = buildTerminalRuntimeIndex(
      [runningOpen, exitedDetached, recoveredAfterReload, idleBackendShell],
      ports,
    );
    expect(resolveTerminalRuntimeInfo(index, 'term_recovered_3')).toMatchObject(
      {
        pid: 48219,
        ports: [4173, 18765],
        isRunning: true,
        commandLabel: 'node dev-server',
      },
    );

    const reconciled = reconcileBackgroundProcesses({
      openActiveTabs: [
        {
          tab: {
            id: 'tab_term_open',
            kind: 'terminal',
            title: 'zsh',
            terminalId: 'term_open_1',
          },
          localTid: 'term_open_1',
          backendTerminalId: 'term_open_1',
          localLabel: 'vite dev',
        },
      ],
      openTerminalBackendIds: new Set(['term_open_1']),
      detachedItems: [
        {
          id: 'term_exited_2',
          terminalId: 'term_exited_2',
          label: 'old-server',
          hasOpenTab: false,
        },
        {
          id: 'term_missing_99',
          terminalId: 'term_missing_99',
          label: 'gone-server',
          hasOpenTab: false,
        },
      ],
      backendTerminals: [
        runningOpen,
        exitedDetached,
        recoveredAfterReload,
        idleBackendShell,
      ],
      backendPorts: ports,
      backendLoaded: true,
    });

    expect(reconciled).toEqual([
      {
        id: 'tab_term_open',
        terminalId: 'term_open_1',
        tabId: 'tab_term_open',
        label: 'vite dev',
        pid: 1011,
        ports: [5173],
        hasOpenTab: true,
      },
      {
        id: 'term_recovered_3',
        terminalId: 'term_recovered_3',
        label: 'node dev-server',
        pid: 48219,
        ports: [4173, 18765],
        hasOpenTab: false,
      },
    ]);
  });
});
