import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { AppRail } from './AppRail';

import { usePrefsStore } from '@/store/prefs';

function DndSeed({
  enabled,
  allowP0Bypass,
  children,
}: {
  enabled: boolean;
  allowP0Bypass: boolean;
  children: ReactNode;
}) {
  useEffect(() => {
    usePrefsStore.getState().setDnd({ enabled, allowP0Bypass });
    return () => {
      usePrefsStore
        .getState()
        .setDnd({ enabled: false, untilIso: null, allowP0Bypass: true });
    };
  }, [allowP0Bypass, enabled]);
  return children;
}

const meta = {
  title: 'Layouts/AppRail',
  component: AppRail,
  decorators: [
    (Story) => (
      <div className="flex h-[520px] border border-border bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof AppRail>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  args: {
    route: { kind: 'home', sessionId: null, botId: null },
    pendingNeedsYouCount: 3,
  },
};

export const Empty: Story = {
  args: {
    route: { kind: 'home', sessionId: null, botId: null },
    pendingNeedsYouCount: 0,
  },
};

export const ActiveTasks: Story = {
  args: {
    route: { kind: 'mission-control', sessionId: null, botId: null },
    pendingNeedsYouCount: 4,
  },
};

export const DndSuppressesDot: Story = {
  args: {
    route: { kind: 'home', sessionId: null, botId: null },
    pendingNeedsYouCount: 5,
  },
  render: (args) => (
    <DndSeed enabled allowP0Bypass={false}>
      <AppRail {...args} />
    </DndSeed>
  ),
};

export const WorstCase99Plus: Story = {
  args: {
    route: { kind: 'workflows', sessionId: null, botId: null },
    pendingNeedsYouCount: 245,
  },
};
