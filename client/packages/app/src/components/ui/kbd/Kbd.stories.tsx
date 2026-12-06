import type { Meta, StoryObj } from '@storybook/react-vite';

import { Kbd, KbdGroup } from './Kbd';

const meta = {
  title: 'UI/Kbd',
  component: Kbd,
  args: { children: '⌘J' },
} satisfies Meta<typeof Kbd>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Combinations: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-3">
      <Kbd>⌘K</Kbd>
      <KbdGroup>
        <Kbd>⌘</Kbd>
        <Kbd>⇧</Kbd>
        <Kbd>P</Kbd>
      </KbdGroup>
      <Kbd>Esc</Kbd>
      <Kbd>99</Kbd>
    </div>
  ),
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex max-w-xs items-center justify-between gap-2 rounded-md border border-border bg-card px-2.5 py-2 text-xs">
      <span className="truncate text-foreground">
        在当前隔离工作区中打开命令面板并过滤最近会话
      </span>
      <KbdGroup className="shrink-0">
        <Kbd>Ctrl</Kbd>
        <Kbd>Alt</Kbd>
        <Kbd>Shift</Kbd>
        <Kbd>K</Kbd>
      </KbdGroup>
    </div>
  ),
};
