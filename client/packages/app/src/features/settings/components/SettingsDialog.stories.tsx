import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  connectionOf,
  HEALTHY_HEALTH,
  OVERFLOW_AGENTS,
} from './settings-story-data';
import { SettingsDialog } from './SettingsDialog';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/SettingsDialog',
  component: SettingsDialog,
  decorators: [
    (Story) => (
      <div className="min-h-[120px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof SettingsDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        dialog="settings"
        settingsTab="appearance"
        connection={connectionOf({ health: HEALTHY_HEALTH })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const General: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        dialog="settings"
        settingsTab="general"
        connection={connectionOf({ health: HEALTHY_HEALTH })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Search: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        dialog="settings"
        settingsTab="search"
        connection={connectionOf({ health: HEALTHY_HEALTH })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Engines: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        dialog="settings"
        settingsTab="engines"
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
        dialog="settings"
        settingsTab="status"
        connection={connectionOf({ phase: 'connecting', health: null })}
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
        dialog="settings"
        settingsTab="agents"
        agents={{ byName: {}, status: 'loading' }}
        connection={connectionOf()}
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
        dialog="settings"
        settingsTab="models"
        models={{ status: 'error', source: null }}
        connection={connectionOf()}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        dialog="settings"
        settingsTab="agents"
        agents={{ byName: OVERFLOW_AGENTS, status: 'ready' }}
        connection={connectionOf()}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};
