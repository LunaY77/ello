import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { Switch } from './Switch';

const meta = {
  title: 'UI/Switch',
  component: Switch,
} satisfies Meta<typeof Switch>;

export default meta;
type Story = StoryObj<typeof meta>;

export const StateMatrix: Story = {
  render: function Render() {
    const [enabled, setEnabled] = useState(true);
    const [dnd, setDnd] = useState(false);
    return (
      <div className="flex max-w-sm flex-col gap-3 rounded-lg border border-border bg-card p-3">
        <label className="flex items-center justify-between gap-4 text-xs text-foreground">
          <span>开启状态（--primary 单色轨道）</span>
          <Switch checked={enabled} onCheckedChange={setEnabled} />
        </label>
        <label className="flex items-center justify-between gap-4 text-xs text-foreground">
          <span>关闭状态（勿扰模式）</span>
          <Switch checked={dnd} onCheckedChange={setDnd} />
        </label>
        <label className="flex items-center justify-between gap-4 text-xs text-muted-foreground">
          <span>禁用（已开启）</span>
          <Switch checked disabled />
        </label>
        <label className="flex items-center justify-between gap-4 text-xs text-muted-foreground">
          <span>禁用（已关闭）</span>
          <Switch checked={false} disabled />
        </label>
      </div>
    );
  },
};

export const WorstCase: Story = {
  render: () => (
    <div className="max-w-xs rounded-lg border border-border bg-card p-3">
      <label className="flex items-start justify-between gap-3">
        <span className="min-w-0 text-xs leading-5 text-foreground">
          当后台任务触发高风险命令审批或工作区产生未解决冲突时，允许系统通知穿透勿扰模式立即提醒
        </span>
        <Switch defaultChecked className="mt-0.5" />
      </label>
    </div>
  ),
};
