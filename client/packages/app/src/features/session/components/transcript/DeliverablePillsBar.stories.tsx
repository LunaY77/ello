import type { Meta, StoryObj } from '@storybook/react-vite';

import { DeliverablePillsBar } from './DeliverablePillsBar';
import type { DeliverableItem } from './deliverables';

const meta: Meta<typeof DeliverablePillsBar> = {
  title: 'Transcript/DeliverablePillsBar',
  component: DeliverablePillsBar,
  parameters: { layout: 'padded' },
};

export default meta;
type Story = StoryObj<typeof DeliverablePillsBar>;

const SAMPLE_ITEMS: DeliverableItem[] = [
  { path: 'prototypes/bot-spaces-v2.html', category: 'html' },
  { path: 'docs/rfc-1d-stage-setting.md', category: 'markdown' },
  { path: 'screenshots/usage-dashboard.png', category: 'image' },
  { path: 'reports/latency-metrics.json', category: 'data' },
];

export const Default: Story = {
  args: {
    items: SAMPLE_ITEMS,
    onOpenDeliverable: () => undefined,
  },
};

export const OverflowFolded: Story = {
  args: {
    items: [
      ...SAMPLE_ITEMS,
      {
        path: 'src/features/workbench/MarkdownRichPreview.tsx',
        category: 'code',
      },
      { path: 'src/features/workbench/HtmlPreviewTab.tsx', category: 'code' },
      { path: 'src/store/workbench.ts', category: 'code' },
    ],
    onOpenDeliverable: () => undefined,
  },
};

export const WorstCaseLongFilenames: Story = {
  args: {
    items: [
      {
        path: 'deep/nested/folder/very-long-interactive-architecture-prototype-comparison-report-2026-v3-final.html',
        category: 'html',
      },
      {
        path: 'docs/超长中文需求规格与多轮验收纪要汇总文档_2026_12_11_终稿.md',
        category: 'markdown',
      },
      {
        path: 'screenshots/high_resolution_electron_dark_mode_verification_capture.png',
        category: 'image',
      },
      {
        path: 'metrics/benchmark_results_10000_iterations_p99_p999.json',
        category: 'data',
      },
      { path: 'src/extra-overflow-file.ts', category: 'code' },
    ],
    onOpenDeliverable: () => undefined,
  },
};
