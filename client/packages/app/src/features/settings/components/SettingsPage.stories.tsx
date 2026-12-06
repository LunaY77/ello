import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  connectionOf,
  HEALTHY_HEALTH,
  OVERFLOW_PROJECTS,
  SAMPLE_AGENTS,
  SAMPLE_MODEL_SOURCE,
  SAMPLE_PROJECTS,
  SAMPLE_WORKTREES,
} from './settings-story-data';
import { SettingsPage } from './SettingsPage';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/SettingsPage',
  component: SettingsPage,
  parameters: { layout: 'fullscreen' },
  args: {
    activeTab: 'general',
    viewportWidthOverride: 1280,
  },
} satisfies Meta<typeof SettingsPage>;

export default meta;
type Story = StoryObj<typeof meta>;

function wrapFrame(width: number, dark = false) {
  return (Story: () => React.JSX.Element) => (
    <div
      style={{ width: `${width}px`, height: '720px' }}
      className={
        dark
          ? 'dark overflow-hidden border border-border bg-background text-foreground'
          : 'overflow-hidden border border-border bg-background text-foreground'
      }
    >
      <SettingsStoryBoundary
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        agents={{ status: 'ready', byName: SAMPLE_AGENTS }}
        models={{ status: 'ready', source: SAMPLE_MODEL_SOURCE }}
        projects={SAMPLE_PROJECTS}
        worktrees={SAMPLE_WORKTREES}
        theme={dark ? 'dark' : 'light'}
      >
        <Story />
      </SettingsStoryBoundary>
    </div>
  );
}

export const Light1280: Story = {
  args: { activeTab: 'general', viewportWidthOverride: 1280 },
  decorators: [wrapFrame(1280, false)],
};

export const Dark1280: Story = {
  args: { activeTab: 'general', viewportWidthOverride: 1280 },
  decorators: [wrapFrame(1280, true)],
};

export const Mid960: Story = {
  args: { activeTab: 'appearance', viewportWidthOverride: 960 },
  decorators: [wrapFrame(960, false)],
};

export const Narrow720: Story = {
  args: { activeTab: 'general', viewportWidthOverride: 720 },
  decorators: [wrapFrame(720, false)],
};

export const SearchEmptyGroupHidden: Story = {
  args: {
    activeTab: 'general',
    initialSearchQuery: 'sendKeyMode',
    viewportWidthOverride: 1280,
  },
  decorators: [wrapFrame(1280, false)],
};

export const SearchZeroMatch: Story = {
  args: {
    activeTab: 'general',
    initialSearchQuery: 'not-existing-setting-key',
    viewportWidthOverride: 1280,
  },
  decorators: [wrapFrame(1280, false)],
};

export const WorstCaseWorkspaces20Plus: Story = {
  args: { activeTab: 'workspaces', viewportWidthOverride: 1280 },
  decorators: [
    (Story) => (
      <div
        style={{ width: '1280px', height: '720px' }}
        className="overflow-hidden border border-border bg-background text-foreground"
      >
        <SettingsStoryBoundary
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          projects={OVERFLOW_PROJECTS}
          worktrees={SAMPLE_WORKTREES}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
