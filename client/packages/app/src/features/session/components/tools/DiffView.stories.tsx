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
export const Default: StoryObj<typeof meta> = {};
