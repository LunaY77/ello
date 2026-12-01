import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { HandToBotDialog } from './HandToBotDialog';

import type { WorkbenchBot } from '@/lib/api';

const DEV_LEAD_BOT: WorkbenchBot = {
  id: 'dev-lead',
  icon: 'code',
  color: 'indigo',
  avatar: 'preset:turtle',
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
  skills: ['review'],
  tools: { web: true, browser: true, term: true },
  patrol: { on: true, every: '4h' },
  memTidy: { on: true },
  mute: false,
  notify: { ask: true, done: true, fail: true },
  soul: '',
  memory: [],
};

const RESEARCHER_BOT: WorkbenchBot = {
  id: 'researcher',
  icon: 'telescope',
  color: 'iris',
  avatar: 'preset:fox',
  role: { zh: '深度调研与资料整理', en: 'Deep research and notes' },
  status: 'idle',
  enabled: true,
  engine: 'agy',
  model: 'Gemini 4 Hydrogen',
  effort: 'high',
  fast: false,
  perm: 'ask',
  computer: 'local',
  projects: ['ello'],
  skills: ['digest'],
  tools: { web: true, browser: true, term: false },
  patrol: { on: false, every: '12h' },
  memTidy: { on: true },
  mute: false,
  notify: { ask: true, done: true, fail: true },
  soul: '',
  memory: [],
};

const QA_WATCH_BOT: WorkbenchBot = {
  id: 'qa-watch',
  icon: 'shield',
  color: 'jade',
  avatar: 'preset:shiba',
  role: { zh: '依赖与质量巡检', en: 'Watches deps and quality' },
  status: 'watch',
  enabled: true,
  engine: 'codex',
  model: 'GPT-5.5 Codex',
  effort: 'medium',
  fast: false,
  perm: 'default',
  computer: 'cloud',
  projects: ['ello'],
  skills: ['audit'],
  tools: { web: true, browser: false, term: true },
  patrol: { on: true, every: '6h' },
  memTidy: { on: true },
  mute: false,
  notify: { ask: true, done: true, fail: true },
  soul: '',
  memory: [],
};

const SAMPLE_BOTS: readonly WorkbenchBot[] = [
  DEV_LEAD_BOT,
  RESEARCHER_BOT,
  QA_WATCH_BOT,
];

const OVERFLOW_BOTS: readonly WorkbenchBot[] = [
  ...SAMPLE_BOTS,
  ...Array.from({ length: 8 }, (_, idx) => ({
    ...RESEARCHER_BOT,
    id: `specialist-worker-cluster-${idx + 1}`,
    role: {
      zh: `多仓协同工作树自动化测试与持续回归验证专家 ${idx + 1}`,
      en: `Multi-repo coordinated worktree automation and regression verifier ${idx + 1}`,
    },
  })),
];

const meta = {
  title: 'Sessions/HandToBotDialog',
  component: HandToBotDialog,
  args: {
    open: true,
    onOpenChange: fn(),
    targetName: 'wt-connectors-daemon',
    currentBotId: 'dev-lead',
    bots: SAMPLE_BOTS,
    onHandOver: () => Promise.resolve(),
  },
  decorators: [
    (Story) => (
      <div className="min-h-[120px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof HandToBotDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  args: {
    bots: [DEV_LEAD_BOT],
  },
};

export const Loading: Story = {
  args: {
    loadingOverride: true,
  },
};

export const Error: Story = {
  args: {
    errorOverride:
      '目标 Bot @qa-watch 当前未挂载 ello 项目权限，无法完成移交。',
  },
};

export const Overflow: Story = {
  args: {
    targetName:
      'feat/enterprise-multi-repo-coordinated-worktree-zero-downtime-handover',
    bots: OVERFLOW_BOTS,
  },
};
