import type { Meta, StoryObj } from '@storybook/react-vite';
import { ArrowUp, Settings } from 'lucide-react';

import { Button } from './Button';

const meta = {
  title: 'UI/Button',
  component: Button,
  args: { children: '连接' },
  argTypes: {
    variant: {
      control: 'select',
      options: [
        'default',
        'destructive',
        'outline',
        'secondary',
        'ghost',
        'link',
        'pill',
      ],
    },
    size: {
      control: 'select',
      options: [
        'default',
        'xs',
        'sm',
        'lg',
        'icon',
        'icon-xs',
        'icon-sm',
        'icon-lg',
      ],
    },
  },
} satisfies Meta<typeof Button>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Primary: Story = {};
export const Destructive: Story = {
  args: { variant: 'destructive', children: '删除' },
};
export const Outline: Story = {
  args: { variant: 'outline', children: '取消' },
};
export const Pill: Story = { args: { variant: 'pill', children: '新会话' } };

export const Icons: Story = {
  render: () => (
    <div className="flex items-center gap-2">
      <Button size="icon" aria-label="发送">
        <ArrowUp />
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label="设置">
        <Settings />
      </Button>
    </div>
  ),
};
