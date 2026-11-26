import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  OVERFLOW_PROBLEMS,
  OVERFLOW_TOPICS,
  SAMPLE_PROBLEMS,
  SAMPLE_TOPICS,
  STORY_ERROR,
} from './memory-story-data';
import { MemoryStoryBoundary } from './MemoryStoryBoundary';
import { TopicsPanel } from './TopicsPanel';

const meta = {
  title: 'Memory/TopicsPanel',
  component: TopicsPanel,
  decorators: [
    (Story) => (
      <div className="mx-auto flex w-full max-w-[calc(720rem/14)] flex-col gap-4 py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof TopicsPanel>;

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
      <div
        tabIndex={0}
        aria-label="滚动内容"
        className="max-h-[560px] overflow-y-auto pr-1"
      >
        <MemoryStoryBoundary
          patch={{
            memory: {
              list: {
                status: 'ready',
                topics: OVERFLOW_TOPICS,
                problems: OVERFLOW_PROBLEMS,
                error: null,
              },
            },
          }}
        >
          <Story />
        </MemoryStoryBoundary>
      </div>
    ),
  ],
};
