import type { Meta, StoryObj } from '@storybook/react-vite';

import type { DelegationStep } from '../../model/steps';

import {
  DelegationCard,
  DelegationStreamGroup,
  DelegationStreamRow,
} from './DelegationCard';
import { SessionActivityRunGroup } from './SessionActivityRow';

function makeStep(overrides: Partial<DelegationStep> = {}): DelegationStep {
  return {
    kind: 'delegation',
    key: 'del-story-1',
    turn: false,
    direction: 'outgoing',
    purpose: 'handoff',
    agent: 'frontend-dev',
    childSessionId: 'sess-child-1',
    originSessionId: 'sess-origin-1',
    at: '10:40 PM',
    error: null,
    originBotHandle: 'lead',
    assignedBotHandle: 'frontend-dev',
    rounds: [
      {
        callId: 'call-del-1',
        task: 'PR #96（Batch 5）第 2 轮 UAT 重构落地：极简 Incoming/Outgoing 派发流与单行 Needs you',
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

const LONG_INCOMING_BODY = [
  'Owner 已正式拍板 PR #96（Batch 5）第 2 轮 UAT 重构方案：',
  '1. C19 派发流彻底做减法，移除 worktree、看 Diff、查看会话 ↗、去审批 ↗ 与强制 @ 前缀，仅保留 Incoming（头像 + 发起者纯名 + 摘要）与 Outgoing（小纸飞机 + Handed to / Asked + 目标纯名 + 摘要）。',
  '2. 点击整行空白处展开静默详情抽屉，正文超过 4 行自动启用底部渐变遮罩与 Show more / Show less 渐进展开切换。',
  '3. 点击 Bot 纯名 hover 显下划线并直跳发起方原对话或目标 Bot 会话，且绝不触发整行折叠。',
].join('\n');

const meta = {
  title: 'Session/DelegationCard',
  component: DelegationCard,
  args: {
    step: makeStep(),
  },
  decorators: [
    (Story) => <div className="w-full max-w-[680px]">{Story()}</div>,
  ],
} satisfies Meta<typeof DelegationCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Incoming：别的 Bot 派发给我（收起态 + 默认展开态 + Show more 渐进遮罩）。 */
export const IncomingCollapsedAndExpanded: Story = {
  render: () => (
    <DelegationStreamGroup
      defaultExpandedKeys={new Set(['inc-2'])}
      steps={[
        makeStep({
          key: 'inc-1',
          direction: 'incoming',
          originBotHandle: 'lead',
          originSessionId: 'sess-lead-home',
          at: '10:06 PM',
          rounds: [
            {
              callId: 'c-inc-1',
              task: '核心对话全链路顺次线性 Rebase（origin/dev ← #86 ← #92 ← #96）已全部完成',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 'inc-2',
          direction: 'incoming',
          originBotHandle: 'designer',
          originSessionId: 'sess-designer-r2',
          at: '10:18 PM',
          detailBody: LONG_INCOMING_BODY,
          rounds: [
            {
              callId: 'c-inc-2',
              task: 'R5.5–R5.6 冻结规格卡与 R2 交互原型已定稿，请按 1:1 像素基线施工',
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

/** Outgoing：我派发给别的 Bot（Handed to vs Asked 严格二元动词 + 静默详情抽屉 + 失败槽）。 */
export const OutgoingHandedToAndAsked: Story = {
  render: () => (
    <DelegationStreamGroup
      defaultExpandedKeys={new Set(['out-2'])}
      steps={[
        makeStep({
          key: 'out-1',
          direction: 'outgoing',
          purpose: 'handoff',
          agent: 'frontend-dev',
          assignedBotHandle: 'frontend-dev',
          at: '10:40 PM',
          rounds: [
            {
              callId: 'c-out-1',
              task: 'PR #96（Batch 5）R5.5–R5.6 极简派发流与单行 Needs you 落地',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 'out-2',
          direction: 'outgoing',
          purpose: 'question',
          agent: 'frontend-reviewer',
          assignedBotHandle: 'frontend-reviewer',
          at: '10:42 PM',
          subDelegationCount: 2,
          detailBody:
            '请对 PR #96 R2 重构进行独立工程与四象限复审，重点核查兄弟分层零嵌套按钮与 360px 窄屏截断表现。',
          rounds: [
            {
              callId: 'c-out-2',
              task: '独立工程与四象限复审：PR #96 第 2 轮 UAT 重构',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }),
        makeStep({
          key: 'out-3',
          direction: 'outgoing',
          purpose: 'task',
          agent: 'gh-push',
          assignedBotHandle: 'gh-push',
          at: '10:45 PM',
          error:
            'CONFLICT (content): Merge conflict in server/src/schema.py:142',
          rounds: [
            {
              callId: 'c-out-3',
              task: '同步推送最新 dev 基线分支',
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

/** 360px 窄宽超长摘要与展开静默详情卡（WorstCase，双主题自动巡检）。 */
export const WorstCase360px: Story = {
  render: () => (
    <div className="flex flex-col gap-1.5">
      <DelegationStreamRow
        defaultExpanded
        step={makeStep({
          key: 'wc-inc',
          direction: 'incoming',
          originBotHandle: 'lead',
          originSessionId: 'sess-lead',
          at: '10:06 PM',
          detailBody: LONG_INCOMING_BODY,
          rounds: [
            {
              callId: 'c-wc-inc',
              task: '完成 C17–C20 全量对话流极简重构、宿主隔离安全审批卡与三门禁自检验证',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        })}
      />
      <DelegationStreamRow
        step={makeStep({
          key: 'wc-out',
          direction: 'outgoing',
          purpose: 'question',
          assignedBotHandle: 'frontend-reviewer',
          at: '10:42 PM',
          rounds: [
            {
              callId: 'c-wc-out',
              task: '确认 360px 窄容器下无 worktree、无看 Diff、无强制 @ 前缀且零横滚溢出',
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        })}
      />
    </div>
  ),
  decorators: [
    (Story) => (
      <div className="w-full max-w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};

/** 统一会话活动流与 `N updates` 自动折叠组（1:1 对齐冻结规范 §4.4）。 */
export const SessionActivityNUpdates: Story = {
  render: () => (
    <div className="flex flex-col gap-3">
      <SessionActivityRunGroup
        steps={[
          {
            kind: 'session.activity',
            key: 'act-single',
            turn: false,
            activityId: 'act_s1',
            domain: 'mail',
            verb: 'asked',
            entityId: 'msg_1',
            state: null,
            subjectLabel: 'reviewer',
            summary: '请复审 PR #357 七大模块改动与双主题对比',
            targetKind: 'session',
            targetId: 'ses_rev',
            callId: null,
            detailBody: null,
            at: '10:38 PM',
          },
        ]}
      />
      <SessionActivityRunGroup
        defaultExpanded
        steps={[
          {
            kind: 'session.activity',
            key: 'act-1',
            turn: false,
            activityId: 'act_1',
            domain: 'swarm',
            verb: 'spawned',
            entityId: 'sw_1',
            state: 'running',
            subjectLabel: 'backend-dev',
            summary: '交付 GitHub 按 Bot 授权策略与审计日志 API',
            targetKind: 'session',
            targetId: 'ses_be',
            callId: null,
            detailBody: null,
            at: '10:40 PM',
          },
          {
            kind: 'session.activity',
            key: 'act-2',
            turn: false,
            activityId: 'act_2',
            domain: 'watch',
            verb: 'watch_armed',
            entityId: 'w_1',
            state: 'active',
            subjectLabel: 'LunaY77/ello#357',
            summary: '监听远端 CI 与评审意见',
            targetKind: 'url',
            targetId: 'https://github.com/LunaY77/ello/pull/357',
            callId: null,
            detailBody: null,
            at: '10:41 PM',
          },
          {
            kind: 'session.activity',
            key: 'act-3',
            turn: false,
            activityId: 'act_3',
            domain: 'work_item',
            verb: 'item_updated',
            entityId: 'wi_357',
            state: 'waiting',
            subjectLabel:
              'MacBook Pro 真机拉起 Ello Go 1.25 + Electron 40 验收',
            summary: '',
            targetKind: 'work_item',
            targetId: 'wi_357',
            callId: null,
            detailBody: null,
            at: '10:42 PM',
          },
        ]}
      />
    </div>
  ),
};
