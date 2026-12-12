import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { SessionHandoverDialog } from './SessionHandoverDialog';

import type { Bot } from '@/lib/api';
import { createDefaultBots, SEED_BOT_IDS } from '@/testing/fake-seed';

const SEEDED = createDefaultBots('2026-11-23T08:00:00.000Z');
const [DEV_LEAD_BOT, , RESEARCHER_BOT, QA_WATCH_BOT] = SEEDED;
if (!DEV_LEAD_BOT || !RESEARCHER_BOT || !QA_WATCH_BOT) {
  throw new globalThis.Error(
    'Missing seeded bots for SessionHandoverDialog stories',
  );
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
    name: `Specialist Worker ${idx + 1}`,
    role: `多仓协同工作树自动化测试与持续回归验证专家 ${idx + 1}`,
  })),
];

const meta = {
  title: 'Sessions/SessionHandoverDialog',
  component: SessionHandoverDialog,
  args: {
    open: true,
    onOpenChange: fn(),
    sessionTitle: 'wt-connectors-daemon',
    hasProject: true,
    currentBotId: SEED_BOT_IDS.devLead,
    bots: SAMPLE_BOTS,
    onConfirm: () => Promise.resolve(),
  },
  decorators: [
    (Story) => (
      <div className="min-h-[120px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof SessionHandoverDialog>;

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
    errorOverride: '目标 Bot QA Watch 当前未挂载 ello 项目权限，无法完成移交。',
  },
};

export const Overflow: Story = {
  args: {
    sessionTitle:
      'feat/enterprise-multi-repo-coordinated-worktree-zero-downtime-handover',
    bots: OVERFLOW_BOTS,
  },
};
