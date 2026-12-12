import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { UserMessage } from './UserMessage';

const meta = {
  title: 'Session/UserMessage',
  component: UserMessage,
  args: {
    text: '明早 9 点提醒我给王磊回邮件',
    at: '2026-11-23T14:59:00.000Z',
    onRewind: fn(),
  },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof UserMessage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Short: Story = {};

/** 从飞书来，带文件和一条被回复的消息。 */
export const FromFeishu: Story = {
  args: {
    channel: 'feishu',
    files: ['报价.pdf'],
    carried: [
      { sentAt: '2026-11-23 09:00 +08:00', text: '早上好，今天有三件事…' },
    ],
  },
};

/** 超过 12 行折叠，底部“展开全部”。 */
export const LongPaste: Story = {
  args: {
    text: Array.from(
      { length: 30 },
      (_, index) => `ERROR line ${index + 1}: connection reset by peer`,
    ).join('\n'),
  },
};

/** 待发送状态：气泡半透明，不显示回退操作条。 */
export const Pending: Story = {
  args: {
    pending: true,
    onRewind: undefined,
    at: undefined,
  },
};

/** 富标记混排：@bot、@file、/cmd、$skill、/skill:name 与 #chat 渲染为无前导符号胶囊，且不误伤邮箱、URL 与金额。 */
export const WithRichTokens: Story = {
  args: {
    text: '请 @coder 用 $code-review 和 /skill:frontend-design 审查 @client/packages/app/src/app.tsx，顺便执行 /compact 并关联 #design-review。\n不要改动 alice@example.com、https://example.com/a/b、$99.50 或 foo/bar。',
  },
};

/** 超长带芯片消息：超过 12 行依然正常折叠并支持展开全部。 */
export const LongWithTokens: Story = {
  args: {
    text: [
      '请 @coder 先执行 /compact 再用 $code-review 检查 @src/features/session/UserMessage.tsx：',
      ...Array.from(
        { length: 16 },
        (_, index) =>
          `第 ${index + 1} 项：核对 #design-review 中的边界条件与单测覆盖`,
      ),
    ].join('\n'),
  },
};

const SAMPLE_THUMB =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAQAAAADCAIAAAA7ljmRAAAAD0lEQVR42mP4z8BQDwAEgAF/QualIQAAAABJRU5ErkJggg==';

/** 已发送带 Antigravity 网页元素批注的消息气泡：顶部显示可读批注计数与干净正文，点击展开只读分组详情。 */
export const WithBrowserComments: Story = {
  args: {
    text: [
      'Comments on artifact URI: https://www.google.com/ (page title: "Google")',
      '',
      'Selection:',
      '>[Element: img.holiday-logo] 2026 年季節の祝日',
      '>Image: 0',
      '',
      'Comment: "test comment"',
      '',
      'Comments on artifact URI: https://www.baidu.com/ (page title: "百度一下，你就知道")',
      '',
      'Selection:',
      '>[Element: #head_wrapper > div > div]',
      '>Image: 1',
      '',
      'Comment: "把按钮圆角调大一点"',
      '',
      '请按这两条网页批注帮我调整样式。',
    ].join('\n'),
    images: [
      { kind: 'local', url: SAMPLE_THUMB },
      { kind: 'local', url: SAMPLE_THUMB },
      { kind: 'local', url: SAMPLE_THUMB },
    ],
  },
};

/** C17：3 层嵌套分叉 `< 2 / 3 >` 胶囊 + `image_ref` 内联芯片（含缺失图降级）+ Edit & Fork。 */
export const NestedBranchesAndImageRef: Story = {
  args: {
    text: '参考 Image #1 和缺失图继续修改布局',
    segments: [
      { type: 'text', text: '参考 ' },
      { type: 'image_ref', attachment_id: 'att-1', index: 1 },
      { type: 'text', text: ' 与 ' },
      { type: 'image_ref', attachment_id: 'att-missing', missing: true },
      { type: 'text', text: ' 继续优化对话流布局' },
    ],
    onEditAndFork: fn(),
    onSelectBranch: fn(),
    branchGroup: {
      forked_at_node_id: 'nd_turn_2',
      current_index: 1,
      total: 3,
      branches: [
        {
          session_id: 'sess-root',
          title: '主分支',
          is_current: false,
          latest_seq: 12,
          created_at: '2026-12-06T08:00:00.000Z',
          updated_at: '2026-12-06T08:05:00.000Z',
        },
        {
          session_id: 'sess-branch-b',
          title: '嵌套分支 B',
          is_current: true,
          latest_seq: 18,
          created_at: '2026-12-06T08:10:00.000Z',
          updated_at: '2026-12-06T08:15:00.000Z',
        },
        {
          session_id: 'sess-branch-c',
          title: '嵌套分支 C',
          is_current: false,
          latest_seq: 20,
          created_at: '2026-12-06T08:20:00.000Z',
          updated_at: '2026-12-06T08:25:00.000Z',
        },
      ],
    },
  },
};

/** C17：非原生回退引擎自动降级（仅显示 Copy + Edit & Fork），暗色主题 + 360px 窄屏压力态。 */
export const WorstCase: Story = {
  args: {
    text: '请 @backend-dev 检查超长不可断行标识 SUPER_LONG_UNBREAKABLE_IDENTIFIER_2026_BATCH5_C17_VERIFICATION_TOKEN 并执行 /compact',
    nativeRewindSupported: false,
    onEditAndFork: fn(),
    onSelectBranch: fn(),
    branchGroup: {
      forked_at_node_id: 'nd_turn_3',
      current_index: 1,
      total: 3,
      branches: [
        {
          session_id: 's1',
          title: 'v1',
          is_current: false,
          latest_seq: 1,
          created_at: '2026-12-06T08:00:00.000Z',
          updated_at: '2026-12-06T08:00:00.000Z',
        },
        {
          session_id: 's2',
          title: 'v2',
          is_current: true,
          latest_seq: 2,
          created_at: '2026-12-06T08:01:00.000Z',
          updated_at: '2026-12-06T08:01:00.000Z',
        },
        {
          session_id: 's3',
          title: 'v3',
          is_current: false,
          latest_seq: 3,
          created_at: '2026-12-06T08:02:00.000Z',
          updated_at: '2026-12-06T08:02:00.000Z',
        },
      ],
    },
  },
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};

/** 极短消息（UAT #11）：气泡紧贴文本收缩至 w-fit，不被下方操作栏拉宽。 */
export const ShortHi: Story = {
  args: {
    text: 'hi',
    at: '2026-12-11T10:00:00.000Z',
    onRewind: fn(),
    onEditAndFork: fn(),
  },
};

/** 气泡内 Markdown + 顶部引用预览块（UAT #12）：正文与引用块均支持粗体、行内代码、列表与链接。 */
export const MarkdownWithQuotedExcerpt: Story = {
  args: {
    text: [
      '> **Verifying** `MarkdownRichPreview.tsx` 与 `ProcessTrace.tsx` 的双主题对比度',
      '> 确认折叠态零残留旧文案。',
      '',
      '请再核对一下 **以下 2 项**：',
      '- `HtmlCodeBlockPreview` 默认处于预览态',
      '- `ChangedFilesCard` 超过 5 行可平滑展开',
    ].join('\n'),
    at: '2026-12-11T10:05:00.000Z',
    onRewind: fn(),
  },
};
