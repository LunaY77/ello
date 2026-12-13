import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type ReactNode } from 'react';

import { ConnectorsView } from './ConnectorsView';

import { ConnectionProvider } from '@/features/connection';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyConnectorsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.connectors = [];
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

function GitHubConnectorBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    const stamp = '2026-12-13T08:00:00Z';
    backend.connectors = [
      {
        id: 'conn_gh_story',
        kind: 'github',
        name: 'GitHub',
        mark: 'GH',
        enabled: true,
        connection_state: 'connected',
        transport_mode: 'polling',
        endpoint: null,
        app_id: null,
        has_secret: false,
        secret_source: 'none',
        has_encrypt_key: false,
        encrypt_key_source: 'none',
        config: { auth_mode: 'gh_cli', host: 'github.com' },
        default_bot_id: backend.bots[0]?.id ?? null,
        allowed_bot_ids: backend.bots[0]?.id ? [backend.bots[0].id] : [],
        whitelist_count: 1,
        last_connected_at: stamp,
        last_error: null,
        revision: 1,
        created_at: stamp,
        updated_at: stamp,
      },
      ...backend.connectors,
    ];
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

export const Empty: Story = {
  decorators: [
    (Story) => (
      <EmptyConnectorsBoundary>
        <Story />
      </EmptyConnectorsBoundary>
    ),
  ],
};

export const GitHubConnected: Story = {
  decorators: [
    (Story) => (
      <GitHubConnectorBoundary>
        <Story />
      </GitHubConnectorBoundary>
    ),
  ],
};
