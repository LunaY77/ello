import type { Meta, StoryObj } from '@storybook/react-vite';

import { NotificationsSection } from './NotificationsSection';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

import type { NotificationPrefs } from '@/store/prefs';

const BASE_EXTRAS = {
  dnd: {
    enabled: false,
    untilIso: null,
    allowP0Bypass: true,
    schedule: { enabled: false, start: '22:00', end: '08:00' },
  },
  preset: 'all' as const,
  tiers: { p0: true, p1: true, p2: true },
  mutedFolderIds: [],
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
  proactive: true,
  answer: false,
  degraded: true,
  approval: true,
  ...BASE_EXTRAS,
};

const meta = {
  title: 'Settings/NotificationsSection',
  component: NotificationsSection,
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[calc(640rem/14)] py-4">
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
          notifications={ALL_ON}
          notificationPermission="unknown"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
