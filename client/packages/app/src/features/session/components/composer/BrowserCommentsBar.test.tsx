import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BrowserCommentsBar } from './BrowserCommentsBar';

import type { BrowserElementComment } from '@/store/composer-drafts';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_PNG_DATA_URL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

const MULTI_SITE_COMMENTS: readonly BrowserElementComment[] = [
  {
    id: 'bcmt_g1',
    url: 'https://www.google.com/',
    pageTitle: 'Google',
    faviconUrl: 'https://www.google.com/favicon.ico',
    tagName: 'img',
    cssSelector: 'img.logo',
    textSnippet: '2026 年季節の祝日',
    comment: 'test comment',
    screenshotDataUrl: SAMPLE_PNG_DATA_URL,
    createdAt: '2026-12-02T08:00:00.000Z',
  },
  {
    id: 'bcmt_g2',
    url: 'https://www.google.com/',
    pageTitle: 'Google',
    faviconUrl: 'https://www.google.com/favicon.ico',
    tagName: 'svg',
    cssSelector: 'div[aria-label="音声で検索"] > svg',
    textSnippet: '',
    comment: 'mic alignment',
    screenshotDataUrl: SAMPLE_PNG_DATA_URL,
    createdAt: '2026-12-02T08:01:00.000Z',
  },
  {
    id: 'bcmt_b1',
    url: 'https://www.baidu.com/',
    pageTitle: '百度一下，你就知道',
    faviconUrl: 'https://www.baidu.com/favicon.ico',
    tagName: 'div',
    cssSelector: '#head_wrapper > div > div',
    textSnippet: '',
    comment: '123',
    screenshotDataUrl: SAMPLE_PNG_DATA_URL,
    createdAt: '2026-12-02T08:02:00.000Z',
  },
];

describe('BrowserCommentsBar (Antigravity grouped Popover + Lightbox)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
  });

  it('groups comments by website with count badges, jumps on site click, supports hover Edit/Delete, and opens Lightbox with occlusion guard', async () => {
    const user = userEvent.setup();
    const onRemove = vi.fn();
    const onClearAll = vi.fn();
    const onJumpToSite = vi.fn();
    const onEditComment = vi.fn();

    renderWithProviders(
      <BrowserCommentsBar
        comments={MULTI_SITE_COMMENTS}
        onRemove={onRemove}
        onClearAll={onClearAll}
        onJumpToSite={onJumpToSite}
        onEditComment={onEditComment}
      />,
    );

    const toggle = screen.getByTestId('composer-browser-comments-toggle');
    expect(toggle).toHaveTextContent('3 条网页批注');
    expect(
      screen.queryByTestId('browser-comments-popover'),
    ).not.toBeInTheDocument();

    // Open upward Popover
    await user.click(toggle);
    const popover = await screen.findByTestId('browser-comments-popover');
    const groups = within(popover).getAllByTestId('browser-comment-site-group');
    expect(groups).toHaveLength(2);
    const [googleGroup, baiduGroup] = groups;
    if (!googleGroup || !baiduGroup) throw new Error('Expected 2 site groups');

    // Group 1: Google (count 2)
    expect(googleGroup).toHaveTextContent('Google');
    expect(
      within(googleGroup).getByTestId('browser-comment-site-count'),
    ).toHaveTextContent('2');
    expect(googleGroup).toHaveTextContent('2026 年季節の祝日');
    expect(googleGroup).toHaveTextContent('div[aria-label="音声で検索"] > svg');

    // Group 2: Baidu (count 1)
    expect(baiduGroup).toHaveTextContent('百度一下，你就知道');
    expect(
      within(baiduGroup).getByTestId('browser-comment-site-count'),
    ).toHaveTextContent('1');
    expect(baiduGroup).toHaveTextContent('#head_wrapper > div > div');

    // Click element preview thumbnail -> opens Lightbox & increments nativeBrowserOccludedCount
    const previewBtns = within(googleGroup).getAllByTestId(
      'browser-comment-preview-btn',
    );
    const firstPreview = previewBtns[0];
    if (!firstPreview) throw new Error('Expected preview button');
    await user.click(firstPreview);
    expect(screen.getByTestId('image-lightbox-modal')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('image-lightbox-close'));
    expect(
      screen.queryByTestId('image-lightbox-modal'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Click Delete icon button on first card
    const deleteBtns = within(googleGroup).getAllByTestId(
      'browser-comment-delete-btn',
    );
    const firstDelete = deleteBtns[0];
    if (!firstDelete) throw new Error('Expected delete button');
    await user.click(firstDelete);
    expect(onRemove).toHaveBeenCalledWith('bcmt_g1');

    // Click Edit icon button on first card
    const editBtns = within(googleGroup).getAllByTestId(
      'browser-comment-edit-btn',
    );
    const firstEdit = editBtns[0];
    if (!firstEdit) throw new Error('Expected edit button');
    await user.click(firstEdit);
    expect(onEditComment).toHaveBeenCalledWith(MULTI_SITE_COMMENTS[0]);

    // Reopen and click Baidu site header -> jumps to Baidu URL
    await user.click(toggle);
    const refreshedGroups = screen.getAllByTestId('browser-comment-site-group');
    const secondRefreshed = refreshedGroups[1];
    if (!secondRefreshed) throw new Error('Expected Baidu group');
    await user.click(
      within(secondRefreshed).getByTestId('browser-comment-site-jump'),
    );
    expect(onJumpToSite).toHaveBeenCalledWith('https://www.baidu.com/');
  });
});
