import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ComposerQuoteChipsBar } from '../composer/ComposerQuoteChip';

import { SelectionActionToolbarPill } from './SelectionActionToolbar';

function SelectionAndQuoteShowcase() {
  return (
    <div className="flex w-[640px] max-w-full flex-col gap-10 p-6">
      <div className="space-y-3">
        <div className="text-xs font-medium text-muted-foreground">
          SelectionActionToolbar（划词浮动双项胶囊）
        </div>
        <div className="flex flex-wrap items-center gap-4">
          <SelectionActionToolbarPill
            placement="bottom"
            onQuote={fn()}
            onSideQuestion={fn()}
          />
          <SelectionActionToolbarPill
            placement="top"
            onQuote={fn()}
            onSideQuestion={fn()}
          />
        </div>
      </div>

      <div className="space-y-3 pt-28">
        <div className="text-xs font-medium text-muted-foreground">
          ComposerQuoteChipsBar（Composer 顶部引用胶囊 + 悬停全文浮层）
        </div>
        <div className="rounded-xl border border-border bg-card pb-3 shadow-xs">
          <ComposerQuoteChipsBar
            defaultPreviewOpen
            onRemove={fn()}
            quotes={[
              {
                id: 'q1',
                text: '已完成 Wave 1 UAT 13 项修复：Mermaid 真全屏、Shiki 代码块卡片、HTML 默认预览、TurnRail 两段式浮层与划词引用。',
              },
              {
                id: 'q2',
                text: '点击顺便追问（⌘E）后可直接带引用进入右侧 Side Chat 而不污染主对话上下文。',
              },
            ]}
          />
          <div className="px-3 pt-2 text-sm text-muted-foreground">
            请帮我进一步核对这两处的边界条件…
          </div>
        </div>
      </div>
    </div>
  );
}

const meta = {
  title: 'Transcript/SelectionActionToolbar',
  component: SelectionAndQuoteShowcase,
  parameters: { layout: 'padded' },
} satisfies Meta<typeof SelectionAndQuoteShowcase>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};
