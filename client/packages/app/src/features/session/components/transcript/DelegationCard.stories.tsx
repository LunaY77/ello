import type { Meta, StoryObj } from '@storybook/react-vite';

import type { DelegationStep } from '../../model/steps';

import {
  DelegationCard,
  DelegationStreamGroup,
  DelegationStreamRow,
} from './DelegationCard';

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
  decorators: [
    (Story) => <div className="w-full max-w-[680px]">{Story()}</div>,
  ],
} satisfies Meta<typeof DelegationCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 单条无框派发事件行（零外框、零多余组头、零竖线）。 */
export const SingleStreamRow: Story = {
  args: {
    step: makeStep({
      key: 'single-1',
      agent: 'acceptance',
      assignedBotHandle: 'acceptance',
      statusOverride: 'completed',
      rounds: [
        {
          callId: 'call-single-1',
          task: '在隔离 worktree 启动 PR #96 验收环境并完成首轮走查',
          queuedBehind: null,
          done: { status: 'completed', text: 'done' },
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    }),
  },
};

/** 并行多条派发自动归组 + 1px 竖线轨 + 六态完整矩阵（含默认展开抽屉示范）。 */
export const FiveStatesMatrix: Story = {
  render: () => (
    <DelegationStreamGroup
      defaultExpandedKeys={new Set(['s3'])}
      steps={[
        makeStep({
          key: 's3',
          statusOverride: 'waiting_for_user',
          subDelegationCount: 2,
          rounds: [
            {
              callId: 'c-s3',
              task: '等待你确认推送分支 git push origin feat/91-ui-ux-batch5，确认后将继续执行三层嵌套分叉集成测试。',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 's1',
          agent: 'frontend-dev',
          assignedBotHandle: 'frontend-dev',
          worktreeBranch: 'feat/91-diff-gutter',
          statusOverride: 'running',
          rounds: [
            {
              callId: 'c-s1',
              task: '实现动态行号槽 DiffView 与流式段落 @starting-style 柔和显影',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 's2',
          agent: 'frontend-reviewer',
          assignedBotHandle: 'frontend-reviewer',
          statusOverride: 'queued',
          rounds: [
            {
              callId: 'c-s2',
              task: '执行 Batch 5 Light/Dark Storybook 截图门禁与 axe-core 无障碍审查',
              queuedBehind: 1,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 's4',
          agent: 'designer',
          assignedBotHandle: 'designer',
          worktreeBranch: 'docs/batch5-spec',
          statusOverride: 'completed',
          hasDiffChanges: true,
          rounds: [
            {
              callId: 'c-s4',
              task: '冻结 Batch 5 安全隔离表面 Token 与 1–9 决策卡交互规格',
              queuedBehind: null,
              done: { status: 'completed', text: 'done' },
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 's5',
          agent: 'ops',
          assignedBotHandle: 'ops',
          worktreeBranch: 'chore/rebase-dev',
          statusOverride: 'failed',
          error:
            'CONFLICT (content): Merge conflict in server/src/schema.py:142',
          rounds: [
            {
              callId: 'c-s5',
              task: '合并 dev 基线至 schema.py — git rebase conflict',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 's6',
          agent: 'researcher',
          assignedBotHandle: 'researcher',
          worktreeBranch: null,
          statusOverride: 'cancelled',
          rounds: [
            {
              callId: 'c-s6',
              task: '调研旧版多分支时间线渲染方案（已由新接口替代）',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
      ]}
    />
  ),
};

/** 扁平二层零套娃 + 极长分支名与摘要 + 展开抽屉 + 360px 窄屏（WorstCase，双主题自动巡检）。 */
export const WorstCaseFlatSubDelegations: Story = {
  render: () => (
    <DelegationStreamRow
      defaultExpanded
      step={makeStep({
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
      })}
    />
  ),
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
