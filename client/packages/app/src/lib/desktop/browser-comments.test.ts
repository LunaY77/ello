import { describe, expect, it } from 'vitest';

import {
  composeSubmissionWithBrowserComments,
  groupBrowserCommentsBySite,
  parseAntigravityBrowserComments,
} from './browser-comments';

import type {
  Attachment,
  BrowserElementComment,
} from '@/store/composer-drafts';

const PNG_A =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
const PNG_B =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';

const MANUAL_IMAGE: Attachment = {
  id: 'att-manual-1',
  kind: 'image',
  name: 'full-page.png',
  mediaType: 'image/png',
  url: PNG_B,
  bytes: 68,
};

describe('browser-comments 1:1 Antigravity serialization & round-trip parser', () => {
  it('serializes multi-site comments in exact Antigravity format with comment images first and lossless round-trip', () => {
    const comments: readonly BrowserElementComment[] = [
      {
        id: 'bcmt_1',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        faviconUrl: 'https://www.google.com/favicon.ico',
        tagName: 'img',
        cssSelector: 'img.holiday-logo',
        textSnippet: '2026 年季節の祝日',
        comment: 'test comment',
        screenshotDataUrl: PNG_A,
        createdAt: '2026-12-02T08:00:00.000Z',
      },
      {
        id: 'bcmt_2',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        faviconUrl: 'https://www.google.com/favicon.ico',
        tagName: 'svg',
        cssSelector: 'div[aria-label="音声で検索"] > svg',
        textSnippet: '',
        comment: 'line 1\nwith "quotes"',
        screenshotDataUrl: PNG_A,
        createdAt: '2026-12-02T08:01:00.000Z',
      },
      {
        id: 'bcmt_3',
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        faviconUrl: 'https://www.baidu.com/favicon.ico',
        tagName: 'div',
        cssSelector: '#head_wrapper > div > div',
        textSnippet: '',
        comment: '123',
        screenshotDataUrl: PNG_A,
        createdAt: '2026-12-02T08:02:00.000Z',
      },
    ];

    const composed = composeSubmissionWithBrowserComments(
      '请根据批注修改这两处样式 @dev-lead',
      [MANUAL_IMAGE],
      comments,
    );

    // Comment cropped images occupy 0..2, manual attachment follows at index 3
    expect(composed.attachments).toHaveLength(4);
    expect(composed.attachments[0]?.name).toMatch(/^comment-img-/);
    expect(composed.attachments[1]?.name).toMatch(/^comment-svg-/);
    expect(composed.attachments[2]?.name).toMatch(/^comment-div-/);
    expect(composed.attachments[3]?.id).toBe('att-manual-1');

    // Exact Antigravity wire format (no trailing space when textSnippet is empty)
    expect(composed.text).toContain(
      'Comments on artifact URI: https://www.google.com/ (page title: "Google")',
    );
    expect(composed.text).toContain(
      'Selection:\n>[Element: img.holiday-logo] 2026 年季節の祝日\n>Image: 0\n\nComment: "test comment"',
    );
    expect(composed.text).toContain(
      'Selection:\n>[Element: div[aria-label="音声で検索"] > svg]\n>Image: 1\n\nComment: "line 1\\nwith \\"quotes\\""',
    );
    expect(composed.text).toContain(
      'Comments on artifact URI: https://www.baidu.com/ (page title: "百度一下，你就知道")',
    );
    expect(composed.text).toContain(
      'Selection:\n>[Element: #head_wrapper > div > div]\n>Image: 2\n\nComment: "123"',
    );

    // Deterministic lossless round-trip parsing
    const parsed = parseAntigravityBrowserComments(composed.text);
    expect(parsed.cleanUserText).toBe('请根据批注修改这两处样式 @dev-lead');
    expect(parsed.consumedImageIndices).toEqual([0, 1, 2]);
    expect(parsed.comments).toHaveLength(3);
    expect(parsed.comments[0]).toMatchObject({
      url: 'https://www.google.com/',
      pageTitle: 'Google',
      cssSelector: 'img.holiday-logo',
      textSnippet: '2026 年季節の祝日',
      comment: 'test comment',
      imageIndex: 0,
    });
    expect(parsed.comments[1]).toMatchObject({
      cssSelector: 'div[aria-label="音声で検索"] > svg',
      textSnippet: '',
      comment: 'line 1\nwith "quotes"',
      imageIndex: 1,
    });
    expect(parsed.comments[2]).toMatchObject({
      url: 'https://www.baidu.com/',
      pageTitle: '百度一下，你就知道',
      comment: '123',
      imageIndex: 2,
    });

    // Grouping isolates Google (2) and Baidu (1)
    const groups = groupBrowserCommentsBySite(parsed.comments);
    expect(groups).toHaveLength(2);
    expect(groups[0]?.title).toBe('Google');
    expect(groups[0]?.items).toHaveLength(2);
    expect(groups[1]?.title).toBe('百度一下，你就知道');
    expect(groups[1]?.items).toHaveLength(1);
  });

  it('returns original text untouched when no Antigravity comment blocks exist', () => {
    const plain = 'Hello world, check https://www.google.com please.';
    const parsed = parseAntigravityBrowserComments(plain);
    expect(parsed.comments).toEqual([]);
    expect(parsed.consumedImageIndices).toEqual([]);
    expect(parsed.cleanUserText).toBe(plain);
  });
});
