import { describe, expect, it } from 'vitest';

import { isPrint, parsePrintArgs } from './args';
import { usageSince } from './binding';

describe('arguments', () => {
  it('finds -p anywhere before --', () => {
    expect(isPrint(['hi', '--print'])).toBe(true);
    expect(isPrint(['--', '-p'])).toBe(false);
    expect(parsePrintArgs(['--cwd', 'a', '-p', '--', '-p'])).toMatchObject({
      prompt: '-p',
      cwd: 'a',
      format: 'text',
    });
  });

  it('rejects repeated options, extra positionals and conflicting flags', () => {
    expect(() =>
      parsePrintArgs(['-p', '--model', 'a', '--model', 'b']),
    ).toThrow('--model is given more than once');
    expect(() => parsePrintArgs(['-p', 'a', 'b'])).toThrow(
      'unexpected argument: b',
    );
    expect(() => parsePrintArgs(['-p', '--resume', 'x', '--cwd', '.'])).toThrow(
      '--cwd cannot be used with --resume',
    );
    expect(() => parsePrintArgs(['-p', '--output-format', 'xml'])).toThrow(
      '--output-format must be text, json or stream-json',
    );
  });
});

describe('usageSince', () => {
  const usage = (prompt: number, cached: number) => ({
    prompt_tokens: prompt,
    completion_tokens: 1,
    cache_read_tokens: cached,
    cache_write_tokens: 0,
    requests: 1,
    tool_calls: 0,
  });

  it('subtracts every count', () => {
    expect(usageSince(usage(30, 8), usage(10, 2))).toEqual({
      ...usage(20, 6),
      completion_tokens: 0,
      requests: 0,
    });
    expect(usageSince(null, usage(10, 2))).toEqual({
      prompt_tokens: 0,
      completion_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      requests: 0,
      tool_calls: 0,
    });
  });
});
