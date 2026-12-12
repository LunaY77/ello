import type { Meta, StoryObj } from '@storybook/react-vite';

import { ElloVisualCard } from './ElloVisualCard';

const meta: Meta<typeof ElloVisualCard> = {
  title: 'Transcript/ElloVisualCard',
  component: ElloVisualCard,
  parameters: { layout: 'padded' },
};

export default meta;
type Story = StoryObj<typeof ElloVisualCard>;

const SAMPLE_HTML = `<!doctype html>
<html>
  <head>
    <style>
      body { padding: 16px; }
      .grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 12px; }
      .card { border: 1px solid var(--border); border-radius: 8px; padding: 12px; background: var(--background); }
      .label { font-size: 11px; color: var(--muted-foreground); }
      .val { font-size: 20px; font-weight: 600; margin-top: 4px; color: var(--foreground); }
    </style>
  </head>
  <body>
    <div class="grid">
      <div class="card"><div class="label">P50 Latency</div><div class="val">42ms</div></div>
      <div class="card"><div class="label">P99 Latency</div><div class="val">118ms</div></div>
      <div class="card"><div class="label">Cache Hit</div><div class="val">96.4%</div></div>
    </div>
  </body>
</html>`;

export const Default: Story = {
  args: {
    file: 'latency-compare-a3f1.html',
    title: '各方案延迟对比',
    htmlOverride: SAMPLE_HTML,
    hasLocalImagesOverride: false,
    onOpenInRightSplit: () => undefined,
  },
};

export const LocalImagesStrictCsp: Story = {
  args: {
    file: 'visual-diff-screenshot.html',
    title: '本地截图对比（严格本地图片 CSP 模式）',
    htmlOverride: SAMPLE_HTML,
    hasLocalImagesOverride: true,
    onOpenInRightSplit: () => undefined,
  },
};

export const WorstCaseLongTitle: Story = {
  args: {
    file: 'extremely_long_visual_card_filename_with_multi_engine_benchmark_2026.html',
    title:
      '超长标题测试：多引擎并发基准与主动铺场式原生体验对比报告（Light/Dark 自适应）',
    htmlOverride: SAMPLE_HTML,
    onOpenInRightSplit: () => undefined,
  },
};
