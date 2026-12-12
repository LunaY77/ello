import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import {
  MarkdownRichPreview,
  type MarkdownRichPreviewProps,
} from './MarkdownRichPreview';

import type { SpaceFileViewMode } from '@/store/workbench';

const meta: Meta<typeof MarkdownRichPreview> = {
  title: 'WorkspacePanel/MarkdownRichPreview',
  component: MarkdownRichPreview,
  parameters: { layout: 'fullscreen' },
};

export default meta;
type Story = StoryObj<typeof MarkdownRichPreview>;

const SAMPLE_MARKDOWN = `# RFC-1D 主动铺场式原生体验

## 架构总览

右分屏直接承载 Markdown 富预览、交互式 Mermaid 图表与沙箱 HTML 预览。

\`\`\`mermaid
flowchart LR
  Agent[Agent CLI] --> Bridge[Internal Bridge]
  Bridge --> SSE[RealtimeHub SSE]
  SSE --> Workbench[Bot Spaces v2]
\`\`\`

## 焦点礼仪

- 用户在当前 Bot Space 时自动滑开右分屏；
- 用户在其他 Space 或 Mission Control 时绝不强切抢屏。

### 安全护栏

主浏览器继续严格禁止 \`file:\` 协议，本地 HTML 走隔离沙箱。
`;

const SAMPLE_DIFF = `@@ -1,4 +1,5 @@
 # RFC-1D 主动铺场式原生体验
-旧实现：点击打开旧右栏
+新实现：直驱 Bot Spaces v2 右分屏富预览
+支持 Mermaid 缩放平移与 TOC 大纲`;

function InteractivePreview(
  props: Omit<MarkdownRichPreviewProps, 'viewMode' | 'onViewModeChange'> & {
    initialMode?: SpaceFileViewMode;
  },
) {
  const [mode, setMode] = useState<SpaceFileViewMode>(
    props.initialMode ?? 'preview',
  );
  return (
    <div className="h-[520px] w-full border border-border">
      <MarkdownRichPreview
        {...props}
        viewMode={mode}
        onViewModeChange={setMode}
      />
    </div>
  );
}

export const Default: Story = {
  render: () => (
    <InteractivePreview
      filePath="docs/rfc-1d-stage-setting.md"
      contentOverride={SAMPLE_MARKDOWN}
      diffOverride={SAMPLE_DIFF}
    />
  ),
};

export const DiffMode: Story = {
  render: () => (
    <InteractivePreview
      filePath="docs/rfc-1d-stage-setting.md"
      initialMode="diff"
      contentOverride={SAMPLE_MARKDOWN}
      diffOverride={SAMPLE_DIFF}
    />
  ),
};

export const WorstCaseLongHeading: Story = {
  render: () => (
    <InteractivePreview
      filePath="docs/deeply/nested/path/very-long-specification-document-name-for-overflow-testing.md"
      contentOverride={`# 超长标题压力测试：ExtremelyLongUnbreakableIdentifierWithoutSpacesInMarkdownHeading2026\n\n${SAMPLE_MARKDOWN}`}
      diffOverride={SAMPLE_DIFF}
    />
  ),
};
