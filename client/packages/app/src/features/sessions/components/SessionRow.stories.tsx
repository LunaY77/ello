import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { SessionRow } from './SessionRow';

import {
  createDefaultBots,
  createDefaultProjects,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-v2-seed';
import { sessionOf } from '@/testing/record-builder';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

const [devLeadBot] = createDefaultBots('2026-11-23T08:00:00.000Z');
const [elloProject] = createDefaultProjects('2026-11-23T08:00:00.000Z');
if (!devLeadBot || !elloProject) {
  throw new Error('Missing seed data for SessionRow stories');
}

const meta = {
  title: 'Sessions/SessionRow',
  component: SessionRow,
  args: {
    session: sessionOf({
      id: 's-wt5',
      title: 'wt-5-connectors',
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloConnectors,
      branch: 'refactor/5-connectors',
      active_run: {
        id: 'a'.repeat(32),
        status: 'running',
        started_at: minutesAgo(3),
      },
      updated_at: minutesAgo(3),
    }),
    bot: devLeadBot,
    project: elloProject,
    context: 'project',
    current: false,
    now,
    onPatchSession: fn(() => Promise.resolve()),
    onDelete: fn(() => Promise.resolve()),
  },
  decorators: [
    (Story) => <div className="w-[280px] bg-sidebar py-2">{Story()}</div>,
  ],
} satisfies Meta<typeof SessionRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ProjectContextRunning: Story = {};

export const BotContextCurrent: Story = {
  args: {
    context: 'bot',
    current: true,
    session: sessionOf({
      id: 's-acl',
      title: 'AgentCatalog 权限审查',
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      branch: 'master',
      pinned: true,
      unread_count: 1,
      updated_at: minutesAgo(14),
    }),
  },
};

export const ArchivedMutedOverflow: Story = {
  args: {
    context: 'project',
    session: sessionOf({
      id: 's-long',
      title:
        '重构连接器抽象层并补充 OneBot v11 与飞书长连接断线重连回归测试用例',
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      branch: 'master',
      muted: true,
      archived_at: minutesAgo(200),
      updated_at: minutesAgo(240),
    }),
  },
};
