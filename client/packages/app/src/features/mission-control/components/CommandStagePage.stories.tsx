import type { Meta, StoryObj } from '@storybook/react-vite';

import type {
  CommandStageFormation,
  CommandStageStandbyBot,
  CommandStageTriageEntry,
} from './command-stage-helpers';
import { CommandStagePage } from './CommandStagePage';

import type { WorkItemView } from '@/lib/api';

function makeStoryWorkItem(
  id: string,
  status: WorkItemView['status'],
): WorkItemView {
  return {
    id,
    title: id,
    description: '',
    done_means: '',
    status,
    priority: 'p1',
    owner_bot_id: 'bot_lead',
    owner_bot_name: 'lead',
    origin_bot_id: null,
    origin_bot_name: null,
    session_id: `sess_${id}`,
    project_id: null,
    worktree_id: null,
    worktree_branch: null,
    source: null,
    active_ask: null,
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    pending_child_asks_count: 0,
    progress: {
      done: 0,
      total: 0,
      cancelled: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
    },
    waiting_note: null,
    waiting_since: null,
    closed_at: null,
    created_at: '2026-12-20T08:00:00.000Z',
    updated_at: '2026-12-20T08:00:00.000Z',
    revision: 1,
  };
}

const STORY_TRIAGE: CommandStageTriageEntry[] = [
  {
    id: 'work_item:wi_canary',
    deckTargetId: 'wi_canary',
    inboxKind: 'choice',
    kindLabel: '工作项提问',
    title: '确认灰度发布比例与回滚窗口',
    botId: 'bot_reviewer',
    botName: 'reviewer',
    botAvatar: 'preset:owl',
    lineage: '来自 reviewer · 委派自 lead（第 2 层）',
    waitingSince: '2026-12-20T08:00:00.000Z',
    timeLabel: '6 分钟前',
  },
  {
    id: 'inbox:inb_cmd',
    deckTargetId: 'inbox:inb_cmd',
    inboxKind: 'cmd',
    kindLabel: '命令审批',
    title: '批准执行数据库 schema 迁移',
    botId: 'bot_dev',
    botName: 'developer',
    botAvatar: 'preset:panda',
    lineage: '来自 developer · 权限策略：执行前人工确认',
    waitingSince: '2026-12-20T08:02:00.000Z',
    timeLabel: '4 分钟前',
  },
];

const STORY_FORMATIONS: CommandStageFormation[] = [
  {
    id: 'wi_stage',
    title: '全局指挥舞台与注意力漏斗收敛',
    workItem: makeStoryWorkItem('wi_stage', 'in_progress'),
    ownerBotId: 'bot_lead',
    ownerBotName: 'lead',
    ownerBotAvatar: 'preset:robot',
    state: 'running',
    stateLabel: '运行中',
    branch: 'feat/command-stage',
    updatedAt: '2026-12-20T08:10:00.000Z',
    pendingChildAsksCount: 0,
    previewPort: 5173,
    previewUrl: 'http://127.0.0.1:5173',
    diffLabel: 'Branch Diff',
    sessionId: 'sess_wi_stage',
    children: [
      {
        id: 'dlg_1',
        sessionId: 'sess_c1',
        botId: 'bot_reviewer',
        botName: 'reviewer',
        botAvatar: 'preset:owl',
        engineLabel: 'Claude',
        description: '审查路由与鉴权回归用例',
        state: 'running',
        stateLabel: '运行中 01:42',
        depth: 1,
        pendingChildAsksCount: 0,
        pendingDeckTargetId: null,
      },
      {
        id: 'dlg_2',
        sessionId: 'sess_c2',
        botId: 'bot_qa',
        botName: 'qa',
        botAvatar: 'preset:shiba',
        engineLabel: 'Codex',
        description: '等待确认灰度验证窗口',
        state: 'needs_you',
        stateLabel: '等你拍板',
        depth: 2,
        pendingChildAsksCount: 0,
        pendingDeckTargetId: 'wi_canary',
      },
    ],
  },
  {
    id: 'wi_done',
    title: '控制面契约同步',
    workItem: makeStoryWorkItem('wi_done', 'done'),
    ownerBotId: 'bot_dev',
    ownerBotName: 'developer',
    ownerBotAvatar: 'preset:panda',
    state: 'done',
    stateLabel: '已完成',
    branch: null,
    updatedAt: '2026-12-20T07:50:00.000Z',
    pendingChildAsksCount: 1,
    previewPort: null,
    previewUrl: null,
    diffLabel: null,
    sessionId: 'sess_wi_done',
    children: [],
  },
];

const STORY_STANDBY: CommandStageStandbyBot[] = [
  {
    id: 'bot_ops',
    name: 'ops',
    avatar: 'preset:fox',
    modelLabel: 'gpt-5 · Codex',
    targetSessionId: 'sess_ops',
  },
];

const meta = {
  title: 'Mission Control/CommandStagePage',
  component: CommandStagePage,
  parameters: {
    layout: 'fullscreen',
  },
  args: {
    triageEntries: STORY_TRIAGE,
    formations: STORY_FORMATIONS,
    standbyBots: STORY_STANDBY,
    onOpenDeck: () => undefined,
    onOpenFormation: () => undefined,
    onOpenChildTrack: () => undefined,
    onOpenPreview: () => undefined,
    onOpenDiff: () => undefined,
    onMarkFormationDone: () => undefined,
    onCancelFormation: () => undefined,
    onOpenStandbyBot: () => undefined,
  },
} satisfies Meta<typeof CommandStagePage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ActiveStage: Story = {};

export const CalmZeroPending: Story = {
  args: {
    triageEntries: [],
  },
};
