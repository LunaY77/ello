import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  connectionOf,
  DEGRADED_HEALTH,
  HEALTHY_HEALTH,
  OVERFLOW_HEALTH,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';
import { StatusSection } from './StatusSection';

const meta = {
  title: 'Settings/StatusSection',
  component: StatusSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[calc(640rem/14)] py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof StatusSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ phase: 'live', health: HEALTHY_HEALTH })}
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
        connection={connectionOf({
          phase: 'offline',
          health: null,
          everLive: false,
        })}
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
        connection={connectionOf({ phase: 'live', health: null })}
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
        connection={connectionOf({ phase: 'live', health: DEGRADED_HEALTH })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div
        tabIndex={0}
        aria-label="滚动内容"
        className="max-h-[560px] overflow-y-auto pr-1"
      >
        <SettingsStoryBoundary
          connection={connectionOf({ phase: 'live', health: OVERFLOW_HEALTH })}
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
        connection={connectionOf({ phase: 'live', health: HEALTHY_HEALTH })}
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
          connection={connectionOf({ phase: 'live', health: HEALTHY_HEALTH })}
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
          connection={connectionOf({ phase: 'live', health: OVERFLOW_HEALTH })}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
