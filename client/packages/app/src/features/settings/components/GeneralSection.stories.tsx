import type { Meta, StoryObj } from '@storybook/react-vite';

import { GeneralSection } from './GeneralSection';
import { connectionOf, HEALTHY_HEALTH } from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/GeneralSection',
  component: GeneralSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof GeneralSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        sendKeyMode="enter"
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
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          sendKeyMode="cmd-enter"
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const WorstCaseNarrow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          sendKeyMode="cmd-enter"
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
