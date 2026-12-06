import type { Meta, StoryObj } from '@storybook/react-vite';

import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';

const meta = {
  title: 'UI/Overlays',
  parameters: { layout: 'padded' },
} satisfies Meta;

export default meta;
type Story = StoryObj<typeof meta>;

export const PopoverAndTooltip: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-3">
      <Popover>
        <PopoverTrigger asChild>
          <Button variant="outline" size="sm">
            打开 Popover
          </Button>
        </PopoverTrigger>
        <PopoverContent className="w-60">
          <div className="flex flex-col gap-1.5 text-xs">
            <span className="font-medium text-foreground">原点缩放浮层</span>
            <span className="text-muted-foreground">
              150ms ease-out scale(0.96) -&gt; 1，退出 120ms ease-in。
            </span>
          </div>
        </PopoverContent>
      </Popover>

      <Tooltip>
        <TooltipTrigger asChild>
          <Button variant="ghost" size="sm">
            悬停看 Tooltip
          </Button>
        </TooltipTrigger>
        <TooltipContent>
          <span>命令面板</span>
          <Kbd>⌘K</Kbd>
        </TooltipContent>
      </Tooltip>

      <Tooltip>
        <TooltipTrigger asChild>
          <Button variant="ghost" size="sm">
            相邻图标 instant-open
          </Button>
        </TooltipTrigger>
        <TooltipContent>
          <span>切换侧栏</span>
          <Kbd>⌘B</Kbd>
        </TooltipContent>
      </Tooltip>
    </div>
  ),
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex items-center gap-3">
      <Popover defaultOpen>
        <PopoverTrigger asChild>
          <Button variant="outline" size="sm">
            边界溢出浮层
          </Button>
        </PopoverTrigger>
        <PopoverContent className="max-h-40 w-64 overflow-y-auto">
          <ul className="flex flex-col gap-1 text-xs">
            {Array.from({ length: 8 }, (_, idx) => (
              <li
                key={idx}
                className="truncate rounded-[5px] px-2 py-1 hover:bg-accent"
              >
                超长浮层条目 #{idx + 1} ·
                feat/70-ui-ux-batch1-c01-c04-monochrome-tokens
              </li>
            ))}
          </ul>
        </PopoverContent>
      </Popover>
    </div>
  ),
};
