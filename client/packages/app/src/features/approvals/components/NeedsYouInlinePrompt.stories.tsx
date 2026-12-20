import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import {
  NeedsYouComposerDockStrip,
  NeedsYouInlinePrompt,
  SupersededChoicesFoldRow,
} from './NeedsYouInlinePrompt';

const meta = {
  title: 'Approvals/NeedsYouInlinePrompt',
  component: NeedsYouInlinePrompt,
  args: {
    inboxId: 'inb_01R5NEEDS_YOU_DEMO',
    title: '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
    onOpen: fn(),
  },
  decorators: [
    (Story) => <div className="w-full max-w-[640px]">{Story()}</div>,
  ],
} satisfies Meta<typeof NeedsYouInlinePrompt>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 待决态：1:1 复原图 9 极简单行（7px 暖琥珀圆点 + 无胶囊 Needs you + 单行截断标题 + ↗）。 */
export const Default: Story = {};

/** 关联工作项待决态：点击打开右栏 ItemDetailView。 */
export const LinkedWorkItem: Story = {
  args: {
    itemId: 'witem_188',
    inboxId: 'inb_01LINKED_WORK_ITEM',
    title: '请确认核心对话全链路第 2 轮重做方案是否直接合入 dev？',
  },
};

/** 右栏已打开并聚焦当前决策项。 */
export const ActiveInRightPanel: Story = {
  args: {
    active: true,
  },
};

/** 已答复态：永久原位收敛为安静单行记录（✓ 已答复 · <标题> → <答案> ↗）。 */
export const ResolvedInline: Story = {
  args: {
    title: '确认本次发版目标产物',
    resolvedAnswer: '仅 Mac ARM64 DMG',
  },
};

/** 360px 窄宽超长标题截断与零溢出（Light/Dark 自动巡检）。 */
export const WorstCase360px: Story = {
  args: {
    title:
      '当多个并行执行器同时触发 NeedsYou 且存在超长标识 CONFLICT_RESOLUTION_POLICY_2026_BATCH5 时，请确认是否统一收归右栏决策详情',
  },
  decorators: [
    (Story) => (
      <div className="w-full max-w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};

/** 连续旧提问折叠条（替代重复的“✓ 已答复 · ... → 已忽略”刷屏卡片）。 */
export const SupersededFoldRow: Story = {
  render: () => (
    <SupersededChoicesFoldRow
      defaultOpen
      items={[
        {
          id: 'inb_old_1',
          inboxId: 'inb_old_1',
          itemId: 'wi_357',
          title: '是否先验证后端契约再动前端？',
          state: 'superseded',
        },
        {
          id: 'inb_old_2',
          inboxId: 'inb_old_2',
          itemId: 'wi_357',
          title: '确认本次视觉稿暗色卡片边线对比度',
          state: 'superseded',
        },
        {
          id: 'inb_old_3',
          inboxId: 'inb_old_3',
          itemId: 'wi_357',
          title: '已作废的历史确认项',
          state: 'voided',
        },
      ]}
    />
  ),
};

/** 运行中吸底 34px 中性 Needs you 轻提示条（零大面积琥珀底）。 */
export const ComposerDockStrip: Story = {
  render: () => (
    <div className="overflow-hidden rounded-xl border border-border bg-card">
      <NeedsYouComposerDockStrip
        items={[
          {
            id: 'inb_active_1',
            itemId: 'wi_357',
            title: '请确认 7 个交互模块视觉验收基线是否放行？',
          },
          {
            id: 'inb_active_2',
            itemId: 'wi_358',
            title: '确认 Electron 40 打包签名证书配置',
          },
        ]}
      />
    </div>
  ),
};
