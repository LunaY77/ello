import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { MemoryTidyReceipt } from './MemoryTidyReceipt';
import type { MemoryTidyRun } from './transcript-state';

import { createSampleMemoryTidyRun } from '@/testing/memory-tidy-fixture';

const baseRun: MemoryTidyRun = createSampleMemoryTidyRun('dev-lead');

const emptyRun: MemoryTidyRun = {
  id: 'tidy_empty_1',
  botId: 'qa-watch',
  createdAt: '2026-12-01T03:00:00.000Z',
  sessionsScanned: 5,
  durationMs: 620,
  changesCount: 0,
  status: 'completed',
  diffSummary: {
    adds: [],
    updates: [],
    deletes: [],
    skipped: [],
  },
};

const runningRun: MemoryTidyRun = {
  ...baseRun,
  id: 'tidy_running_1',
  status: 'running',
};

const errorRun: MemoryTidyRun = {
  ...baseRun,
  id: 'tidy_error_1',
  status: 'error',
  errorMessage: '无法回滚 snapshots/tidy-20261201：快照校验和不匹配。',
};

const overflowRun: MemoryTidyRun = {
  id: 'tidy_overflow_1',
  botId: 'dev-lead',
  createdAt: '2026-12-01T02:15:00.000Z',
  sessionsScanned: 42,
  durationMs: 14820,
  changesCount: 9,
  status: 'completed',
  diffSummary: {
    adds: Array.from({ length: 4 }, (_, i) => ({
      uri: `ello://bots/dev-lead/memory/architecture_decision_record_number_${i + 1}_with_extended_slug`,
      summary: `新增架构约束 #${i + 1}：明确模块单向依赖与异步非阻塞 I/O 边界要求。`,
    })),
    updates: [
      {
        uri: 'ello://bots/dev-lead/memory/commit-convention',
        before_rev: 'sha256:aa12bc34',
        after_rev: 'sha256:ff98ed76',
        summary:
          '补充多波次并行分支 squash merge 与 Draft PR 人工审阅闸门说明。',
      },
      {
        uri: 'ello://bots/dev-lead/memory/testing-gates',
        before_rev: 'sha256:11223344',
        after_rev: 'sha256:55667788',
        summary: '更新五层自动化验证门禁与 Storybook 亮暗四象限验收细则。',
      },
    ],
    deletes: [
      {
        uri: 'ello://bots/dev-lead/memory/expired-polling-draft',
        summary: '移除已过期的轮询草稿策略。',
      },
    ],
    skipped: [
      {
        uri: 'ello://bots/dev-lead/memory/manual-owner-preferences',
        reason_code: 'manual_maintenance',
      },
      {
        uri: 'ello://bots/dev-lead/memory/production-release-checklist',
        reason_code: 'manual_maintenance',
      },
    ],
    memory_md_diff: baseRun.diffSummary.memory_md_diff,
  },
};

const meta = {
  title: 'Session/MemoryTidyReceipt',
  component: MemoryTidyReceipt,
  args: {
    run: baseRun,
    defaultOpen: true,
    onUndo: fn(),
  },
  decorators: [(Story) => <div className="w-[640px] p-4">{Story()}</div>],
} satisfies Meta<typeof MemoryTidyReceipt>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：展示无框回执与打开的记忆整理审计弹窗（含 adds/updates/deletes/skipped 与撤销范围选择）。 */
export const Default: Story = {};

/** 空态：本次扫描零变更，无需撤回。 */
export const Empty: Story = {
  args: {
    run: emptyRun,
    defaultOpen: true,
  },
};

/** 加载态：正在执行整理或正在撤回整理中。 */
export const Loading: Story = {
  args: {
    run: runningRun,
    defaultOpen: false,
    undoing: true,
  },
};

/** 错误态：撤回失败时展示清晰错误提示。 */
export const ErrorState: Story = {
  args: {
    run: errorRun,
    defaultOpen: true,
    undoError:
      '快照文件只读，撤回失败，请检查 ~/.ello/bots/dev-lead/snapshots 权限。',
  },
};

/** 溢出与边界态：大量变更、长 URI 与多项受保护跳过条目在窄弹窗内可流畅滚动。 */
export const Overflow: Story = {
  args: {
    run: overflowRun,
    defaultOpen: true,
  },
};
