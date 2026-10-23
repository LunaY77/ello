import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { InlineEdit } from './InlineEdit';

const meta = {
  title: 'Shared/InlineEdit',
  component: InlineEdit,
  args: { initial: '修复登录', label: '会话标题', onDone: fn() },
  decorators: [(Story) => <div className="w-72">{Story()}</div>],
} satisfies Meta<typeof InlineEdit>;

export default meta;
export const Default: StoryObj<typeof meta> = {};
