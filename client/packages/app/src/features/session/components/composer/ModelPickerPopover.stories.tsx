import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';
import { fn } from 'storybook/test';

import {
  ModelPickerPopover,
  type ModelPickerPopoverProps,
} from './ModelPickerPopover';

function StatefulPicker(props: ModelPickerPopoverProps) {
  const [state, setState] = useState({
    model: props.model,
    effort: props.effort,
    fast: props.fast,
  });
  return (
    <ModelPickerPopover
      {...props}
      model={state.model}
      effort={state.effort}
      fast={state.fast}
      onChange={(next) => {
        setState(next);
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
    onChange: fn(),
    defaultOpen: true,
  },
  decorators: [
    (Story) => (
      <div className="flex h-[380px] w-[360px] items-end p-4">{Story()}</div>
    ),
  ],
} satisfies Meta<typeof ModelPickerPopover>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Claude Code Harness：仅展示 Claude 系列模型。 */
export const ClaudeHarness: Story = {};

/** Antigravity Harness + High + Fast 开启态。 */
export const AntigravityFast: Story = {
  args: {
    engine: 'agy',
    model: 'Gemini 4 Hydrogen',
    effort: 'high',
    fast: true,
  },
};

/** Codex Harness：仅展示 Codex 系列模型。 */
export const CodexHarness: Story = {
  args: {
    engine: 'codex',
    model: 'GPT-5.5 Codex',
    effort: 'xhigh',
    fast: false,
  },
};

/** Ello 内置 Harness。 */
export const NativeHarness: Story = {
  args: {
    engine: 'native',
    model: 'Ello Lite',
    effort: 'default',
    fast: false,
  },
};
