import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { UserMessage } from './UserMessage';

import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import type {
  Attachment,
  BrowserElementComment,
} from '@/store/composer-drafts';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const PNG_COMMENT =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
const PNG_MANUAL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';

describe('UserMessage with Antigravity browser comments', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
  });

  it('hides raw protocol text, keeps only manual images above bubble, and opens read-only grouped Popover + Lightbox', async () => {
    const user = userEvent.setup();
    const comments: readonly BrowserElementComment[] = [
      {
        id: 'bcmt_1',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        tagName: 'img',
        cssSelector: 'img.holiday',
        textSnippet: '2026 年季節の祝日',
        comment: 'test comment',
        screenshotDataUrl: PNG_COMMENT,
        createdAt: '2026-12-02T08:00:00.000Z',
      },
      {
        id: 'bcmt_2',
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        tagName: 'div',
        cssSelector: '#head_wrapper > div',
        textSnippet: '',
        comment: '调整间距',
        screenshotDataUrl: PNG_COMMENT,
        createdAt: '2026-12-02T08:01:00.000Z',
      },
    ];
    const manualAttachment: Attachment = {
      id: 'att-manual',
      kind: 'image',
      name: 'screen.png',
      mediaType: 'image/png',
      url: PNG_MANUAL,
      bytes: 68,
    };

    const payload = composeSubmissionWithBrowserComments(
      '请帮我按这两个批注改一下样式',
      [manualAttachment],
      comments,
    );

    renderWithProviders(
      <UserMessage
        text={payload.text}
        images={payload.attachments.map((att) => ({
          kind: 'local' as const,
          url: att.url,
        }))}
        at="18:05"
      />,
    );

    // 1. Zero raw protocol text leaked in bubble body
    const body = screen.getByTestId('user-message-body');
    expect(body).toHaveTextContent('请帮我按这两个批注改一下样式');
    expect(body).not.toHaveTextContent('Comments on artifact URI');
    expect(body).not.toHaveTextContent('>Image:');

    // 2. Only the 1 manual image appears above the bubble (the 2 comment crops are consumed)
    const aboveImages = screen.getByTestId('user-message-images');
    expect(within(aboveImages).getAllByRole('button')).toHaveLength(1);

    // 3. Clicking the manual image opens full-window Lightbox + Electron occlusion guard
    await user.click(within(aboveImages).getByRole('button'));
    expect(screen.getByTestId('image-lightbox-modal')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.keyboard('{Escape}');
    expect(
      screen.queryByTestId('image-lightbox-modal'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 4. Inside bubble top: clickable `2 条网页批注` opens read-only grouped Popover (NO Edit/Delete)
    const trigger = screen.getByTestId('user-message-browser-comments-trigger');
    expect(trigger).toHaveTextContent('2 条网页批注');
    await user.click(trigger);

    const popover = await screen.findByTestId('browser-comments-popover');
    const groups = within(popover).getAllByTestId('browser-comment-site-group');
    expect(groups).toHaveLength(2);
    expect(groups[0]).toHaveTextContent('Google');
    expect(groups[1]).toHaveTextContent('百度一下，你就知道');
    expect(
      within(popover).queryByTestId('browser-comment-edit-btn'),
    ).not.toBeInTheDocument();
    expect(
      within(popover).queryByTestId('browser-comment-delete-btn'),
    ).not.toBeInTheDocument();
    expect(
      within(popover).getAllByTestId('browser-comment-preview-btn'),
    ).toHaveLength(2);
  });
});
