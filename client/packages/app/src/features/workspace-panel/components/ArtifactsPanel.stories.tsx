import type { Meta, StoryObj } from '@storybook/react-vite';

import { ArtifactsPanel } from './ArtifactsPanel';

const SAMPLE_ARTIFACT_MD = `# Batch 7B 设计与验收清单

## 1. C25 Changes Diff MVP

- 沿用仓库已装 \`diff@9.0.0\`，零新增 npm 包。
- 移除 \`WorkspaceDiffPanel.tsx\` 错仓兜底，未绑定工作目录时呈现安静空态。
- 文件级 \`Discard\` 弹出确认框且默认聚焦 \`Cancel\`。

### 1.1 动态行号槽与横向滚动

\`\`\`ts
const gutterWidthCh = Math.max(3, String(maxLineNo).length);
const superLongHorizontalScrollingVerificationLine = 'verify_that_code_blocks_scroll_horizontally_without_stretching_narrow_320px_right_panel_layout_containers';
\`\`\`

## 2. C26 无框 Items 与 ItemDetail

- 五分组安静行：\`Needs you\`、\`In progress\`、\`Waiting\`、\`Closed\` + \`Automations\`。
- 严格键集游标分页，禁止 \`OFFSET\`。
- 零双轨审批投影：内嵌 \`.security-surface\` 审批卡直走 \`POST /v1/inbox/{id}/resolve\`。

## 3. 验收标准

1. \`make client-check\` 全绿
2. \`make storybook-check\` 全绿
3. \`./scripts/run-smoke.sh\` 全绿
`;

const meta = {
  title: 'Features/WorkspacePanel/ArtifactsPanel',
  component: ArtifactsPanel,
  parameters: { layout: 'centered' },
  args: {
    title: 'ello-batch7-spec.md',
    filePath: 'docs/specs/ello-batch7-spec.md',
    contentOverride: SAMPLE_ARTIFACT_MD,
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-[420px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ArtifactsPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Dark: Story = {
  globals: { theme: 'dark' },
};

export const WorstCaseNarrow320px: Story = {
  args: {
    title: 'very-long-architecture-and-verification-artifact-report-batch7b.md',
    filePath:
      'docs/architecture/2026/q4/very-long-architecture-and-verification-artifact-report-batch7b.md',
    contentOverride: SAMPLE_ARTIFACT_MD,
  },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-[320px] border border-border bg-card">
        <Story />
      </div>
    ),
  ],
};
