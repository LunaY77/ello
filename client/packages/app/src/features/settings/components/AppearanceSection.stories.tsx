import type { Meta, StoryObj } from '@storybook/react-vite';

import { AppearanceSection } from './AppearanceSection';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

const meta = {
  title: 'Settings/AppearanceSection',
  component: AppearanceSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof AppearanceSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary theme="light">
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Dark: Story = {
  decorators: [
    (Story) => (
      <div className="dark rounded-xl bg-background p-6 text-foreground">
        <SettingsStoryBoundary theme="dark">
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
        <SettingsStoryBoundary theme="system">
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
