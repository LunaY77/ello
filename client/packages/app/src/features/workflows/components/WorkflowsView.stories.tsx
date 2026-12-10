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

export const NewDialogOpen: Story = {
  decorators: [
    (Story) => (
      <OpenNewDialog>
        <Story />
      </OpenNewDialog>
    ),
  ],
};
