import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { RewindDialog } from './RewindDialog';
import { RewindRestoreBanner } from './RewindRestoreBanner';

const meta = {
  title: 'Session/RewindDialog',
  component: RewindDialog,
  args: {
    open: true,
    onOpenChange: fn(),
    messageText:
      '帮我把 permissions.py 的工具白名单改严格，顺便跑一下单元测试。',
    attachmentCount: 2,
    discardedCount: 4,
    hasFileChangesAfter: true,
    running: false,
    submitting: false,
    error: null,
    onConfirm: fn(),
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="min-h-[360px] w-full p-6 text-xs text-muted-foreground">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof RewindDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：后续存在文件改动，三个选项均可用，打开时焦点默认落在 Cancel。 */
export const Default: Story = {};

/** 无文件改动空态：`hasFileChangesAfter === false` 时智能禁用“同时还原文件”并明示原因。 */
export const Empty: Story = {
  args: {
    messageText: '先解释一下 SQLite WAL 与 BEGIN IMMEDIATE 的区别。',
    attachmentCount: 0,
    discardedCount: 1,
    hasFileChangesAfter: false,
  },
};

/** 提交加载态：防连点重入并禁用操作按钮。 */
export const Loading: Story = {
  args: {
    submitting: true,
  },
};

/** 错误态：回退请求失败或任务运行中守卫提示。 */
export const ErrorState: Story = {
  args: {
    error: '创建工作区安全检查点失败：git status 返回权限不足（EACCES）。',
  },
};

/** 溢出与边界态：超长多行 Prompt、大量附件与顶部 Restore 横幅联排展示。 */
export const Overflow: Story = {
  args: {
    messageText:
      '请把 client/packages/app/src/features/session/components/transcript/very_long_non_breaking_identifier_for_overflow_boundary_verification.tsx 的虚拟列表和回退逻辑重构一遍，保留完整历史审计日志并在每轮执行前建立轻量 Git 检查点快照，同时支持中文与 English 长文本无截断溢出测试。',
    attachmentCount: 12,
    discardedCount: 48,
    hasFileChangesAfter: true,
  },
  decorators: [
    (Story) => (
      <div className="w-[720px]">
        <RewindRestoreBanner
          receipt={{
            rewindId: 'rw_overflow_99',
            sessionId: 's-demo',
            discardedCount: 48,
            diskChangesKept: false,
            rewoundAt: '2026-12-01T08:15:00.000Z',
            targetExcerpt: '超长提示词回退恢复条',
          }}
          onRestore={fn()}
          onDismiss={fn()}
        />
        {Story()}
      </div>
    ),
  ],
};
