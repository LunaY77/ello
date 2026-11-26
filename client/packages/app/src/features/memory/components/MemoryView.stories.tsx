import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  DREAM_TIMER,
  OVERFLOW_TOPICS,
  SAMPLE_DREAM_RUNS,
  SAMPLE_INSTRUCTIONS,
  SAMPLE_PROBLEMS,
  SAMPLE_TOPICS,
  STORY_ERROR,
} from './memory-story-data';
import { MemoryDataRouter, MemoryStoryBoundary } from './MemoryStoryBoundary';
import { MemoryView } from './MemoryView';

const meta = {
  title: 'Memory/MemoryView',
  component: MemoryView,
  args: { tab: 'topics' },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <MemoryDataRouter>
        <div className="flex h-[640px] flex-col">
          <Story />
        </div>
      </MemoryDataRouter>
    ),
  ],
} satisfies Meta<typeof MemoryView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            list: {
              status: 'ready',
              topics: SAMPLE_TOPICS,
              problems: SAMPLE_PROBLEMS,
              error: null,
            },
          },
        }}
      >
        <Story />
      </MemoryStoryBoundary>
    ),
  ],
};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            list: { status: 'ready', topics: [], problems: [], error: null },
          },
        }}
      >
        <Story />
      </MemoryStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            list: { status: 'loading', topics: [], problems: [], error: null },
          },
        }}
      >
        <Story />
      </MemoryStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            list: {
              status: 'error',
              topics: [],
              problems: [],
              error: STORY_ERROR,
            },
          },
        }}
      >
        <Story />
      </MemoryStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            list: {
              status: 'ready',
              topics: OVERFLOW_TOPICS,
              problems: SAMPLE_PROBLEMS,
              error: null,
            },
            instructions: {
              status: 'ready',
              files: SAMPLE_INSTRUCTIONS,
              error: null,
            },
            dream: {
              status: 'ready',
              timerId: DREAM_TIMER.id,
              runs: SAMPLE_DREAM_RUNS,
              error: null,
            },
          },
        }}
      >
        <Story />
      </MemoryStoryBoundary>
    ),
  ],
};
