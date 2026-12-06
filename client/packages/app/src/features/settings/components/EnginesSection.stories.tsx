import type { Meta, StoryObj } from '@storybook/react-vite';

import { EnginesSection } from './EnginesSection';
import {
  BROKEN_MODEL_SOURCE,
  OVERFLOW_MODEL_SOURCE,
  SAMPLE_MODEL_SOURCE,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/EnginesSection',
  component: EnginesSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof EnginesSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        models={{ status: 'ready', source: SAMPLE_MODEL_SOURCE }}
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
          models={{ status: 'ready', source: SAMPLE_MODEL_SOURCE }}
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        models={{ status: 'error', source: BROKEN_MODEL_SOURCE }}
        theme="light"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const WorstCase: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary
          models={{ status: 'ready', source: OVERFLOW_MODEL_SOURCE }}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
