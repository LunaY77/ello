import type { Meta, StoryObj } from '@storybook/react-vite';

import { TerminalPortPill } from './TerminalPortPill';

const meta: Meta<typeof TerminalPortPill> = {
  title: 'WorkspacePanel/TerminalPortPill',
  component: TerminalPortPill,
  parameters: { layout: 'padded' },
};

export default meta;
type Story = StoryObj<typeof TerminalPortPill>;

export const SinglePort: Story = {
  args: {
    worktreeId: 'wt_demo',
    portsOverride: [{ port: 5173, label: 'vite' }],
    onOpenPreview: () => undefined,
  },
};

export const MultiplePorts: Story = {
  args: {
    worktreeId: 'wt_demo',
    portsOverride: [
      { port: 5173, label: 'vite' },
      { port: 6006, label: 'storybook' },
      { port: 8787, label: 'uvicorn' },
    ],
    onOpenPreview: () => undefined,
  },
};

export const EmptyHidden: Story = {
  render: () => (
    <div className="rounded border border-border bg-card p-3 text-xs text-muted-foreground">
      <span>Terminal top bar (port pill hidden when no ports are active)</span>
      <TerminalPortPill
        worktreeId="wt_demo"
        portsOverride={[]}
        onOpenPreview={() => undefined}
      />
    </div>
  ),
};
