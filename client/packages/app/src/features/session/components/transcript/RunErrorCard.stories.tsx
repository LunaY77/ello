import type { Meta, StoryObj } from '@storybook/react-vite';

import { RunErrorCard } from './RunErrorCard';

const meta = {
  title: 'Session/RunErrorCard',
  component: RunErrorCard,
  decorators: [
    (Story) => (
      <div className="bg-background p-6 text-foreground">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof RunErrorCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default：内部错误（如 full_access 未启用导致的 INTERNAL_ERROR）。 */
export const InternalError: Story = {
  args: {
    errorCode: 'INTERNAL_ERROR',
    errorMessage:
      'full_access mode requires ExecutionBoundary.allow_full_access=True.',
    at: '2026-12-11T10:21:00.000Z',
  },
};

/** 403 权限拒绝错误卡片。 */
export const PermissionDenied: Story = {
  args: {
    errorCode: 'PERMISSION_DENIED',
    errorMessage:
      '403 PERMISSION_DENIED: full_access is disabled in config.toml ([security] allow_full_access = false).',
    at: '2026-12-11T10:22:00.000Z',
  },
};

/** WorstCase：超长无空格路径与多行堆栈报错，验证安全折行不撑破窄容器且可展开。 */
export const WorstCaseLongError: Story = {
  args: {
    errorCode: 'HARNESS_PROCESS_CRASHED',
    errorMessage: [
      'Subprocess exited with code 137 while executing https://internal.example.invalid/very/long/unbreakable/token/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
      'Traceback (most recent call last):',
      '  File "/Users/alandchen/Documents/Code/ello/python/packages/ello/src/ello/services/harness/subprocess_handle.py", line 363, in _read_stream',
      '  File "/Users/alandchen/Documents/Code/ello/python/packages/ello/src/ello/services/runs/outcome.py", line 202, in persist_unexpected_failure',
      'RuntimeError: ExecutionBoundary.allow_full_access=False rejected sandbox escape attempt in worker worktree /Users/alandchen/Documents/Code/ello/worktrees/122-wave0-run-error-live-tool-trace',
      'Additional diagnostic context: exit_signal=SIGKILL memory_rss_mb=2048 elapsed_ms=1146000',
    ].join('\n'),
    at: '2026-12-11T10:25:00.000Z',
  },
  decorators: [
    (Story) => (
      <div className="max-w-[360px] bg-background p-4 text-foreground">
        <Story />
      </div>
    ),
  ],
};
