import type { Meta, StoryObj } from '@storybook/react-vite';

import { DiffView } from './DiffView';

const meta = {
  title: 'Session/DiffView',
  component: DiffView,
  args: {
    path: 'src/auth/session.py',
    hunks: [
      {
        old_start: 10,
        old_lines: 5,
        new_start: 10,
        new_lines: 6,
        lines: [
          ' def refresh(token):',
          '-    claims = decode(token, verify=False)',
          '+    claims = decode(token, verify=True)',
          '     if claims.expired:',
          '-        raise Expired()',
          '+        revoke(claims.family)',
          '+        raise Expired(claims.sub)',
          '     return issue(claims.sub)',
        ],
      },
    ],
  },
  decorators: [(Story) => <div className="w-[680px]">{Story()}</div>],
} satisfies Meta<typeof DiffView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

/** C18：万行文件动态 `ch` 行号槽（5 位行号绝不裁切）+ 横向滚动超长代码行。 */
export const TenThousandLinesWorstCase: Story = {
  args: {
    path: 'client/packages/app/src/features/session/components/transcript/Transcript.tsx',
    hunks: [
      {
        old_start: 10240,
        old_lines: 4,
        new_start: 10240,
        new_lines: 5,
        lines: [
          '   const maxLineNo = computeMaxLineNumberFromAllParsedHunks(parsedHunks);',
          '-  const gutterClass = "w-[4ch] min-w-[4ch] px-1 text-right";',
          '+  const gutterCh = Math.max(3, String(maxLineNo).length);',
          '+  const gutterStyle = { width: `${gutterCh + 1}ch`, minWidth: `${gutterCh + 1}ch` };',
          '   return renderTableRowsWithHorizontalScroll(parsedHunks, gutterStyle, "--diff-add-bg", "--diff-del-bg");',
        ],
      },
    ],
  },
  decorators: [
    (Story) => (
      <div className="w-[360px]">
        <Story />
      </div>
    ),
  ],
};

/** 宽容器万行 Diff 对比度验证（自动双主题巡检）。 */
export const WideTenThousandLines: Story = {
  args: TenThousandLinesWorstCase.args,
  decorators: [
    (Story) => (
      <div className="w-[680px] rounded-lg bg-background p-4">
        <Story />
      </div>
    ),
  ],
};
