import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';

import { AppRail } from './AppRail';

import { getPrefsActions } from '@/store/prefs';

interface DndParam {
  enabled: boolean;
  allowP0Bypass: boolean;
}

function DndSeed({
  enabled,
  allowP0Bypass,
  children,
}: DndParam & { children: ReactNode }) {
  useEffect(() => {
    getPrefsActions().setDnd({ enabled, untilIso: null, allowP0Bypass });
    return () => {
      getPrefsActions().setDnd({
        enabled: false,
        untilIso: null,
        allowP0Bypass: true,
      });
    };
  }, [allowP0Bypass, enabled]);
  return children;
}

const meta = {
  title: 'Layouts/AppRail',
  component: AppRail,
  decorators: [
    (Story, context) => {
      const dnd = (context.parameters.dnd as DndParam | undefined) ?? {
        enabled: false,
        allowP0Bypass: true,
      };
      return (
        <DndSeed enabled={dnd.enabled} allowP0Bypass={dnd.allowP0Bypass}>
          <div className="flex h-[520px] border border-border bg-background">
            <Story />
          </div>
        </DndSeed>
      );
    },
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
  parameters: {
    dnd: { enabled: true, allowP0Bypass: false },
  },
  args: {
    route: { kind: 'home', sessionId: null, botId: null },
    pendingNeedsYouCount: 5,
  },
};

export const WorstCase99Plus: Story = {
  args: {
    route: { kind: 'workflows', sessionId: null, botId: null },
    pendingNeedsYouCount: 245,
  },
};
