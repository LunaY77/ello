import type { Meta, StoryObj } from '@storybook/react-vite';

import { DiffView } from './DiffView';

const LARGE_VIRTUALIZED_HUNKS = [
  {
    old_start: 1,
    old_lines: 578,
    new_start: 1,
    new_lines: 578,
    lines: Array.from({ length: 620 }, (_, idx) => {
      if (idx % 15 === 3) {
        return `-export function dispatch_${idx}(input: string) { return input.trim(); }`;
      }
      if (idx % 15 === 4) {
        return `+export function dispatch_${idx}(input: string, strict = true) { return strict ? input.trim() : input; }`;
      }
      return ` const slot_${idx} = resolveRouteHandler(${idx});`;
    }),
  },
];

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

export const SplitView: Story = {
  args: {
    defaultDiffStyle: 'split',
  },
  decorators: [(Story) => <div className="w-[880px]">{Story()}</div>],
};

export const LargeVirtualizedDiff: Story = {
  args: {
    path: 'client/packages/app/src/runtime/dispatch-table.ts',
    hunks: LARGE_VIRTUALIZED_HUNKS,
  },
  decorators: [(Story) => <div className="w-[760px]">{Story()}</div>],
};

/** C18：万行文件动态 `ch` 行号槽（5 位行号绝不裁切）+ 横向滚动超长代码行。 */
export const TenThousandLinesWorstCase: Story = {
  args: {
    path: 'client/packages/app/src/features/session/components/transcript/Transcript.tsx',
    hunks: [
      {
        old_start: 10240,
        old_lines: 3,
        new_start: 10240,
        new_lines: 4,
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
