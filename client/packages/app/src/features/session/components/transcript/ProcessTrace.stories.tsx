import type { Meta, StoryObj } from '@storybook/react-vite';

import { ProcessTrace, type ProcessStep } from './ProcessTrace';

const SAMPLE_STEPS: readonly ProcessStep[] = [
  {
    kind: 'reasoning',
    key: 'r-1',
    turn: false,
    text: '先读取现有测试与配置文件，再运行命令验证输出。',
  },
  {
    kind: 'tools',
    key: 't-1',
    turn: false,
    calls: [
      {
        callId: 'c-read-1',
        name: 'read',
        arguments: JSON.stringify({ file_path: 'src/index.css' }),
        output: JSON.stringify({
          path: 'src/index.css',
          start_line: 1,
          num_lines: 40,
          total_lines: 340,
        }),
        outcome: 'success',
        metadata: {
          path: 'src/index.css',
          start_line: 1,
          num_lines: 40,
          total_lines: 340,
        },
      },
      {
        callId: 'c-bash-1',
        name: 'bash',
        arguments: JSON.stringify({
          command:
            'pnpm --filter @ello/app exec vitest run src/features/session/components/transcript/UserMessage.test.tsx --reporter=verbose',
        }),
        output: JSON.stringify({
          stdout:
            '✓ UserMessage renders quiet bubble and branch capsule (18ms)',
          stderr: '',
          exit_code: 0,
        }),
        outcome: 'success',
        metadata: {
          stdout:
            '✓ UserMessage renders quiet bubble and branch capsule (18ms)',
          stderr: '',
          exit_code: 0,
        },
      },
      {
        callId: 'c-bash-fail',
        name: 'bash',
        arguments: JSON.stringify({
          command:
            'pnpm --filter @ello/app exec tsc --noEmit --project tsconfig.strict.json --pretty false',
        }),
        output: JSON.stringify({
          stdout: '',
          stderr: 'error TS2322: Type string is not assignable to type number.',
          exit_code: 2,
        }),
        outcome: 'success',
        metadata: {
          stdout: '',
          stderr: 'error TS2322: Type string is not assignable to type number.',
          exit_code: 2,
        },
      },
    ],
  },
];

const meta = {
  title: 'Session/ProcessTrace',
  component: ProcessTrace,
  args: {
    sessionId: 'sess-story-trace',
    traceKey: 'trace-1',
    steps: SAMPLE_STEPS,
    noiseLevel: 'show_all',
    durationMs: 12_400,
    live: false,
  },
  decorators: [
    (Story) => <div className="w-full max-w-[680px]">{Story()}</div>,
  ],
} satisfies Meta<typeof ProcessTrace>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const LiveRunning: Story = {
  args: {
    live: true,
    durationMs: 3_200,
  },
};

export const HideSuccessful: Story = {
  args: {
    noiseLevel: 'hide_successful',
  },
};

/** 360px 窄屏超长命令横向滚动不切碎参数（WorstCase，双主题自动巡检）。 */
export const WorstCaseNarrow360px: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3">
        <Story />
      </div>
    ),
  ],
};
