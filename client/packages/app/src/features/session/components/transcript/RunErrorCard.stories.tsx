import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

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

/** Default：本机控制面内部错误（携带可复制排障 trace_id）。 */
export const InternalError: Story = {
  args: {
    errorCode: 'common.internal_error',
    errorMessage:
      'full_access mode requires ExecutionBoundary.allow_full_access=True.',
    origin: 'system',
    retryable: false,
    traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
    at: '2026-12-11T10:21:00.000Z',
  },
};

/** 422 上下文超窗：引导 `/compact` 提示与客户端归属标签。 */
export const ContextOverflow: Story = {
  args: {
    errorCode: 'harness.context_overflow',
    errorMessage: 'Conversation context exceeds the 200k model window.',
    origin: 'client',
    retryable: false,
    hint: 'Run /compact to compress history or start a new session.',
    requestId: 'req_01JXYZ9001',
    at: '2026-12-11T10:22:00.000Z',
  },
};

/** 502 上游执行异常（可重试 + 退避提示 + trace_id）。 */
export const UpstreamRetryable: Story = {
  args: {
    errorCode: 'harness.execution_error',
    errorMessage: 'Upstream provider stream interrupted unexpectedly.',
    origin: 'upstream',
    retryable: true,
    retryAfterSeconds: 15,
    traceId: '8a1f4c09e2d34a11b5f70021c9d34e10',
    onRetry: fn(),
    at: '2026-12-11T10:23:00.000Z',
  },
};

/** WorstCase：超长无空格路径与多行堆栈报错，验证安全折行不撑破窄容器且可展开。 */
export const WorstCaseLongError: Story = {
  args: {
    errorCode: 'harness.execution_error',
    errorMessage: [
      'Subprocess exited with code 137 while executing https://internal.example.invalid/very/long/unbreakable/token/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
      'Traceback (most recent call last):',
      '  at server/biz/service/harness/subprocess_handle.go:363 (readStream)',
      '  at server/biz/service/session/outcome.go:202 (persistUnexpectedFailure)',
      'RuntimeError: ExecutionBoundary.AllowFullAccess=false rejected sandbox escape attempt in worker worktree /Users/dev/Code/ello/worktrees/122-run-error-live-tool-trace',
      'Additional diagnostic context: exit_signal=SIGKILL memory_rss_mb=2048 elapsed_ms=1146000',
    ].join('\n'),
    origin: 'upstream',
    retryable: true,
    traceId: '9c7e2b4011a44b9088f1c3d5e6a7b8c9',
    onRetry: fn(),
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
