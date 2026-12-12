import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { TurnRail, type TurnRailItem } from './TurnRail';

const meta = {
  title: 'Transcript/TurnRail',
  component: TurnRail,
  parameters: { layout: 'fullscreen' },
  args: {
    onJump: fn(),
  },
  decorators: [
    (Story) => (
      <div className="@container relative h-[420px] w-full bg-background p-8">
        <div className="max-w-[540px] space-y-3 text-sm text-muted-foreground">
          <p>悬停右侧居中刻度轨可预览对应轮次的用户提问与助手摘要。</p>
        </div>
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof TurnRail>;

export default meta;
type Story = StoryObj<typeof meta>;

const SAMPLE_TURNS: TurnRailItem[] = [
  {
    key: 't1',
    entryIndex: 0,
    turnNumber: 1,
    preview: '帮我分析一下为什么 Mermaid 全屏弹窗被锁在 896px 宽？',
    assistantSummary:
      '根因是 MarkdownRichPreview.tsx 中的 DialogContent 设置了 max-w-4xl，建议改为 w-[calc(100vw-32px)] 与 h-[calc(100vh-32px)] 并补齐顶部缩放条。',
  },
  {
    key: 't2',
    entryIndex: 1,
    turnNumber: 2,
    preview: '顺便把 HTML 代码块默认切到预览态，去掉零脚本沙箱文案',
    assistantSummary:
      '已将 HtmlCodeBlockPreview 默认状态改为 preview，顶栏精简为左侧 html 标签与右侧 预览 | 源码 分段切换器和复制按钮。',
  },
  {
    key: 't3',
    entryIndex: 2,
    turnNumber: 3,
    preview: '给用户消息气泡加上 Markdown 渲染并修复短消息被撑宽的问题',
    assistantSummary:
      '已解耦 user-message-bubble（w-fit）与底部操作栏，并为正文及顶部引用预览块接入紧凑 Markdown 渲染器。',
  },
];

export const MultiTurn: Story = {
  args: {
    items: SAMPLE_TURNS,
    activeIndex: 1,
  },
};

export const ManyTurns: Story = {
  args: {
    items: Array.from({ length: 12 }, (_, idx) => ({
      key: `turn-${idx + 1}`,
      entryIndex: idx,
      turnNumber: idx + 1,
      preview: `第 ${idx + 1} 轮：核查 Wave 1 UAT 验收细节与 Light/Dark 双主题对比度`,
      assistantSummary: `已完成第 ${idx + 1} 项核查并确认所有语义 Token 符合 DESIGN.md 规范。`,
    })),
    activeIndex: 5,
  },
};
