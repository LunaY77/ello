import type { Meta, StoryObj } from '@storybook/react-vite';

import { SessionRow } from './SessionRow';

import { hostFor } from '@/features/commands';
import { createTestEnv } from '@/testing/RenderWithProviders';

const entry = createTestEnv().env.registry.get('local')!;
const now = Date.now();

const meta = {
  title: 'Sessions/SessionRow',
  component: SessionRow,
  args: {
    row: {
      id: 'a'.repeat(32),
      title: '修复登录后立即掉线',
      cwd: '/w/app',
      status: 'running',
      updatedAt: now - 3 * 60_000,
    },
    current: false,
    host: hostFor(entry),
    now,
  },
  decorators: [
    (Story) => <div className="w-[280px] bg-sidebar py-2">{Story()}</div>,
  ],
} satisfies Meta<typeof SessionRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};
export const Current: Story = {
  args: {
    current: true,
    row: {
      id: 'b'.repeat(32),
      title: '整理笔记',
      cwd: '/w/notes',
      status: 'idle',
      updatedAt: now - 86_400_000,
    },
  },
};
export const Failed: Story = {
  args: {
    row: {
      id: 'c'.repeat(32),
      title: '升级依赖',
      cwd: '/w/app',
      status: 'failed',
      updatedAt: now - 2 * 3_600_000,
    },
  },
};
