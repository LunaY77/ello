import type { Meta, StoryObj } from '@storybook/react-vite';

import { DreamPanel } from './DreamPanel';
import {
  DREAM_TIMER,
  OVERFLOW_DREAM_RUNS,
  SAMPLE_DREAM_RUNS,
  STORY_ERROR,
} from './memory-story-data';
import { MemoryStoryBoundary } from './MemoryStoryBoundary';

const meta = {
  title: 'Memory/DreamPanel',
  component: DreamPanel,
  decorators: [
    (Story) => (
      <div className="mx-auto flex w-full max-w-[calc(720rem/14)] flex-col gap-4 py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof DreamPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          timers: {
            items: [DREAM_TIMER],
            nextCursor: null,
            status: 'ready',
            error: null,
            loadingMore: false,
          },
          memory: {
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

export const Empty: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          timers: {
            items: [],
            nextCursor: null,
            status: 'ready',
            error: null,
            loadingMore: false,
          },
          memory: {
            dream: { status: 'ready', timerId: null, runs: [], error: null },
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
          timers: {
            items: [],
            nextCursor: null,
            status: 'loading',
            error: null,
            loadingMore: false,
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
          timers: {
            items: [],
            nextCursor: null,
            status: 'error',
            error: STORY_ERROR,
            loadingMore: false,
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
            timers: {
              items: [{ ...DREAM_TIMER, status: 'paused' }],
              nextCursor: null,
              status: 'ready',
              error: null,
              loadingMore: false,
            },
            memory: {
              dream: {
                status: 'ready',
                timerId: DREAM_TIMER.id,
                runs: OVERFLOW_DREAM_RUNS,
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
