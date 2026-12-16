import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  connectionOf,
  HEALTHY_HEALTH,
  OVERFLOW_PROJECTS,
  SAMPLE_PROJECTS,
  SAMPLE_WORKTREES,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';
import { WorkspacesSection } from './WorkspacesSection';

const meta = {
  title: 'Settings/WorkspacesSection',
  component: WorkspacesSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof WorkspacesSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        projects={SAMPLE_PROJECTS}
        worktrees={SAMPLE_WORKTREES}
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
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        projects={[]}
        worktrees={[]}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const WorstCase20PlusRepos: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        projects={OVERFLOW_PROJECTS}
        worktrees={SAMPLE_WORKTREES}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};
