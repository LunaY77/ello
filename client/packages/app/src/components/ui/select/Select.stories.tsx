import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from './Select';

const meta = {
  title: 'UI/Select',
  component: Select,
} satisfies Meta<typeof Select>;

export default meta;
type Story = StoryObj<typeof meta>;

export const SizeMatrix: Story = {
  render: function Render() {
    const [model, setModel] = useState('claude-sonnet');
    const [effort, setEffort] = useState('medium');
    return (
      <div className="flex flex-col gap-4">
        <div className="flex items-center gap-3">
          <span className="w-24 text-xs text-muted-foreground">sm (28px)</span>
          <Select value={model} onValueChange={setModel}>
            <SelectTrigger size="sm" aria-label="选择模型" className="w-48">
              <SelectValue placeholder="选择模型" />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectLabel>默认引擎</SelectLabel>
                <SelectItem value="claude-sonnet">Claude Sonnet</SelectItem>
                <SelectItem value="gemini-neon">Gemini Neon</SelectItem>
                <SelectItem value="codex">Codex</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>

        <div className="flex items-center gap-3">
          <span className="w-24 text-xs text-muted-foreground">md (32px)</span>
          <Select value={effort} onValueChange={setEffort}>
            <SelectTrigger size="md" aria-label="思考强度" className="w-48">
              <SelectValue placeholder="思考强度" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="low">低（Low）</SelectItem>
              <SelectItem value="medium">中（Medium）</SelectItem>
              <SelectItem value="high">高（High）</SelectItem>
            </SelectContent>
          </Select>
        </div>

        <div className="flex items-center gap-3">
          <span className="w-24 text-xs text-muted-foreground">Disabled</span>
          <Select disabled defaultValue="claude-sonnet">
            <SelectTrigger size="sm" aria-label="禁用选择器" className="w-48">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="claude-sonnet">Claude Sonnet</SelectItem>
            </SelectContent>
          </Select>
        </div>
      </div>
    );
  },
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex max-w-xs flex-col gap-3 rounded-lg border border-border bg-card p-3">
      <Select defaultValue="long-1">
        <SelectTrigger size="sm" aria-label="超长选项测试" className="w-full">
          <SelectValue placeholder="请选择…" />
        </SelectTrigger>
        <SelectContent>
          <SelectGroup>
            <SelectLabel>超长分组名称 / Workspace Profiles</SelectLabel>
            <SelectItem value="long-1">
              production-ap-northeast-1-desktop-electron-main-worktree-very-long-name
            </SelectItem>
            <SelectItem value="long-2">
              本地中文超长项目名称与分支路径组合示例（含 Emoji 🚀）
            </SelectItem>
          </SelectGroup>
          <SelectSeparator />
          <SelectGroup>
            <SelectLabel>禁用项</SelectLabel>
            <SelectItem value="disabled-item" disabled>
              已归档环境（不可选）
            </SelectItem>
          </SelectGroup>
        </SelectContent>
      </Select>
    </div>
  ),
};
