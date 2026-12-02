import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import {
  BrowserCommentsBar,
  type BrowserCommentsBarProps,
} from './BrowserCommentsBar';

import type { BrowserElementComment } from '@/store/ui';

const SAMPLE_THUMB =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAQAAAADCAIAAAA7ljmRAAAAD0lEQVR42mP4z8BQDwAEgAF/QualIQAAAABJRU5ErkJggg==';

const SAMPLE_COMMENTS: readonly BrowserElementComment[] = [
  {
    id: 'bcmt_01',
    url: 'https://www.baidu.com/',
    pageTitle: '百度一下，你就知道',
    tagName: 'input',
    cssSelector: 'input#su',
    textSnippet: '百度一下',
    comment: '把主按钮的圆角从 4px 调整到 8px，并略微增加左右内边距。',
    screenshotDataUrl: SAMPLE_THUMB,
    createdAt: '2026-12-02T08:12:00.000Z',
  },
  {
    id: 'bcmt_02',
    url: 'http://localhost:5173/settings',
    pageTitle: 'Settings',
    tagName: 'button',
    cssSelector: 'header > nav > button.primary-action',
    textSnippet: 'Save',
    comment: '窄屏下这个按钮文字被换行截断了，请改为单行省略。',
    screenshotDataUrl: SAMPLE_THUMB,
    createdAt: '2026-12-02T08:13:00.000Z',
  },
];

function BrowserCommentsBarHost({
  comments: initialComments,
  defaultExpanded,
  widthClass = 'w-[460px]',
}: Omit<BrowserCommentsBarProps, 'onRemove' | 'onClearAll'> & {
  widthClass?: string;
}) {
  const [items, setItems] =
    useState<readonly BrowserElementComment[]>(initialComments);

  return (
    <div
      className={`max-w-full rounded-xl border border-input bg-card shadow-sm ${widthClass}`}
    >
      <BrowserCommentsBar
        comments={items}
        defaultExpanded={defaultExpanded}
        onRemove={(id) => {
          setItems((prev) => prev.filter((item) => item.id !== id));
        }}
        onClearAll={() => {
          setItems([]);
        }}
      />
      <div className="px-3 py-3 text-xs text-muted-foreground">
        Ask anything, @ to mention, / for workflows
      </div>
    </div>
  );
}

const meta: Meta<typeof BrowserCommentsBarHost> = {
  title: 'Features/Session/BrowserCommentsBar',
  component: BrowserCommentsBarHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof BrowserCommentsBarHost>;

export const CollapsedSingle: Story = {
  args: {
    comments: SAMPLE_COMMENTS.slice(0, 1),
    defaultExpanded: false,
  },
};

export const ExpandedMultiple: Story = {
  args: {
    comments: SAMPLE_COMMENTS,
    defaultExpanded: true,
  },
};

export const NarrowOverflow: Story = {
  args: {
    comments: SAMPLE_COMMENTS,
    defaultExpanded: true,
    widthClass: 'w-[320px]',
  },
};
