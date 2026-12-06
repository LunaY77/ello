import type { Meta, StoryObj } from '@storybook/react-vite';

import { ConnectionSection } from './ConnectionSection';
import {
  connectionOf,
  DEGRADED_HEALTH,
  HEALTHY_HEALTH,
  OVERFLOW_HEALTH,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/ConnectionSection',
  component: ConnectionSection,
  decorators: [
    (Story) => (
      <div className="mx-auto min-h-[120px] w-full max-w-[calc(640rem/14)] py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ConnectionSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{ source: 'local', baseUrl: 'http://127.0.0.1:8765' }}
        connection={connectionOf({ health: HEALTHY_HEALTH })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'manual',
          baseUrl: 'https://ello.example.com',
        }}
        connection={connectionOf({ health: null })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ phase: 'connecting', health: null })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'manual',
          baseUrl: 'https://ello.example.com',
        }}
        connection={connectionOf({
          phase: 'offline',
          health: DEGRADED_HEALTH,
        })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[340px]">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'manual',
            baseUrl:
              'https://ello-gateway.internal.example.com:18765/workspaces/team-alpha/environments/production/shell',
          }}
          connection={connectionOf({ health: OVERFLOW_HEALTH })}
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{ source: 'local', baseUrl: 'http://127.0.0.1:8765' }}
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        theme="light"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Dark: Story = {
  decorators: [
    (Story) => (
      <div className="dark rounded-xl bg-background p-6 text-foreground">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'manual',
            baseUrl: 'https://ello.example.com',
          }}
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const WorstCase: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'manual',
            baseUrl:
              'https://ello-gateway.internal.example.com:18765/workspaces/team-alpha/environments/production/shell',
          }}
          connection={connectionOf({
            phase: 'offline',
            health: OVERFLOW_HEALTH,
          })}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
