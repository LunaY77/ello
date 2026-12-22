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

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const WorstCaseNarrow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary>
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
