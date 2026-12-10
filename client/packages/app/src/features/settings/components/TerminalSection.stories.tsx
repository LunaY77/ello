import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { SettingsStoryBoundary } from './SettingsStoryBoundary';
import { TerminalSection } from './TerminalSection';

import { getPrefsActions } from '@/store/prefs';

function SeedCustomShellError() {
  useEffect(() => {
    getPrefsActions().setTerminalPrefs({
      shellMode: 'custom',
      customShellPath: '/bin/zsh --bad arg',
      shellArgsMode: 'custom',
      customShellArgs: '-l -i',
    });
    return () => {
      getPrefsActions().resetTerminalPrefs();
    };
  }, []);
  return null;
}

const meta: Meta<typeof TerminalSection> = {
  title: 'Settings/TerminalSection',
  component: TerminalSection,
  args: {
    isMacOverride: true,
  },
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof TerminalSection>;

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

export const CustomShellError: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary theme="light">
        <SeedCustomShellError />
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const WorstCaseNarrow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary theme="light">
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
