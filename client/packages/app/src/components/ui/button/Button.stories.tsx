import type { Meta, StoryObj } from '@storybook/react-vite';
import { ArrowUp, Plus, Settings, Trash2 } from 'lucide-react';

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
        'xs',
        'sm',
        'md',
        'default',
        'lg',
        'icon-xs',
        'icon-sm',
        'icon',
        'icon-lg',
      ],
    },
    loading: { control: 'boolean' },
    disabled: { control: 'boolean' },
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

export const StateMatrix: Story = {
  render: () => {
    const variants = [
      'default',
      'secondary',
      'outline',
      'ghost',
      'destructive',
      'link',
    ] as const;
    return (
      <div className="flex flex-col gap-5">
        <div className="flex flex-col gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            Variants × Default / Loading（宽锁防抖动） / Disabled
          </h3>
          <div className="grid grid-cols-3 gap-2.5 sm:max-w-lg">
            {variants.map((variant) => (
              <div key={variant} className="contents">
                <Button variant={variant} size="sm">
                  {variant}
                </Button>
                <Button variant={variant} size="sm" loading>
                  {variant}
                </Button>
                <Button variant={variant} size="sm" disabled>
                  {variant}
                </Button>
              </div>
            ))}
          </div>
        </div>

        <div className="flex flex-col gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            Sizes（xs 24px / sm 28px / md 32px / icon-xs / icon-sm）
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="xs">
              <Plus />
              xs (24px)
            </Button>
            <Button size="sm">
              <Plus />
              sm (28px)
            </Button>
            <Button size="md">
              <Plus />
              md (32px)
            </Button>
            <Button size="icon-xs" variant="outline" aria-label="新建">
              <Plus />
            </Button>
            <Button size="icon-sm" variant="ghost" aria-label="设置">
              <Settings />
            </Button>
            <Button size="icon" aria-label="发送">
              <ArrowUp />
            </Button>
          </div>
        </div>
      </div>
    );
  },
};

export const Icons: Story = {
  render: () => (
    <div className="flex items-center gap-2">
      <Button size="icon" aria-label="发送">
        <ArrowUp />
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label="设置">
        <Settings />
      </Button>
      <Button variant="outline" size="icon-xs" loading aria-label="删除中">
        <Trash2 />
      </Button>
    </div>
  ),
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex max-w-xs flex-col gap-2 rounded-lg border border-border bg-card p-3">
      <Button variant="default" size="md" className="w-full">
        <span className="truncate">
          确认执行超长危险命令并同步更新全部远端工作区状态
        </span>
      </Button>
      <div className="flex items-center gap-2">
        <Button variant="outline" size="sm" loading>
          正在保存超长配置项名称…
        </Button>
        <Button variant="destructive" size="sm" disabled>
          不可点击态
        </Button>
      </div>
    </div>
  ),
};
