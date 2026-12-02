import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BrowserCommentsBar } from './BrowserCommentsBar';

import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import { getPrefsState } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_PNG_DATA_URL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

describe('BrowserCommentsBar', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('light');
  });

  it('renders top comment strip, expands details, removes/clears, and composes submission payload', async () => {
    const user = userEvent.setup();
    const onRemove = vi.fn();
    const onClearAll = vi.fn();
    const comments = [
      {
        id: 'bcmt_1',
        url: 'https://www.baidu.com/',
        pageTitle: '百度',
        tagName: 'input',
        cssSelector: 'input#su',
        textSnippet: '百度一下',
        comment: '按钮圆角放大一点',
        screenshotDataUrl: SAMPLE_PNG_DATA_URL,
        createdAt: '2026-12-02T08:00:00.000Z',
      },
    ];

    renderWithProviders(
      <BrowserCommentsBar
        comments={comments}
        onRemove={onRemove}
        onClearAll={onClearAll}
      />,
    );

    const toggle = screen.getByTestId('composer-browser-comments-toggle');
    expect(toggle).toHaveTextContent('1 条网页批注');
    expect(
      screen.queryByTestId('composer-browser-comments-list'),
    ).not.toBeInTheDocument();

    await user.click(toggle);
    const list = screen.getByTestId('composer-browser-comments-list');
    expect(list).toHaveTextContent('input#su');
    expect(list).toHaveTextContent('www.baidu.com');
    expect(list).toHaveTextContent('按钮圆角放大一点');

    await user.click(screen.getByRole('button', { name: '移除批注' }));
    expect(onRemove).toHaveBeenCalledWith('bcmt_1');

    await user.click(screen.getByTestId('composer-browser-comments-clear'));
    expect(onClearAll).toHaveBeenCalledTimes(1);

    const composed = composeSubmissionWithBrowserComments('', [], comments);
    expect(composed.text).toContain('[Browser Comment 1]');
    expect(composed.text).toContain('input#su');
    expect(composed.text).toContain('按钮圆角放大一点');
    expect(composed.attachments).toHaveLength(1);
    expect(composed.attachments[0]?.kind).toBe('image');
  });
});
