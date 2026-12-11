import type { Meta, StoryObj } from '@storybook/react-vite';

import { StreamingToolTrace } from './StreamingToolTrace';

import type { StreamToolItem } from '@/store/stream-buffer';

const meta = {
  title: 'Session/StreamingToolTrace',
  component: StreamingToolTrace,
  decorators: [
    (Story) => (
      <div className="max-w-[680px] bg-background p-6 text-foreground">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof StreamingToolTrace>;

export default meta;
type Story = StoryObj<typeof meta>;

const ACTIVE_TOOLS: StreamToolItem[] = [
  {
    kind: 'tool',
    callId: 'c1',
    name: 'Read',
    displayTitle: 'Read',
    argumentsSummary: 'client/packages/app/src/store/stream-buffer.ts',
    outputSummary: '218 lines',
    outcome: 'ok',
    startedAt: '2026-12-11T10:00:01.000Z',
    finishedAt: '2026-12-11T10:00:02.000Z',
  },
  {
    kind: 'tool',
    callId: 'c2',
    name: 'Edit',
    displayTitle: 'Edit',
    argumentsSummary:
      'client/packages/app/src/features/connection/components/ShellStatus.tsx',
    outputSummary: 'Updated context percentage',
    outcome: 'ok',
    startedAt: '2026-12-11T10:00:03.000Z',
    finishedAt: '2026-12-11T10:00:04.000Z',
  },
  {
    kind: 'tool',
    callId: 'c3',
    name: 'Bash',
    displayTitle: 'Bash',
    argumentsSummary:
      'pnpm --dir client vitest run src/store/stream-buffer.test.ts',
    outputSummary: '',
    outcome: 'running',
    startedAt: '2026-12-11T10:00:05.000Z',
    finishedAt: null,
  },
];

/** Default：长耗时运行期间实时露出已完成与正在执行的工具调用。 */
export const LiveRunning: Story = {
  args: {
    tools: ACTIVE_TOOLS,
    live: true,
  },
};

/** Error：含失败工具调用时的状态展示。 */
export const WithFailure: Story = {
  args: {
    tools: [
      ...ACTIVE_TOOLS.slice(0, 2),
      {
        kind: 'tool',
        callId: 'c4',
        name: 'Bash',
        displayTitle: 'Bash',
        argumentsSummary: 'pytest tests/test_harness.py',
        outputSummary: 'exit code 1',
        outcome: 'failed',
        startedAt: '2026-12-11T10:00:06.000Z',
        finishedAt: '2026-12-11T10:00:09.000Z',
      },
    ],
    live: true,
  },
};

/** Overflow：12 次连续工具调用默认折叠为最近 6 条，防止长跑 68 次工具刷屏。 */
export const OverflowManyCalls: Story = {
  args: {
    tools: Array.from({ length: 12 }, (_, index) => ({
      kind: 'tool' as const,
      callId: `call-${index + 1}`,
      name: index % 3 === 0 ? 'Bash' : index % 3 === 1 ? 'Read' : 'Grep',
      displayTitle:
        index % 3 === 0 ? 'Bash' : index % 3 === 1 ? 'Read' : 'Grep',
      argumentsSummary: `step-${index + 1} /Users/alandchen/Documents/Code/ello/client/packages/app/src/features/session/components/transcript/Transcript.tsx`,
      outputSummary: index === 11 ? '' : 'ok',
      outcome: index === 11 ? ('running' as const) : ('ok' as const),
      startedAt: `2026-12-11T10:00:${String(index + 10).padStart(2, '0')}.000Z`,
      finishedAt:
        index === 11
          ? null
          : `2026-12-11T10:00:${String(index + 11).padStart(2, '0')}.000Z`,
    })),
    live: true,
  },
};
