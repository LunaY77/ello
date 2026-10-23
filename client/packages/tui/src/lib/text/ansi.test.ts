import { describe, expect, it } from 'vitest';

import {
  stripAnsi,
  truncateEnd,
  truncateMiddle,
  width,
  wrapAnsi,
} from './ansi';

describe('wrapAnsi', () => {
  it('wraps at spaces, breaks long words and keeps hard newlines', () => {
    expect(wrapAnsi('hello world foo', 11)).toEqual(['hello world', 'foo']);
    expect(wrapAnsi('abcdefghij', 4)).toEqual(['abcd', 'efgh', 'ij']);
    expect(wrapAnsi('a\nb', 10)).toEqual(['a', 'b']);
  });

  it('counts wide characters and never splits a grapheme', () => {
    expect(wrapAnsi('中文字符测试', 5).map(width)).toEqual([4, 4, 4]);
    expect(wrapAnsi('👍🏽👍🏽👍🏽', 4)).toEqual(['👍🏽👍🏽', '👍🏽']);
  });

  it('carries the active style across wrapped lines', () => {
    const lines = wrapAnsi('\x1b[31mred text here\x1b[39m', 8);
    expect(lines.map(stripAnsi)).toEqual(['red text', 'here']);
    expect(lines[1]!.startsWith('\x1b[31m')).toBe(true);
    expect(lines[0]!.endsWith('\x1b[0m')).toBe(true);
  });
});

describe('truncation', () => {
  it('truncates the end and the middle by display width', () => {
    expect(truncateEnd('deepseek-v4-flash', 8)).toBe('deepsee…');
    expect(width(truncateMiddle('src/components/very_long_name.py', 20))).toBe(
      20,
    );
    expect(
      truncateMiddle('src/components/very_long_name.py', 20).endsWith(
        'name.py',
      ),
    ).toBe(true);
    expect(truncateMiddle('short', 20)).toBe('short');
  });
});
