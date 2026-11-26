import type { Meta, StoryObj } from '@storybook/react-vite';

import { InstructionsPanel } from './InstructionsPanel';
import {
  EMPTY_INSTRUCTIONS,
  OVERFLOW_INSTRUCTIONS,
  SAMPLE_INSTRUCTIONS,
  STORY_ERROR,
} from './memory-story-data';
import { MemoryDataRouter, MemoryStoryBoundary } from './MemoryStoryBoundary';

const meta = {
  title: 'Memory/InstructionsPanel',
  component: InstructionsPanel,
  decorators: [
    (Story) => (
      <MemoryDataRouter>
        <div className="mx-auto flex w-full max-w-[calc(720rem/14)] flex-col gap-4 py-4">
          <Story />
        </div>
      </MemoryDataRouter>
    ),
  ],
} satisfies Meta<typeof InstructionsPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            instructions: {
              status: 'ready',
              files: SAMPLE_INSTRUCTIONS,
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
            instructions: {
              status: 'ready',
              files: EMPTY_INSTRUCTIONS,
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

export const Loading: Story = {
  decorators: [
    (Story) => (
      <MemoryStoryBoundary
        patch={{
          memory: {
            instructions: { status: 'loading', files: null, error: null },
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
            instructions: {
              status: 'error',
              files: null,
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
              instructions: {
                status: 'ready',
                files: OVERFLOW_INSTRUCTIONS,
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
