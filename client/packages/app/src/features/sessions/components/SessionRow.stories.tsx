import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { SessionRow } from './SessionRow';

import {
  createDefaultBots,
  createDefaultProjects,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';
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
    context: 'bot',
    current: false,
    now,
    onPatchSession: fn(() => Promise.resolve()),
    onDelete: fn(() => Promise.resolve()),
  },
  decorators: [
    (Story, context) => (
      <div
        className={
          context.parameters.narrow === true
            ? 'w-[200px] bg-sidebar py-2'
            : 'w-[252px] bg-sidebar py-2'
        }
      >
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof SessionRow>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};

export const HomeSessionCurrent: Story = {
  args: {
    current: true,
    onStartFreshHomeChat: fn(),
    session: sessionOf({
      id: 'home-dev-lead',
      title: '',
      session_kind: 'home',
      project_id: SEED_PROJECT_IDS.ello,
      updated_at: minutesAgo(2),
    }),
  },
};

export const NeedsYouWaitingForUser: Story = {
  args: {
    session: sessionOf({
      id: 's-needs-you',
      title: '审批生产发布变更单',
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      branch: 'release/v2.4',
      active_run: {
        id: 'b'.repeat(32),
        status: 'waiting_for_user',
        started_at: minutesAgo(1),
      },
      updated_at: minutesAgo(1),
    }),
  },
};

export const CurrentPinnedUnread: Story = {
  args: {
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

export const IncomingDelegation: Story = {
  args: {
    delegationSourceBotName: 'lead',
    session: sessionOf({
      id: 's-delegation-incoming',
      title: '复原 Needs you 单行',
      session_kind: 'delegation',
      parent_session_id: 's-lead-root',
      project_id: SEED_PROJECT_IDS.ello,
      unread_count: 1,
      active_run: {
        id: 'd'.repeat(32),
        status: 'running',
        started_at: minutesAgo(1),
      },
      updated_at: minutesAgo(1),
    }),
  },
};

export const OpenInSecondarySplit: Story = {
  args: {
    inSecondarySplit: true,
    session: sessionOf({
      id: 's-split-right',
      title: '五轮快验修复',
      project_id: SEED_PROJECT_IDS.ello,
      updated_at: minutesAgo(4),
    }),
  },
};

export const WorstCaseArchivedMutedOverflow: Story = {
  args: {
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
  parameters: { narrow: true },
};
