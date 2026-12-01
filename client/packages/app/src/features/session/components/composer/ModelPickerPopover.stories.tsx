import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';
import { fn } from 'storybook/test';

import {
  ModelPickerPopover,
  type ModelPickerPopoverProps,
} from './ModelPickerPopover';

import { DEFAULT_HARNESS_CAPABILITIES } from '@/lib/composer';

function StatefulPicker(props: ModelPickerPopoverProps) {
  const [state, setState] = useState({
    engine: props.engine,
    model: props.model,
    effort: props.effort,
    fast: props.fast,
    ultracode: props.ultracode ?? false,
  });
  return (
    <ModelPickerPopover
      {...props}
      engine={state.engine}
      model={state.model}
      effort={state.effort}
      fast={state.fast}
      ultracode={state.ultracode}
      onChange={(next) => {
        setState((prev) => ({
          engine: next.engine ?? prev.engine,
          model: next.model,
          effort: next.effort,
          fast: next.fast,
          ultracode: next.ultracode ?? false,
        }));
        props.onChange(next);
      }}
    />
  );
}

const meta = {
  title: 'Session/ModelPickerPopover',
  component: ModelPickerPopover,
  render: (args) => <StatefulPicker {...args} />,
  args: {
    engine: 'agy',
    model: 'Gemini 4 Hydrogen',
    effort: 'xhigh',
    fast: false,
    ultracode: false,
    onChange: fn(),
    defaultOpen: true,
    defaultFlyoutModel: 'gemini-4-hydrogen',
  },
  decorators: [
    (Story) => (
      <div className="flex h-[360px] w-[540px] max-w-full items-end p-4">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof ModelPickerPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default（Antigravity 单列极简态 + 右侧悬浮 Thinking effort 展开）：无 Harness 切换、无 Usage/Upgrade/New。 */
export const Default: Story = {};

/** ClaudeWithFlags（Claude 模型 + 右侧思考强度与 Fast / Ultracode 开关）。 */
export const ClaudeWithFlags: Story = {
  args: {
    engine: 'claude',
    model: 'Claude Opus 5.5',
    effort: 'medium',
    fast: true,
    ultracode: false,
    defaultFlyoutModel: 'claude-opus-5-5',
  },
};

/** Empty（当前 Harness 无可用模型空态）。 */
export const Empty: Story = {
  args: {
    engine: 'native',
    model: 'Ello Lite',
    effort: 'default',
    defaultFlyoutModel: undefined,
    catalog: {
      ...DEFAULT_HARNESS_CAPABILITIES,
      native: {
        ...DEFAULT_HARNESS_CAPABILITIES.native,
        models: [],
      },
    },
  },
};

/** Loading / Disabled（探测或切换中禁用态）。 */
export const LoadingDisabled: Story = {
  args: {
    engine: 'agy',
    model: 'Gemini 4 Hydrogen',
    effort: 'high',
    fast: true,
    disabled: true,
    defaultOpen: false,
    defaultFlyoutModel: undefined,
  },
};

/** Error / Unavailable（不可用模型在右侧浮层展示说明与一键切换备选按钮）。 */
export const ErrorUnavailable: Story = {
  args: {
    engine: 'claude',
    model: 'Claude Fable 5.1',
    effort: 'medium',
    fast: false,
    defaultFlyoutModel: 'claude-fable-5-1',
  },
};

/** Overflow / Edge（长模型名截断 + 右侧 4 档思考强度浮层不溢出）。 */
export const OverflowEdge: Story = {
  args: {
    engine: 'agy',
    model: 'Gemini 4 Experimental Enterprise Multi-Region Routing Preview',
    effort: 'xhigh',
    fast: true,
    defaultFlyoutModel: 'gemini-enterprise-ultra-long-route',
    catalog: {
      ...DEFAULT_HARNESS_CAPABILITIES,
      agy: {
        ...DEFAULT_HARNESS_CAPABILITIES.agy,
        models: [
          ...DEFAULT_HARNESS_CAPABILITIES.agy.models,
          {
            id: 'gemini-enterprise-ultra-long-route',
            name: 'Gemini 4 Experimental Enterprise Multi-Region Routing Preview',
            harness: 'agy',
            routingGroup: 'enterprise-multi-region-fallback-cluster · 2M',
            contextWindow: 2_000_000,
            effort_levels: ['low', 'medium', 'high', 'xhigh'],
            fast: true,
            ultracode: false,
            available: true,
            fallback_model: 'Gemini 4 Hydrogen',
          },
        ],
      },
    },
  },
};
