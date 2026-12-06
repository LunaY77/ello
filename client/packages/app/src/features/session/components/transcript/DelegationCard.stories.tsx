import type { Meta, StoryObj } from '@storybook/react-vite';

import type { DelegationStep } from '../../model/steps';

import { DelegationCard } from './DelegationCard';

function makeStep(overrides: Partial<DelegationStep> = {}): DelegationStep {
  return {
    kind: 'delegation',
    key: 'del-story-1',
    turn: false,
    agent: 'backend-dev',
    childSessionId: 'sess-child-1',
    error: null,
    originBotHandle: 'lead',
    assignedBotHandle: 'backend-dev',
    worktreeBranch: 'feat/91-ui-ux-batch5',
    rounds: [
      {
        callId: 'call-del-1',
        task: '落地 GET /v1/sessions/{sid}/branches 并补充三层嵌套分叉单测',
        queuedBehind: null,
        done: null,
        error: null,
        approval: null,
        args: '{}',
      },
    ],
    ...overrides,
  };
}

const meta = {
  title: 'Session/DelegationCard',
  component: DelegationCard,
  args: {
    step: makeStep({ statusOverride: 'running' }),
  },
  decorators: [(Story) => <div className="w-[680px]">{Story()}</div>],
} satisfies Meta<typeof DelegationCard>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};

/** 五态完整矩阵（running / queued / waiting_for_user / completed+Diff / failed / cancelled）。 */
export const FiveStatesMatrix: Story = {
  render: () => (
    <div className="flex flex-col gap-3">
      <DelegationCard
        step={makeStep({ key: 's1', statusOverride: 'running' })}
      />
      <DelegationCard
        step={makeStep({ key: 's2', statusOverride: 'queued' })}
      />
      <DelegationCard
        step={makeStep({ key: 's3', statusOverride: 'waiting_for_user' })}
      />
      <DelegationCard
        step={makeStep({
          key: 's4',
          statusOverride: 'completed',
          hasDiffChanges: true,
        })}
      />
      <DelegationCard
        step={makeStep({
          key: 's5',
          statusOverride: 'failed',
          error: 'git rebase conflict in schema.py',
        })}
      />
      <DelegationCard
        step={makeStep({ key: 's6', statusOverride: 'cancelled' })}
      />
    </div>
  ),
};

/** 扁平二层零套娃 + 极长分支名与摘要 + 360px 窄屏（WorstCase，双主题自动巡检）。 */
export const WorstCaseFlatSubDelegations: Story = {
  args: {
    step: makeStep({
      statusOverride: 'completed',
      hasDiffChanges: true,
      subDelegationCount: 4,
      worktreeBranch:
        'feat/91-ui-ux-batch5-super-long-worktree-branch-name-overflow-check',
      rounds: [
        {
          callId: 'call-del-long',
          task: '完成 C17–C20 全量对话流改造、宿主隔离安全审批卡、1–9 作用域键盘矩阵与三门禁自检验证',
          queuedBehind: null,
          done: { status: 'completed', text: 'done' },
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    }),
  },
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
