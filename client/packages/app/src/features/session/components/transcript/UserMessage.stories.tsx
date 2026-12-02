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
