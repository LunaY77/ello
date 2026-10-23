import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { confirm, type ConfirmOptions } from './confirm-store';
import { ConfirmDialog } from './ConfirmDialog';

function Open(options: ConfirmOptions) {
  useEffect(() => {
    void confirm(options);
  }, [options]);
  return <ConfirmDialog />;
}

const meta = {
  title: 'Shared/ConfirmDialog',
  component: Open,
  args: {
    title: '删除会话“修复登录”',
    body: '删除后无法恢复。',
    confirmLabel: '删除',
    destructive: true,
  },
} satisfies Meta<typeof Open>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Delete: Story = {};
export const Rewind: Story = {
  args: {
    title: '回退到这条消息之前',
    body: '将以这条消息之前的对话新建一个会话，原会话保持不变。执行目录中的文件不会恢复。',
    confirmLabel: '回退',
    destructive: false,
  },
};
