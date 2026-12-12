import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { describe, expect, it, vi } from 'vitest';

import {
  parseUserMessageTokens,
  type UserMessageSegment,
} from './user-message-tokens';
import { UserMessage } from './UserMessage';

import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchState } from '@/store/workbench';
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

    // Clicking a file chip in UserMessage opens the right workspace panel CodeBrowser tab
    getPrefsActions().setRightPanelOpen(false);
    const fileChip = chips[3];
    if (!fileChip) throw new Error('expected file chip');
    await user.click(fileChip);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe(
      'file:client/packages/app/src/app.tsx',
    );

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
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
});
