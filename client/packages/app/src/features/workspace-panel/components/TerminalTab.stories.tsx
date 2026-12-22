import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { usePtyStore } from '../model/pty-store';
import {
  registerOfflineMockShellFactory,
  type PtyLogEntry,
} from '../model/pty-transport';

import { TerminalTab, type TerminalTabProps } from './TerminalTab';

import { createMockZshSession } from '@/testing/mock-zsh';

registerOfflineMockShellFactory(createMockZshSession);

const SAMPLE_LOGS: PtyLogEntry[] = [
  { id: 'log-1', kind: 'cmd', text: 'pnpm --dir client test' },
  {
    id: 'log-2',
    kind: 'out',
    text: 'PASS client/packages/app/src/features/workspace-panel/components/TerminalTab.test.tsx:24',
  },
  {
    id: 'log-3',
    kind: 'err',
    text: 'FAIL client/packages/app/src/features/workspace-panel/model/pty-theme.ts:44 (contrast check)',
  },
  {
    id: 'log-4',
    kind: 'ok',
    text: 'Docs: https://docs.ello.dev/workbench/terminal · 42 passed in 2.74s',
  },
  {
    id: 'log-5',
    kind: 'out',
    text: '\x1b[7m INVERTED \x1b[0m \x1b[30;47m black-on-white \x1b[0m \x1b[37;40m white-on-black \x1b[0m',
  },
];

const WORST_CASE_LOGS: PtyLogEntry[] = [
  {
    id: 'wc-1',
    kind: 'cmd',
    text: 'pytest -vv packages/very-long-workspace-directory-name/submodules/authentication/tests/test_session_lifecycle_and_token_rotation.py',
  },
  {
    id: 'wc-2',
    kind: 'err',
    text: 'Traceback at client/packages/app/src/features/workspace-panel/components/extremely-long-nested-module-name/PtyTerminalPane.tsx:184:12',
  },
  {
    id: 'wc-3',
    kind: 'out',
    text: 'ERROR: Assertion failed while verifying ANSI black/white contrast across light and dark themes with zero-width inert keep-alive containers.',
  },
  {
    id: 'wc-4',
    kind: 'out',
    text: 'Reference: client/packages/app/src/features/workspace-panel/model/pty-theme.ts:51 · https://localhost:5173/sessions/s-very-long-identifier',
  },
];

function SeedTerminalState({ mode }: { mode: 'default' | 'split' | 'empty' }) {
  useEffect(() => {
    const store = usePtyStore.getState();
    if (mode === 'empty') {
      store.reset({ empty: true });
    } else if (mode === 'split') {
      store.reset({ panes: 2, split: 'horizontal' });
    } else {
      store.reset();
    }
    return () => {
      usePtyStore.getState().reset();
    };
  }, [mode]);
  return null;
}

interface TerminalStoryHostProps extends TerminalTabProps {
  seedMode?: 'default' | 'split' | 'empty';
  widthClass?: string;
}

function TerminalStoryHost({
  seedMode = 'default',
  widthClass = 'w-[560px]',
  ...props
}: TerminalStoryHostProps) {
  return (
    <div
      className={`h-[460px] max-w-full overflow-hidden rounded-lg border border-border bg-card ${widthClass}`}
    >
      <SeedTerminalState mode={seedMode} />
      <TerminalTab {...props} />
    </div>
  );
}

const meta: Meta<typeof TerminalStoryHost> = {
  title: 'WorkspacePanel/TerminalTab',
  component: TerminalStoryHost,
  args: {
    sessionId: 's-acl',
    seedMode: 'default',
    widthClass: 'w-[560px]',
    offlineMock: true,
  },
};

export default meta;
type Story = StoryObj<typeof TerminalStoryHost>;

export const Default: Story = {
  args: {
    initialLogs: SAMPLE_LOGS,
  },
};

export const SplitHorizontal: Story = {
  args: {
    seedMode: 'split',
    initialLogs: SAMPLE_LOGS,
  },
};

export const SearchActive: Story = {
  args: {
    initialLogs: SAMPLE_LOGS,
    initialSearchOpen: true,
    initialSearchQuery: 'pty-theme',
  },
};

export const SearchNoMatches: Story = {
  args: {
    initialLogs: SAMPLE_LOGS,
    initialSearchOpen: true,
    initialSearchQuery: 'no-such-symbol',
  },
};

export const ProcessExited: Story = {
  args: {
    initialLogs: SAMPLE_LOGS,
    exitStateOverride: { code: 137, reason: 'exit' },
  },
};

export const Disconnected: Story = {
  args: {
    initialLogs: SAMPLE_LOGS,
    exitStateOverride: { code: null, reason: 'disconnect' },
  },
};

export const NarrowSidebar: Story = {
  args: {
    widthClass: 'w-[360px]',
    initialLogs: SAMPLE_LOGS,
    initialSearchOpen: true,
    initialSearchQuery: 'PASS',
    exitStateOverride: { code: 1, reason: 'exit' },
  },
};

export const WorstCase: Story = {
  args: {
    seedMode: 'split',
    widthClass: 'w-[320px]',
    initialLogs: WORST_CASE_LOGS,
    initialSearchOpen: true,
    initialSearchQuery: 'PtyTerminalPane',
    exitStateOverride: { code: 137, reason: 'exit' },
  },
};

export const Empty: Story = {
  args: {
    seedMode: 'empty',
  },
};

export const Loading: Story = {
  args: {
    loadingOverride: true,
  },
};

export const Error: Story = {
  args: {
    errorOverride:
      'WebSocket PTY 通道已断开（1006），请确认后端 ello-pty 守护进程运行中。',
  },
};
