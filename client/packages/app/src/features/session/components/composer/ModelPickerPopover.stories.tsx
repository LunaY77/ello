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
    engine: 'claude',
    model: 'Claude Opus 5.5',
    effort: 'medium',
    fast: false,
    ultracode: false,
    onChange: fn(),
    defaultOpen: true,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[420px] w-[580px] max-w-full items-end p-4">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof ModelPickerPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default（Claude 三列完整态）：含 Favorites、⌘1–⌘9、CLI 升级提示、Fast 与 Ultracode。 */
export const Default: Story = {};

/** Empty（无可用目录模型空态）。 */
export const Empty: Story = {
  args: {
    engine: 'native',
    model: 'Ello Lite',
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
  },
};

/** Error / Unavailable（模型不可用警示 + 一键切换备选模型）。 */
export const ErrorUnavailable: Story = {
  args: {
    engine: 'claude',
    model: 'Claude Fable 5.1',
    effort: 'medium',
    fast: false,
  },
};

/** Overflow / Edge（窄宽度与长模型名称 + Antigravity 4 档动态裁剪）。 */
export const OverflowEdge: Story = {
  args: {
    engine: 'agy',
    model: 'Gemini 4 Hydrogen',
    effort: 'xhigh',
    fast: true,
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
