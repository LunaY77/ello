import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  parseUserMessageTokens,
  type UserMessageSegment,
} from './user-message-tokens';
import { UserMessage } from './UserMessage';

import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import type {
  Attachment,
  BrowserElementComment,
} from '@/store/composer-drafts';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
} from '@/store/workbench';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('parseUserMessageTokens', () => {
  it('parses @bot, @file, /cmd, /skill:name, $skill, and #chat tokens with exact raw text preserved', () => {
    const input =
      '请 @coder 和 @dev-lead 用 $code-review 与 /skill:frontend-design 检查 @src/app.tsx，运行 /compact 并关联 #design-review 与 #权限审查。';
    const segments = parseUserMessageTokens(input);
    const tokens = segments.filter((seg) => seg.type !== 'text');

    expect(tokens).toEqual([
      { type: 'bot_mention', bot_id: 'coder', name: 'coder', raw: '@coder' },
      {
        type: 'bot_mention',
        bot_id: 'dev-lead',
        name: 'dev-lead',
        raw: '@dev-lead',
      },
      {
        type: 'skill_ref',
        skill_id: 'code-review',
        name: 'code-review',
        raw: '$code-review',
      },
      {
        type: 'skill_ref',
        skill_id: 'frontend-design',
        name: 'frontend-design',
        raw: '/skill:frontend-design',
      },
      {
        type: 'file_mention',
        path: 'src/app.tsx',
        label: 'app.tsx',
        raw: '@src/app.tsx',
      },
      { type: 'slash_command', command: '/compact', raw: '/compact' },
      {
        type: 'chat_mention',
        session_id: 'design-review',
        title: 'design-review',
        raw: '#design-review',
      },
      {
        type: 'chat_mention',
        session_id: '权限审查',
        title: '权限审查',
        raw: '#权限审查',
      },
    ]);

    const reconstructed = segments
      .map((seg) => (seg.type === 'text' ? seg.text : (seg.raw ?? '')))
      .join('');
    expect(reconstructed).toBe(input);
  });

  it('never misparses emails, URLs, currency amounts, plain slashes, POSIX paths, Markdown headings, hex colors, or issue numbers', () => {
    const input = [
      '联系 alice@example.com 或打开 https://example.com/a/b?x=1',
      '预算 $100 和 $9.99，环境变量 $HOME 与 $API_KEY，路径 foo/bar 与 /usr/local/bin',
      '# Markdown 一级标题',
      '## 二级标题',
      '颜色 #fff #ffffff #1a2b3c 和编号 PR #41 Issue #30',
    ].join('\n');

    const segments = parseUserMessageTokens(input);
    expect(segments).toEqual([{ type: 'text', text: input }]);
  });

  it('does not hijack @<botName>/file or @<botName>.ext as bot_mention when knownBots share prefixes', () => {
    const knownBots = [
      { id: 'b_arch', name: '架构师' },
      { id: 'b_src', name: 'src' },
      { id: 'b_app', name: 'app' },
    ];
    const input =
      '请 @架构师 看 @架构师/spec.md、@src/index.ts 和 @app.tsx，完成后通知 @app.';
    const tokens = parseUserMessageTokens(input, { knownBots }).filter(
      (seg) => seg.type !== 'text',
    );
    expect(tokens).toEqual([
      { type: 'bot_mention', bot_id: 'b_arch', name: '架构师', raw: '@架构师' },
      {
        type: 'file_mention',
        path: '架构师/spec.md',
        label: 'spec.md',
        raw: '@架构师/spec.md',
      },
      {
        type: 'file_mention',
        path: 'src/index.ts',
        label: 'index.ts',
        raw: '@src/index.ts',
      },
      {
        type: 'file_mention',
        path: 'app.tsx',
        label: 'app.tsx',
        raw: '@app.tsx',
      },
      { type: 'bot_mention', bot_id: 'b_app', name: 'app', raw: '@app' },
    ]);
  });
});

describe('UserMessage inline atomic chips', () => {
  it('renders leading-symbol-free atomic chips with full file path tooltip and preserves raw canonical text on copy', async () => {
    const rawText =
      '请 @coder 用 $code-review 和 /skill:tdd-guide 审查 @client/packages/app/src/app.tsx，执行 /compact 并关联 #chat。勿改 alice@example.com、https://example.com/a/b、$100、#ffffff。';
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, 'writeText');
    const { container } = renderWithProviders(
      <UserMessage text={rawText} at="2026-12-02T09:30:00.000Z" />,
    );

    const chips = container.querySelectorAll<HTMLElement>(
      '[data-transcript-token="true"]',
    );
    expect(chips).toHaveLength(6);

    const chipSummary = Array.from(chips).map((el) => ({
      kind: el.dataset.tokenKind,
      text: el.textContent,
      title: el.getAttribute('title'),
    }));
    expect(chipSummary).toEqual([
      { kind: 'bot_mention', text: 'coder', title: 'coder' },
      { kind: 'skill_ref', text: 'code-review', title: '$code-review' },
      { kind: 'skill_ref', text: 'tdd-guide', title: '/skill:tdd-guide' },
      {
        kind: 'file_mention',
        text: 'app.tsx',
        title: 'client/packages/app/src/app.tsx',
      },
      { kind: 'slash_command', text: 'compact', title: '/compact' },
      { kind: 'chat_mention', text: 'chat', title: '#chat' },
    ]);

    // Every rendered chip label strictly omits leading @ / $ # symbols
    for (const chip of chipSummary) {
      expect(chip.text).not.toMatch(/^[@/$#]/);
    }

    // False-positive counterexamples remain plain text
    expect(container).toHaveTextContent('alice@example.com');
    expect(container).toHaveTextContent('https://example.com/a/b');
    expect(container).toHaveTextContent('$100');
    expect(container).toHaveTextContent('#ffffff');

    // Copy action copies exact canonical raw text with symbols intact for lossless paste back into Composer
    await user.click(screen.getByRole('button', { name: '复制消息' }));
    expect(writeText).toHaveBeenCalledWith(rawText);

    // Clicking a file chip in UserMessage opens the split CodeBrowser tab
    resetWorkbenchState();
    getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead);
    const fileChip = chips[3];
    if (!fileChip) throw new Error('expected file chip');
    await user.click(fileChip);
    expect(
      selectFocusedGroupAndTab(
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)],
      )?.tab?.id,
    ).toBe('file:client/packages/app/src/app.tsx');
  });

  it('supports pre-parsed structured segments directly and preserves 12-line collapse behavior', async () => {
    const user = userEvent.setup();
    const structured: UserMessageSegment[] = [
      { type: 'text', text: '交接给 ' },
      { type: 'bot_mention', bot_id: 'dev-lead', name: '@dev-lead' },
      { type: 'text', text: ' 处理 ' },
      {
        type: 'file_mention',
        path: 'packages/core/auth.ts',
        label: '@auth.ts',
      },
    ];
    const { container, unmount } = renderWithProviders(
      <UserMessage
        text="交接给 @dev-lead 处理 @packages/core/auth.ts"
        segments={structured}
      />,
    );

    const chips = container.querySelectorAll<HTMLElement>(
      '[data-transcript-token="true"]',
    );
    expect(chips).toHaveLength(2);
    expect(chips[0]?.textContent).toBe('dev-lead');
    expect(chips[1]?.textContent).toBe('auth.ts');
    expect(chips[1]?.getAttribute('title')).toBe('packages/core/auth.ts');
    unmount();

    const longText = [
      '请 @coder 用 $code-review 审查 @src/app.tsx',
      ...Array.from({ length: 14 }, (_, i) => `Line ${i + 2}`),
    ].join('\n');
    renderWithProviders(<UserMessage text={longText} />);
    const expandBtn = screen.getByRole('button', { name: '展开全部' });
    expect(expandBtn).toBeVisible();
    await user.click(expandBtn);
    expect(screen.getByRole('button', { name: '收起' })).toBeVisible();
  });

  it('hides raw browser-comment protocol text, keeps manual images above bubble, and opens read-only grouped Popover + Lightbox', async () => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    const user = userEvent.setup();
    const pngComment =
      'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
    const pngManual =
      'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
    const comments: readonly BrowserElementComment[] = [
      {
        id: 'bcmt_1',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        tagName: 'img',
        cssSelector: 'img.holiday',
        textSnippet: '2026 年季節の祝日',
        comment: 'test comment',
        screenshotDataUrl: pngComment,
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
        screenshotDataUrl: pngComment,
        createdAt: '2026-12-02T08:01:00.000Z',
      },
    ];
    const manualAttachment: Attachment = {
      id: 'att-manual',
      kind: 'image',
      name: 'screen.png',
      mediaType: 'image/png',
      url: pngManual,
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

    const body = screen.getByTestId('user-message-body');
    expect(body).toHaveTextContent('请帮我按这两个批注改一下样式');
    expect(body).not.toHaveTextContent('Comments on artifact URI');
    expect(body).not.toHaveTextContent('>Image:');

    const aboveImages = screen.getByTestId('user-message-images');
    expect(within(aboveImages).getAllByRole('button')).toHaveLength(1);

    await user.click(within(aboveImages).getByRole('button'));
    expect(screen.getByTestId('image-lightbox-modal')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.keyboard('{Escape}');
    expect(
      screen.queryByTestId('image-lightbox-modal'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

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

  it('C17: renders image_ref chips, non-native rewind fallback, running disabled rewind, and 3-level branch capsule', async () => {
    const user = userEvent.setup();
    const onSelectBranch = vi.fn();
    const onEditAndFork = vi.fn();
    const onRewind = vi.fn();

    const { unmount } = renderWithProviders(
      <UserMessage
        text="查看参考图"
        segments={[
          { type: 'text', text: '查看 ' },
          { type: 'image_ref', attachment_id: 'att-1', index: 1 },
          { type: 'text', text: ' 与 ' },
          { type: 'image_ref', attachment_id: 'att-2', missing: true },
        ]}
        nativeRewindSupported={false}
        onRewind={onRewind}
        onEditAndFork={onEditAndFork}
        onSelectBranch={onSelectBranch}
        branchGroup={{
          forked_at_node_id: 'nd_1',
          current_index: 1,
          total: 3,
          branches: [
            {
              session_id: 's-root',
              title: 'Root',
              is_current: false,
              latest_seq: 1,
              created_at: '2026-12-06T08:00:00.000Z',
              updated_at: '2026-12-06T08:00:00.000Z',
            },
            {
              session_id: 's-b',
              title: 'Branch B',
              is_current: true,
              latest_seq: 2,
              created_at: '2026-12-06T08:01:00.000Z',
              updated_at: '2026-12-06T08:01:00.000Z',
            },
            {
              session_id: 's-c',
              title: 'Branch C',
              is_current: false,
              latest_seq: 3,
              created_at: '2026-12-06T08:02:00.000Z',
              updated_at: '2026-12-06T08:02:00.000Z',
            },
          ],
        }}
      />,
    );

    expect(screen.getByText('Image #1')).toBeInTheDocument();
    expect(
      screen.getByText('Image (missing) · Attach again'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('user-message-rewind-btn')).toBeNull();
    await user.click(screen.getByTestId('user-message-edit-fork-btn'));
    expect(onEditAndFork).toHaveBeenCalledTimes(1);

    const capsule = screen.getByTestId('branch-switcher-capsule');
    expect(capsule).toHaveTextContent('2 / 3');
    await user.click(screen.getByTestId('branch-switcher-prev'));
    expect(onSelectBranch).toHaveBeenCalledWith('s-root');
    await user.click(screen.getByTestId('branch-switcher-next'));
    expect(onSelectBranch).toHaveBeenCalledWith('s-c');

    unmount();
    renderWithProviders(
      <UserMessage
        text="运行中消息"
        nativeRewindSupported={true}
        running={true}
        onRewind={onRewind}
        onEditAndFork={onEditAndFork}
      />,
    );
    expect(screen.getByTestId('user-message-rewind-btn')).toBeDisabled();
  });

  it('shrinks short bubble with w-fit, keeps footer as sibling, and renders Markdown in body and quoted excerpt', () => {
    const { container } = renderWithProviders(
      <UserMessage text="hi" at="2026-12-11T10:00:00.000Z" />,
    );
    const bubble = container.querySelector('[data-slot="user-message-bubble"]');
    const footer = screen.getByTestId('user-message-footer-row');
    expect(bubble?.className).toContain('w-fit');
    expect(bubble?.contains(footer)).toBe(false);

    const mdMessage = [
      '> **Verifying** `foo.ts` quote',
      '',
      '请确认 **加粗重点** 与 `inline_code` 的渲染：',
      '- 第一项',
      '- 第二项',
    ].join('\n');
    renderWithProviders(
      <UserMessage text={mdMessage} at="2026-12-11T10:01:00.000Z" />,
    );
    const quoteBlock = screen.getByTestId('user-message-quote-block');
    expect(quoteBlock.querySelector('strong')?.textContent).toBe('Verifying');
    expect(quoteBlock.querySelector('code')?.textContent).toBe('foo.ts');
    expect(quoteBlock.textContent).not.toContain('**');
    expect(screen.getByText('加粗重点').tagName).toBe('STRONG');
    expect(screen.getByText('inline_code').tagName).toBe('CODE');
  });
});
