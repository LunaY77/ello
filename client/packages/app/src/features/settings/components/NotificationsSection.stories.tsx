import type { Meta, StoryObj } from '@storybook/react-vite';

import { NotificationsSection } from './NotificationsSection';
import { OVERFLOW_AGENTS, SAMPLE_AGENTS } from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

import type { NotificationPrefs } from '@/store/prefs';

const BASE_EXTRAS = {
  dnd: {
    enabled: false,
    untilIso: null,
    allowP0Bypass: true,
    schedule: { enabled: false, start: '23:00', end: '08:00' },
  },
  preset: 'all' as const,
  tiers: { p0: true, p1: true, p2: true },
};

const ALL_ON: NotificationPrefs = {
  enabled: true,
  proactive: true,
  answer: true,
  degraded: true,
  approval: true,
  ...BASE_EXTRAS,
};

const ALL_OFF: NotificationPrefs = {
  enabled: false,
  proactive: false,
  answer: false,
  degraded: false,
  approval: false,
  ...BASE_EXTRAS,
  preset: 'p0-only',
  tiers: { p0: true, p1: false, p2: false },
};

const OVERNIGHT_DND: NotificationPrefs = {
  enabled: true,
  proactive: false,
  answer: true,
  degraded: true,
  approval: true,
  dnd: {
    enabled: true,
    untilIso: null,
    allowP0Bypass: true,
    schedule: { enabled: true, start: '23:00', end: '08:00' },
  },
  preset: 'mentions',
  tiers: { p0: true, p1: true, p2: false },
};

const WORST_CASE_PREFS: NotificationPrefs = {
  ...OVERNIGHT_DND,
  dnd: {
    ...OVERNIGHT_DND.dnd,
    schedule: { enabled: true, start: '23:15', end: '07:45' },
  },
};

const MUTED_OVERFLOW_AGENTS = Object.fromEntries(
  Object.entries(OVERFLOW_AGENTS).map(([key, bot]) => [
    key,
    { ...bot, muted: true },
  ]),
);

const meta = {
  title: 'Settings/NotificationsSection',
  component: NotificationsSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] p-6">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof NotificationsSection>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
        notifications={ALL_ON}
        notificationPermission="granted"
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
        agents={{ byName: {}, status: 'ready' }}
        notifications={ALL_OFF}
        notificationPermission="default"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
        notifications={ALL_ON}
        notificationPermission="pending"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Error: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
        notifications={ALL_ON}
        notificationPermission="denied"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[320px]">
        <SettingsStoryBoundary
          agents={{ byName: OVERFLOW_AGENTS, status: 'ready' }}
          notifications={OVERNIGHT_DND}
          notificationPermission="unknown"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
        notifications={OVERNIGHT_DND}
        notificationPermission="granted"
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
          agents={{ byName: SAMPLE_AGENTS, status: 'ready' }}
          notifications={OVERNIGHT_DND}
          notificationPermission="granted"
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const WorstCase: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary
          agents={{ byName: MUTED_OVERFLOW_AGENTS, status: 'ready' }}
          notifications={WORST_CASE_PREFS}
          notificationPermission="denied"
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
