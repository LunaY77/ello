import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';
import { fn } from 'storybook/test';

import {
  ModelPickerPopover,
  type ModelPickerPopoverProps,
} from './ModelPickerPopover';

import type { ReasoningEffort } from '@/lib/api';
import {
  buildHarnessCapabilityCatalog,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import { createDefaultHarnesses } from '@/testing/fake-seed';

const SAMPLE_HARNESS_CATALOG = buildHarnessCapabilityCatalog(
  createDefaultHarnesses('2026-12-02T08:00:00.000Z'),
);

const LONG_CLAUDE_MODELS: readonly ModelCapabilitySchema[] = Array.from(
  { length: 32 },
  (_, idx) => ({
    id: `claude-pool-model-${idx + 1}`,
    name:
      idx === 0
        ? 'claude-opus-5-5 (zero-cat)'
        : idx === 1
          ? 'claude-sonnet-5-5 (zero-cat)'
          : idx === 2
            ? 'deepseek-v4.1-flash (fastai-d...)'
            : `claude-route-${String(idx + 1).padStart(2, '0')} (pool-${idx % 4})`,
    harness: 'claude',
    routingGroup: `pool-${idx % 4}`,
    contextWindow: 1_000_000,
    effort_levels: ['low', 'medium', 'high'],
    fast: true,
    ultracode: false,
    available: true,
  }),
);

function StatefulPicker(props: ModelPickerPopoverProps) {
  const [state, setState] = useState({
    engine: props.engine,
    model: props.model,
    effort: props.effort,
    fast: props.fast,
    ultracode: props.ultracode ?? false,
  });
  const [effortByModel, setEffortByModel] = useState<
    Record<string, ReasoningEffort>
  >(() => ({ ...(props.effortByModel ?? {}) }));

  return (
    <ModelPickerPopover
      {...props}
      engine={state.engine}
      model={state.model}
      effort={state.effort}
      fast={state.fast}
      ultracode={state.ultracode}
      effortByModel={effortByModel}
      onChange={(next) => {
        const prevModel = state.model;
        const prevEffort = state.effort;
        setEffortByModel((prev) => ({
          ...prev,
          [prevModel]: prevEffort,
          [next.model]: next.effort,
        }));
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
    catalog: SAMPLE_HARNESS_CATALOG,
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

/** ClaudeWithFlags（Claude 多模型独立思考强度 + 悬浮非当前模型 Sonnet 展示自身已勾选档位）。 */
export const ClaudeWithFlags: Story = {
  args: {
    engine: 'claude',
    model: 'Claude Opus 5.5',
    effort: 'xhigh',
    fast: true,
    ultracode: false,
    effortByModel: {
      'claude-opus-5-5': 'xhigh',
      'claude-sonnet-5-5': 'high',
      'claude-haiku-5-5': 'low',
    },
    defaultFlyoutModel: 'claude-sonnet-5-5',
  },
};

/** Empty（当前 Harness 无可用模型空态）。 */
export const Empty: Story = {
  args: {
    engine: 'native',
    model: 'Ello Lite',
    effort: 'medium',
    defaultFlyoutModel: undefined,
    catalog: {
      ...SAMPLE_HARNESS_CATALOG,
      native: {
        ...SAMPLE_HARNESS_CATALOG.native,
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
      ...SAMPLE_HARNESS_CATALOG,
      agy: {
        ...SAMPLE_HARNESS_CATALOG.agy,
        models: [
          ...SAMPLE_HARNESS_CATALOG.agy.models,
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

/** LongModelList（32 个 Claude Code 模型长列表：主列表限高内滚动，右侧思考强度浮层动态对齐顶部悬浮行）。 */
export const LongModelList: Story = {
  args: {
    engine: 'claude',
    model: 'claude-pool-model-3',
    effort: 'medium',
    fast: false,
    defaultOpen: true,
    defaultFlyoutModel: 'claude-pool-model-3',
    catalog: {
      ...SAMPLE_HARNESS_CATALOG,
      claude: {
        ...SAMPLE_HARNESS_CATALOG.claude,
        models: [...LONG_CLAUDE_MODELS],
      },
    },
  },
  decorators: [
    (Story) => (
      <div className="flex h-[520px] w-[540px] max-w-full items-end p-4">
        {Story()}
      </div>
    ),
  ],
};

/** ManyModelsNarrowFallback（C16 20+ 模型含顶部轻搜 + 320px 窄容器防溢出降级态）。 */
export const ManyModelsNarrowFallback: Story = {
  args: {
    engine: 'claude',
    model: 'claude-pool-model-1',
    effort: 'high',
    fast: true,
    defaultOpen: true,
    catalog: {
      ...SAMPLE_HARNESS_CATALOG,
      claude: {
        ...SAMPLE_HARNESS_CATALOG.claude,
        models: [...LONG_CLAUDE_MODELS],
      },
    },
  },
  decorators: [
    (Story) => (
      <div className="flex h-[480px] w-[320px] max-w-full items-end p-2">
        {Story()}
      </div>
    ),
  ],
};
