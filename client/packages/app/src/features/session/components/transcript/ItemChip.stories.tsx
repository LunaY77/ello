import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { AssistantItemRefChip, type ItemChipStatus } from './AssistantRefChip';

const meta = {
  title: 'Session/ItemChip',
  component: AssistantItemRefChip,
  args: {
    itemId: 'item-46',
    number: 46,
    title: '完成 Batch 5 宿主隔离安全审批卡',
    status: 'in_progress',
    onSelect: fn(),
  },
} satisfies Meta<typeof AssistantItemRefChip>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

const ALL_STATUSES: readonly {
  status: ItemChipStatus;
  num: number;
  title: string;
}[] = [
  { status: 'needs_you', num: 42, title: '等待确认生产发布窗口' },
  { status: 'in_progress', num: 46, title: '实施 C20 安全审批与决策卡' },
  { status: 'waiting', num: 47, title: '等待 CI 门禁回执' },
  { status: 'done', num: 48, title: '已归档 Batch 4 验收' },
  { status: 'canceled', num: 49, title: '已取消旧版实验方案' },
];

export const FiveStatuses: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-2">
      {ALL_STATUSES.map((item) => (
        <AssistantItemRefChip
          key={item.num}
          itemId={`item-${item.num}`}
          number={item.num}
          title={item.title}
          status={item.status}
        />
      ))}
    </div>
  ),
};

/** 极长标题截断 + 360px 窄屏（WorstCase，双主题自动巡检）。 */
export const WorstCaseLongTitle: Story = {
  args: {
    itemId: 'item-9999',
    number: 9999,
    title:
      '超长工作项标题：验证内联 ItemChip 在 240px 上限内稳定单行截断且左侧 10x10px BotItemStatusIcon 与 #9999 永不挤压换行',
    status: 'needs_you',
  },
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3 text-sm text-foreground">
        已关联工作项 <Story /> 请点击展开右栏详情。
      </div>
    ),
  ],
};
