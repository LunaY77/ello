import { describe, expect, it } from 'vitest';

import { parseUserMessageTokens } from './user-message-tokens';

describe('parseUserMessageTokens (backtick AST exemption)', () => {
  it('never splits #chat, @file, @bot, /cmd, or $skill tokens inside inline backtick code spans', () => {
    const raw =
      '点击 `#toggle-btn` 检查 `@src/app.tsx`、`@developer`、`/compact` 和 `$pdf`';
    const tokens = parseUserMessageTokens(raw);
    expect(tokens).toEqual([{ type: 'text', text: raw }]);
  });

  it('never splits tokens inside multi-line fenced code blocks (backticks and tildes)', () => {
    const raw = [
      '请参考代码：',
      '```css',
      '#toggle-btn { color: red; }',
      '/* @developer /compact $pdf @src/app.tsx */',
      '```',
      '~~~ts',
      'const sel = "#menu-root";',
      '~~~',
    ].join('\n');
    const tokens = parseUserMessageTokens(raw);
    expect(tokens).toEqual([{ type: 'text', text: raw }]);
  });

  it('still parses real chips outside backticks in mixed messages', () => {
    const tokens = parseUserMessageTokens(
      '点击 `#toggle-btn` 后查看 @src/app.tsx 并通知 @developer 和 #sess_42',
    );
    expect(tokens).toEqual([
      { type: 'text', text: '点击 `#toggle-btn` 后查看 ' },
      {
        type: 'file_mention',
        path: 'src/app.tsx',
        label: 'app.tsx',
        raw: '@src/app.tsx',
      },
      { type: 'text', text: ' 并通知 ' },
      {
        type: 'bot_mention',
        bot_id: 'developer',
        name: 'developer',
        raw: '@developer',
      },
      { type: 'text', text: ' 和 ' },
      {
        type: 'chat_mention',
        session_id: 'sess_42',
        title: 'sess_42',
        raw: '#sess_42',
      },
    ]);
  });

  it('supports double-backtick inline spans containing single backticks', () => {
    const tokens = parseUserMessageTokens(
      '检查 `` `#nested-id` `` 然后打开 @index.html',
    );
    expect(tokens).toEqual([
      { type: 'text', text: '检查 `` `#nested-id` `` 然后打开 ' },
      {
        type: 'file_mention',
        path: 'index.html',
        label: 'index.html',
        raw: '@index.html',
      },
    ]);
  });

  it('does not swallow trailing tokens when a single backtick is unclosed', () => {
    const tokens = parseUserMessageTokens(
      '保留 `未闭合反引号 之后的 @src/app.tsx 和 #sess_9',
    );
    expect(tokens).toEqual([
      { type: 'text', text: '保留 `未闭合反引号 之后的 ' },
      {
        type: 'file_mention',
        path: 'src/app.tsx',
        label: 'app.tsx',
        raw: '@src/app.tsx',
      },
      { type: 'text', text: ' 和 ' },
      {
        type: 'chat_mention',
        session_id: 'sess_9',
        title: 'sess_9',
        raw: '#sess_9',
      },
    ]);
  });
});
