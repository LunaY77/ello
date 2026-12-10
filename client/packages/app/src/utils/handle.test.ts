import { describe, expect, it } from 'vitest';

import {
  ASSISTANT_MENTION_HANDLE_RE,
  BOT_HANDLE_CREATE_RE,
  BOT_HANDLE_MAX_LENGTH,
  BOT_HANDLE_MIN_LENGTH,
  isMentionHandle,
  isValidBotHandle,
  MENTION_HANDLE_PARSE_RE,
  normalizeBotHandle,
  validateBotHandleInput,
} from './handle';

describe('handle utils', () => {
  it('enforces backend 2-24 char create/edit rule consistently', () => {
    expect(BOT_HANDLE_MIN_LENGTH).toBe(2);
    expect(BOT_HANDLE_MAX_LENGTH).toBe(24);

    // 边界长度：2 字符与 24 字符均合法
    expect(BOT_HANDLE_CREATE_RE.test('ab')).toBe(true);
    expect(BOT_HANDLE_CREATE_RE.test('0a')).toBe(true);
    expect(BOT_HANDLE_CREATE_RE.test('a'.repeat(24))).toBe(true);
    expect(isValidBotHandle('morning-news-2026-alpha1')).toBe(true);
    // 此前 panel-helpers 误限 20 字符，现统一放行 21-24 字符（对齐后端）
    expect(isValidBotHandle('a'.repeat(21))).toBe(true);
    expect(isValidBotHandle('a'.repeat(24))).toBe(true);

    // 非法用例：过短、超长、非法前缀、大写或下划线
    expect(isValidBotHandle('a')).toBe(false);
    expect(isValidBotHandle('a'.repeat(25))).toBe(false);
    expect(isValidBotHandle('-leading')).toBe(false);
    expect(isValidBotHandle('dev_lead')).toBe(false);
    expect(isValidBotHandle('DevLead')).toBe(false);
  });

  it('normalizes leading @ symbols, case, and whitespace', () => {
    expect(normalizeBotHandle('  @@Dev-Lead  ')).toBe('dev-lead');
    expect(normalizeBotHandle('@Coder')).toBe('coder');
    expect(normalizeBotHandle('   ')).toBe('');
  });

  it('validates required, format, and uniqueness with optional selfHandle exemption', () => {
    expect(validateBotHandleInput('   ', ['coder'])).toEqual({
      handle: '',
      errorKey: 'bot.handleRequired',
    });

    expect(validateBotHandleInput('x', ['coder'])).toEqual({
      handle: 'x',
      errorKey: 'bot.handleBad',
    });

    expect(validateBotHandleInput('a'.repeat(25), ['coder'])).toEqual({
      handle: 'a'.repeat(25),
      errorKey: 'bot.handleBad',
    });

    expect(validateBotHandleInput('@Coder', ['coder', 'qa'])).toEqual({
      handle: 'coder',
      errorKey: 'bot.handleTaken',
    });

    // 重命名保留原 handle 时不报冲突
    expect(validateBotHandleInput('Coder', ['coder', 'qa'], 'coder')).toEqual({
      handle: 'coder',
      errorKey: null,
    });

    // 24 字符的新 handle 校验通过
    const maxLenHandle = 'frontend-review-guard-24';
    expect(maxLenHandle.length).toBe(24);
    expect(validateBotHandleInput(maxLenHandle, ['coder'])).toEqual({
      handle: maxLenHandle,
      errorKey: null,
    });
  });

  it('distinguishes lenient user mention parsing from lowercase assistant mention parsing', () => {
    expect(MENTION_HANDLE_PARSE_RE.test('coder')).toBe(true);
    expect(MENTION_HANDLE_PARSE_RE.test('Dev_Lead-1')).toBe(true);
    expect(MENTION_HANDLE_PARSE_RE.test('a')).toBe(true);
    expect(MENTION_HANDLE_PARSE_RE.test('1bot')).toBe(false);

    expect(ASSISTANT_MENTION_HANDLE_RE.test('dev-lead')).toBe(true);
    expect(ASSISTANT_MENTION_HANDLE_RE.test('qa_watch')).toBe(true);
    expect(ASSISTANT_MENTION_HANDLE_RE.test('Override')).toBe(false);
    expect(ASSISTANT_MENTION_HANDLE_RE.test('a')).toBe(false);

    expect(isMentionHandle('DevBot')).toBe(true);
    expect(isMentionHandle('DevBot', { lowercaseOnly: true })).toBe(false);
    expect(isMentionHandle('dev-bot', { lowercaseOnly: true })).toBe(true);
  });
});
