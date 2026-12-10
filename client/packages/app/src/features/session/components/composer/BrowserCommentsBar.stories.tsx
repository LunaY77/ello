import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import {
  BrowserCommentsBar,
  type BrowserCommentsBarProps,
} from './BrowserCommentsBar';

import type { BrowserElementComment } from '@/store/composer-drafts';

const SAMPLE_THUMB =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAQAAAADCAIAAAA7ljmRAAAAD0lEQVR42mP4z8BQDwAEgAF/QualIQAAAABJRU5ErkJggg==';

const SAMPLE_COMMENTS: readonly BrowserElementComment[] = [
  {
    id: 'bcmt_g1',
    url: 'https://www.google.com/',
    pageTitle: 'Google',
    tagName: 'img',
    cssSelector: 'img.holiday-logo',
    textSnippet: '2026 年季節の祝日',
    comment: 'test comment',
    screenshotDataUrl: SAMPLE_THUMB,
    createdAt: '2026-12-02T08:12:00.000Z',
  },
  {
    id: 'bcmt_g2',
    url: 'https://www.google.com/',
    pageTitle: 'Google',
    tagName: 'svg',
    cssSelector: 'div[aria-label="音声で検索"] > svg',
    textSnippet: '',
    comment: '调整语音搜索图标垂直居中',
    screenshotDataUrl: SAMPLE_THUMB,
    createdAt: '2026-12-02T08:13:00.000Z',
  },
  {
    id: 'bcmt_b1',
    url: 'https://www.baidu.com/',
    pageTitle: '百度一下，你就知道',
    tagName: 'div',
    cssSelector: '#head_wrapper > div > div',
    textSnippet: '',
    comment: '把搜索按钮圆角调大到 8px',
    screenshotDataUrl: SAMPLE_THUMB,
    createdAt: '2026-12-02T08:14:00.000Z',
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
      className={`mt-[420px] max-w-full rounded-xl border border-input bg-card shadow-sm ${widthClass}`}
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

export const MultiSitePopoverOpen: Story = {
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
