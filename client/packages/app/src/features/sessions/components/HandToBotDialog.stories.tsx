import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { HandToBotDialog } from './HandToBotDialog';

import type { Bot } from '@/lib/api';
import { createDefaultBots, SEED_BOT_IDS } from '@/testing/fake-v2-seed';

const SEEDED = createDefaultBots('2026-11-23T08:00:00.000Z');
const [DEV_LEAD_BOT, , RESEARCHER_BOT, QA_WATCH_BOT] = SEEDED;
if (!DEV_LEAD_BOT || !RESEARCHER_BOT || !QA_WATCH_BOT) {
  throw new globalThis.Error('Missing seeded bots for HandToBotDialog stories');
}

const SAMPLE_BOTS: readonly Bot[] = [
  DEV_LEAD_BOT,
  RESEARCHER_BOT,
  QA_WATCH_BOT,
];

const OVERFLOW_BOTS: readonly Bot[] = [
  ...SAMPLE_BOTS,
  ...Array.from({ length: 8 }, (_, idx) => ({
    ...RESEARCHER_BOT,
    id: `01JBOTOVERFLOW00000000000${idx + 1}`,
    handle: `specialist-worker-${idx + 1}`,
    display_name: `Specialist Worker ${idx + 1}`,
    role: `多仓协同工作树自动化测试与持续回归验证专家 ${idx + 1}`,
  })),
];

const meta = {
  title: 'Sessions/HandToBotDialog',
  component: HandToBotDialog,
  args: {
    open: true,
    onOpenChange: fn(),
    targetName: 'wt-connectors-daemon',
    currentBotId: SEED_BOT_IDS.devLead,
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
