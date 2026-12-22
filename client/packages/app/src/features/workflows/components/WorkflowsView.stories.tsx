import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, useState, type ReactNode } from 'react';

import { NewWorkflowDialog } from './NewWorkflowDialog';
import { WorkflowsView } from './WorkflowsView';

import { ConnectionProvider } from '@/features/connection';
import { getOverlaysActions } from '@/store/overlays';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyWorkflowsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.workflows = [];
    return createTestShell(backend);
  });
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

function OpenNewDialog({ children }: { children: ReactNode }) {
  useLayoutEffect(() => {
    getOverlaysActions().openDialog('new-workflow');
    return () => {
      getOverlaysActions().openDialog(null);
    };
  }, []);
  return children;
}

const meta = {
  title: 'Workflows/WorkflowsView',
  component: WorkflowsView,
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-full bg-background">
        <Story />
        <NewWorkflowDialog />
      </div>
    ),
  ],
} satisfies Meta<typeof WorkflowsView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <EmptyWorkflowsBoundary>
        <Story />
      </EmptyWorkflowsBoundary>
    ),
  ],
};

function WithOnceWaitsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? 'bot_lead';
    backend.workflows.push({
      id: 'wf_wait_pr_demo',
      name: '监听 PR #343 CI 检查',
      bot_id: botId,
      project_id: null,
      worktree_id: null,
      trigger_kind: 'event',
      schedule_expr: 'github.pr_checks_finished',
      timezone: 'Asia/Shanghai',
      prompt: '检查 PR #343 状态',
      enabled: true,
      precheck_cmd: null,
      precheck_timeout_s: 30,
      overlap_policy: 'skip',
      delivery_policy: 'on_non_empty',
      target_connector_id: null,
      target_peer_id: null,
      last_run_id: null,
      last_status: 'idle',
      next_fire_at: null,
      revision: 1,
      once: true,
      deadline_at: '2026-12-21T10:00:00.000Z',
      work_item_id: 'witem_343',
      created_at: '2026-12-20T01:00:00.000Z',
      updated_at: '2026-12-20T01:00:00.000Z',
    });
    return createTestShell(backend);
  });
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

export const NewDialogOpen: Story = {
  decorators: [
    (Story) => (
      <OpenNewDialog>
        <Story />
      </OpenNewDialog>
    ),
  ],
};

export const WithOnceWaits: Story = {
  decorators: [
    (Story) => (
      <WithOnceWaitsBoundary>
        <Story />
      </WithOnceWaitsBoundary>
    ),
  ],
};
