import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { SessionRow } from './SessionRow';

import type {
  SessionWorkbenchMeta,
  WorkbenchBot,
  WorkbenchProject,
} from '@/lib/api';
import { sessionOf } from '@/testing/record-builder';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

const devLeadBot: WorkbenchBot = {
  id: 'dev-lead',
  icon: 'code',
  color: 'indigo',
  role: { zh: '代码开发与评审', en: 'Codes and reviews PRs' },
  status: 'running',
  enabled: true,
  engine: 'claude',
  model: 'Claude Opus 5.5',
  effort: 'medium',
  fast: false,
  perm: 'inherit',
  computer: 'local',
  projects: ['ello'],
  skills: [],
  tools: { web: true, browser: true, term: true },
  patrol: { on: true, every: '4h' },
  memTidy: { on: true },
  mute: false,
  notify: { ask: true, done: true, fail: true },
  soul: '',
  memory: [],
};

const elloProject: WorkbenchProject = {
  id: 'ello',
  name: 'ello',
  path: '~/code/ello',
  defaultBot: 'dev-lead',
};

const baseMeta: SessionWorkbenchMeta = {
  sessionId: 's-wt5',
  botId: 'dev-lead',
  projectId: 'ello',
  branch: 'refactor/5-connectors',
  pr: '#128',
  pinned: false,
  unread: false,
  muted: false,
  archived: false,
  ctxTokens: 120,
  ctxPrevTokens: 110,
};

const meta = {
  title: 'Sessions/SessionRow',
  component: SessionRow,
  args: {
    session: sessionOf({
      id: 's-wt5',
      title: 'wt-5-connectors',
      running_run_id: 'a'.repeat(32),
      last_run_status: 'running',
      updated_at: minutesAgo(3),
    }),
    meta: baseMeta,
    bot: devLeadBot,
    project: elloProject,
    context: 'project',
    current: false,
    now,
    onRename: fn(() => Promise.resolve()),
    onUpdateMeta: fn(() => Promise.resolve()),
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
      updated_at: minutesAgo(14),
    }),
    meta: {
      ...baseMeta,
      sessionId: 's-acl',
      pr: undefined,
      pinned: true,
      unread: true,
    },
  },
};

export const ArchivedMutedOverflow: Story = {
  args: {
    context: 'project',
    session: sessionOf({
      id: 's-long',
      title:
        '重构连接器抽象层并补充 OneBot v11 与飞书长连接断线重连回归测试用例',
      updated_at: minutesAgo(240),
    }),
    meta: {
      ...baseMeta,
      sessionId: 's-long',
      pr: undefined,
      muted: true,
      archived: true,
    },
  },
};
