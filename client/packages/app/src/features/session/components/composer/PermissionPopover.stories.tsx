import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';
import { fn } from 'storybook/test';

import {
  PermissionPopover,
  type PermissionPopoverProps,
} from './PermissionPopover';

function StatefulPermissionPopover(props: PermissionPopoverProps) {
  const [value, setValue] = useState(props.value);
  return (
    <PermissionPopover
      {...props}
      value={value}
      onChange={(next) => {
        setValue(next);
        props.onChange(next);
      }}
    />
  );
}

const meta = {
  title: 'Session/PermissionPopover',
  component: PermissionPopover,
  render: (args) => <StatefulPermissionPopover {...args} />,
  args: {
    value: 'accept_edits',
    supportsSmartAuto: true,
    onChange: fn(),
    defaultOpen: true,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[260px] w-[320px] max-w-full items-end justify-end p-4">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof PermissionPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default（标准展开态）：展示 Orca 风格四级权限竖向弹窗与左侧激活圆点。 */
export const Default: Story = {};

/** FullAccessCaution（完全放行警示态）：触发图标、激活圆点与选项均呈语义琥珀警示色。 */
export const FullAccessCaution: Story = {
  args: {
    value: 'full_access',
  },
};

/** UnsupportedSmartAuto（引擎不支持智能代审）：在 Approve for me 下方清晰提示自动回退策略。 */
export const UnsupportedSmartAuto: Story = {
  args: {
    value: 'smart_auto',
    supportsSmartAuto: false,
  },
};

/** Loading / Disabled（禁用态）：未展开且触发按钮不可交互。 */
export const LoadingDisabled: Story = {
  args: {
    value: 'ask',
    disabled: true,
    defaultOpen: false,
  },
};

/** Overflow / Narrow（窄视口右对齐边界态）：验证弹窗贴边不溢出且文本无裁切。 */
export const OverflowEdge: Story = {
  args: {
    value: 'full_access',
    supportsSmartAuto: false,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[260px] w-[240px] max-w-full items-end justify-end p-2">
        {Story()}
      </div>
    ),
  ],
};
