import { describe, expect, it } from 'vitest';

import {
  BOT_NAME_MAX_LENGTH,
  botDisplayName,
  findBotMentionMatchesLongest,
  matchBotMentionsLongest,
  normalizeBotName,
  normalizeBotNameKey,
  validateBotNameInput,
} from './bot-name';

describe('bot-name utilities (single Unicode name)', () => {
  it('normalizes NFC, strips leading @, and collapses horizontal spaces', () => {
    expect(normalizeBotName('  @@Code\t  Reviewer  ')).toBe('Code Reviewer');
    expect(normalizeBotName('  @代码架构师\u00a0核心  ')).toBe(
      '代码架构师 核心',
    );
    expect(normalizeBotNameKey('  Code  Reviewer ')).toBe('code reviewer');
  });

  it('validates Chinese, multi-word, and length/character/uniqueness rules', () => {
    expect(
      validateBotNameInput('代码架构师', ['dev-lead', 'Code Reviewer']),
    ).toEqual({ name: '代码架构师', errorKey: null });

    expect(validateBotNameInput('Code Reviewer', ['dev-lead'])).toEqual({
      name: 'Code Reviewer',
      errorKey: null,
    });

    // 大小写无关唯一冲突，但编辑自身同名豁免
    expect(validateBotNameInput('code reviewer', ['Code Reviewer'])).toEqual({
      name: 'code reviewer',
      errorKey: 'bot.nameTaken',
    });
    expect(
      validateBotNameInput('code reviewer', ['Code Reviewer'], 'Code Reviewer'),
    ).toEqual({ name: 'code reviewer', errorKey: null });

    // 空名、超长与非法字符拦截
    expect(validateBotNameInput('   @@@  ', [])).toEqual({
      name: '',
      errorKey: 'bot.nameRequired',
    });
    expect(
      validateBotNameInput('a'.repeat(BOT_NAME_MAX_LENGTH + 1), []),
    ).toMatchObject({ errorKey: 'bot.nameTooLong' });
    expect(validateBotNameInput('bad/name', [])).toMatchObject({
      errorKey: 'bot.nameBad',
    });
    expect(validateBotNameInput('bad\nname', [])).toMatchObject({
      errorKey: 'bot.nameBad',
    });
  });

  it('matches @mentions by longest name first and ignores code/URL/email', () => {
    const bots = [
      { id: 'b1', name: 'Code' },
      { id: 'b2', name: 'Code Reviewer' },
      { id: 'b3', name: '代码 架构师' },
    ];

    const text =
      '请 @Code Reviewer 和 @代码 架构师 看一下，忽略 ` @Code `、https://example.com/@Code 和 foo@Code.com，以及 @Code/src.ts';
    const matched = matchBotMentionsLongest(text, bots);
    expect(matched.map((b) => b.id)).toEqual(['b2', 'b3']);

    const ranges = findBotMentionMatchesLongest(text, bots);
    expect(ranges.map((r) => text.slice(r.start, r.end))).toEqual([
      '@Code Reviewer',
      '@代码 架构师',
    ]);
  });

  it('formats pure bot display name without @ prefix', () => {
    expect(botDisplayName({ id: 'b1', name: '  前端评审  ' })).toBe('前端评审');
    expect(botDisplayName({ id: 'b1', name: '' })).toBe('b1');
    expect(botDisplayName(null)).toBe('');
  });

  it('rejects path and file extension right boundaries like @架构师/spec.md, @src/index.ts, and @app.tsx', () => {
    const bots = [
      { id: 'b_arch', name: '架构师' },
      { id: 'b_src', name: 'src' },
      { id: 'b_app', name: 'app' },
    ];
    const text =
      '检查 @架构师/spec.md、@src/index.ts、@app.tsx、@架构师.md，然后请 @架构师 和 @app. 回复';
    const matched = matchBotMentionsLongest(text, bots);
    expect(matched.map((b) => b.id)).toEqual(['b_arch', 'b_app']);
  });
});
