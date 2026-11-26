import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { SessionRow } from './SessionRow';

import { sessionOf } from '@/testing/record-builder';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

const meta = {
  title: 'Sessions/SessionRow',
  component: SessionRow,
  args: {
    session: sessionOf({
      title: '明早提醒我回邮件',
      running_run_id: 'a'.repeat(32),
      last_run_status: 'running',
      updated_at: minutesAgo(3),
    }),
    current: false,
    now,
    onRename: fn(() => Promise.resolve()),
  },
  decorators: [
    (Story) => <div className="w-[280px] bg-sidebar py-2">{Story()}</div>,
  ],
} satisfies Meta<typeof SessionRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};

/** 当前打开的会话，也是飞书当前会话。 */
export const Current: Story = {
  args: {
    current: true,
    session: sessionOf({
      title: '整理笔记',
      is_feishu_current: true,
      updated_at: minutesAgo(60 * 24),
    }),
  },
};

/** 日程产生的会话，上次运行失败。 */
export const ScheduledFailed: Story = {
  args: {
    session: sessionOf({
      title: '每日简报',
      timer_id: 3,
      timer_name: '每日简报',
      last_run_status: 'failed',
      updated_at: minutesAgo(120),
    }),
  },
};
