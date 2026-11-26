import type { Meta, StoryObj } from '@storybook/react-vite';

import { SettingsStoryBoundary } from './SettingsStoryBoundary';
import { ShortcutsDialog } from './ShortcutsDialog';

const meta = {
  title: 'Settings/ShortcutsDialog',
  component: ShortcutsDialog,
  decorators: [
    (Story) => (
      <div className="min-h-[120px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ShortcutsDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary dialog="shortcuts">
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary dialog={null}>
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary dialog="shortcuts">
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <div className="max-w-[360px]">
        <SettingsStoryBoundary dialog="shortcuts">
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="max-h-[400px] max-w-[340px]">
        <SettingsStoryBoundary dialog="shortcuts">
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
