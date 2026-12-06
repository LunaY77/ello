import type { Meta, StoryObj } from '@storybook/react-vite';

import { AgentsSection } from './AgentsSection';
import { OVERFLOW_AGENTS, SAMPLE_AGENTS } from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/AgentsSection',
  component: AgentsSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[calc(640rem/14)] py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof AgentsSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary agents={{ byName: {}, status: 'ready' }}>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary agents={{ byName: {}, status: 'loading' }}>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary agents={{ byName: {}, status: 'error' }}>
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
          agents={{ byName: OVERFLOW_AGENTS, status: 'ready' }}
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
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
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
          agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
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
          agents={{ byName: OVERFLOW_AGENTS, status: 'ready' }}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
