import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { NeedsYouDecisionCard } from './NeedsYouDecisionCard';

const SAMPLE_OPTIONS = [
  {
    id: 'opt-1',
    label: '直接基于 Batch 4 HEAD 切出独立 Worktree 施工',
    description: '隔离工作树零污染主仓，保留完整回溯基线',
    recommended: true,
  },
  {
    id: 'opt-2',
    label: '先合入最新 dev 再重放 Batch 4 补丁',
    description: '可能引入跨批次冲突，需要额外解决 rebase',
  },
  {
    id: 'opt-3',
    label: '暂缓执行，等待 BE-Wave 1 合入后再启动',
  },
];

const meta = {
  title: 'Approvals/NeedsYouDecisionCard',
  component: NeedsYouDecisionCard,
  args: {
    id: 'ny-story-1',
    question: 'Batch 5 施工分支策略确认？',
    context: '检测到主仓 dev 与 Batch 4 验证基线存在分叉，请选择本次施工基线。',
    options: SAMPLE_OPTIONS,
    allowNote: true,
    onSubmit: fn(),
    onDismiss: fn(),
  },
  decorators: [
    (Story) => <div className="w-full max-w-[620px]">{Story()}</div>,
  ],
} satisfies Meta<typeof NeedsYouDecisionCard>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const ResolvedInline: Story = {
  args: {
    resolvedOptionId: 'opt-1',
    resolvedVia: 'app',
    resolvedAt: '17:24',
  },
};

/** 恶意外部 CSS 覆写主题变量验证：.security-surface 消费 --sec-* 抗篡改。 */
export const HostileCssOverrideProof: Story = {
  decorators: [
    (Story) => (
      <div
        style={
          {
            '--background': '#ff00ff',
            '--card': '#00ff00',
            '--foreground': '#ffff00',
            '--muted-foreground': '#00ffaa',
            '--warning': '#ff00aa',
            '--border': '#00ffff',
            '--primary': '#ff0000',
          } as React.CSSProperties
        }
        className="w-full max-w-[620px] rounded-lg p-3"
      >
        <Story />
      </div>
    ),
  ],
};

export const WorstCase360px: Story = {
  args: {
    question:
      '当审批列表发生多端 409 并发冲突且存在超长不可断行标识 CONFLICT_RESOLUTION_POLICY_2026_BATCH5 时如何收敛？',
    options: Array.from({ length: 9 }, (_, i) => ({
      id: `opt-${i + 1}`,
      label: `选项 ${i + 1}：静默刷新列表并收敛为永久内联已决态（不抛红框崩溃）`,
      recommended: i === 0,
    })),
  },
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
