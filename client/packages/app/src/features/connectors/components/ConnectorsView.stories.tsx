import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type ReactNode } from 'react';

import { ConnectorsView } from './ConnectorsView';

import { ConnectionProvider } from '@/features/connection';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyConnectorsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.workbench.connectors = [];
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

const meta = {
  title: 'Connectors/ConnectorsView',
  component: ConnectorsView,
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="h-[620px] w-full bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ConnectorsView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const ConfigExpanded: Story = {
  args: {
    defaultExpandFirst: true,
  },
};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <EmptyConnectorsBoundary>
        <Story />
      </EmptyConnectorsBoundary>
    ),
  ],
};
