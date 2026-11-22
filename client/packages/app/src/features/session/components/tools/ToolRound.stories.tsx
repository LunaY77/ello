import type { Meta, StoryObj } from '@storybook/react-vite';

import { buildSteps } from '../../model/steps';
import type { ToolCall } from '../../model/tool-view';

import { ToolRound } from './ToolRound';

import { demoRecords, RecordBuilder } from '@/testing/record-builder';

function toolCalls(records: ReturnType<typeof demoRecords>): ToolCall[] {
  return buildSteps(records).steps.flatMap((step) =>
    step.kind === 'tools' ? step.calls : [],
  );
}

function readRound(): ToolCall[] {
  const files = ['src/auth.py', 'src/token.py', 'tests/test_auth.py'];
  const builder = new RecordBuilder().runStarted().owner('看看三个文件', 1);
  builder.calls(
    ...files.map((file, index) => ({
      id: `r${index}`,
      name: 'read',
      args: { file_path: file },
    })),
  );
  files.forEach((file, index) =>
    builder.result(`r${index}`, 'x', {
      path: file,
      start_line: 1,
      num_lines: 40,
      total_lines: 40,
    }),
  );
  return toolCalls(builder.runEnded().build());
}

function failedRound(): ToolCall[] {
  return toolCalls(
    new RecordBuilder()
      .runStarted()
      .owner('跑一下测试', 1)
      .call('b1', 'bash', { command: 'pytest -q' })
      .result('b1', 'exit 1', { stdout: '', stderr: '1 failed', exit_code: 1 })
      .call('b2', 'send_message', { text: '测试挂了' })
      .result(
        'b2',
        'Session interrupted; the tool call may or may not have run.',
        undefined,
        'failed',
      )
      .runEnded('interrupted')
      .build(),
  );
}

const meta = {
  title: 'Session/ToolRound',
  component: ToolRound,
  args: {
    sessionId: 's-demo',
    roundKey: 'round',
    calls: toolCalls(demoRecords()),
  },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof ToolRound>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 读文件与编辑：编辑默认展开 diff。 */
export const ReadAndEdit: Story = {};

/** 同一次请求 3 个以上非改动调用合并为一个工具组。 */
export const Grouped: Story = { args: { calls: readRound() } };

/** 失败的命令默认展开；被进程重启打断的调用标“被打断”。 */
export const FailedAndInterrupted: Story = { args: { calls: failedRound() } };
