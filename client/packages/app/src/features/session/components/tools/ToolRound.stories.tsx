import type { Meta, StoryObj } from '@storybook/react-vite';

import { ToolRound } from './ToolRound';

import { editedSession, SessionBuilder } from '@/testing/session-builder';

const edited = editedSession();
const calls = Object.values(edited.tools);

function readRound() {
  const builder = new SessionBuilder().user('看看三个文件').runStarted();
  const files = ['src/auth.py', 'src/token.py', 'tests/test_auth.py'];
  builder.assistant({
    tool_calls: files.map((file, index) => ({
      id: `r${index}`,
      type: 'function',
      function: {
        name: 'read',
        arguments: JSON.stringify({ file_path: file }),
      },
    })),
  });
  files.forEach((file, index) =>
    builder
      .toolCalled(
        `r${index}`,
        'read',
        { file_path: file },
        { title: 'Read', summary: file },
      )
      .toolResult(
        `r${index}`,
        'x',
        { path: file, start_line: 1, num_lines: 40, total_lines: 40 },
        'success',
        '40 lines',
      ),
  );
  return Object.values(builder.runEnded().build().tools);
}

const meta = {
  title: 'Session/ToolRound',
  component: ToolRound,
  args: { sessionId: edited.sessionId, roundKey: 'round', calls },
  decorators: [(Story) => <div className="w-[720px]">{Story()}</div>],
} satisfies Meta<typeof ToolRound>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 读文件与编辑：编辑默认展开 diff，配对行做词级高亮。 */
export const ReadAndEdit: Story = {};

/** 同一轮 3 个以上非改动调用合并为一个工具组。 */
export const Grouped: Story = { args: { calls: readRound() } };
