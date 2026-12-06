import type { Meta, StoryObj } from '@storybook/react-vite';

import { ModelsSection } from './ModelsSection';
import {
  BROKEN_MODEL_SOURCE,
  EMPTY_MODEL_SOURCE,
  OVERFLOW_MODEL_SOURCE,
  SAMPLE_MODEL_SOURCE,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/ModelsSection',
  component: ModelsSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[calc(640rem/14)] py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ModelsSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        models={{ status: 'ready', source: SAMPLE_MODEL_SOURCE }}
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
        models={{ status: 'ready', source: EMPTY_MODEL_SOURCE }}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary models={{ status: 'loading', source: null }}>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary models={{ status: 'error', source: null }}>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const SourceError: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        models={{ status: 'ready', source: BROKEN_MODEL_SOURCE }}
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
          models={{ status: 'ready', source: OVERFLOW_MODEL_SOURCE }}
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
          savedConnection={{
            source: 'local',
            baseUrl: 'http://127.0.0.1:8765',
          }}
          models={{ status: 'ready', source: SAMPLE_MODEL_SOURCE }}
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
          models={{ status: 'ready', source: OVERFLOW_MODEL_SOURCE }}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
