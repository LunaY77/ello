import { describe, expect, it } from 'vitest';

import * as b from './buffer';

import { layoutText } from '@/lib/text/layout';

describe('buffer', () => {
  it('moves and deletes by grapheme', () => {
    let buffer = b.fromText('a👍🏽中');
    buffer = b.left(buffer);
    expect(buffer.cursor).toBe('a👍🏽'.length);
    buffer = b.backspace(buffer);
    expect(buffer.text).toBe('a中');
    expect(b.deleteForward(b.lineStart(buffer)).text).toBe('中');
  });

  it('folds a large paste into a placeholder that moves and deletes as one unit and expands on submit', () => {
    const big = Array.from({ length: 42 }, (_, i) => `line ${i}`).join('\r\n');
    let buffer = b.paste(b.fromText('see: '), big);
    expect(buffer.text).toBe('see: [Pasted #1 · 42 lines]');
    expect(b.expand(buffer)).toBe('see: ' + big.replace(/\r\n/g, '\n'));
    expect(b.left(buffer).cursor).toBe('see: '.length);
    buffer = b.backspace(buffer);
    expect(buffer.text).toBe('see: ');
    expect(b.paste(b.EMPTY, 'a\r\nb').text).toBe('a\nb');
  });

  it('kills lines, words and moves vertically keeping the column', () => {
    const buffer = b.fromText('first line\nsecond');
    expect(b.killToStart(buffer).text).toBe('first line\n');
    expect(b.deleteWord(buffer).text).toBe('first line\n');
    expect(b.killToEnd(b.lineStart(buffer)).text).toBe('first line\n');
    const up = b.vertical({ ...buffer, cursor: buffer.text.length }, 40, -1)!;
    expect(up.cursor).toBe('second'.length);
    expect(b.vertical(up, 40, -1)).toBeNull();
  });
});

describe('layoutText', () => {
  it('wraps wide characters without splitting them and reserves a row for a cursor at a full line end', () => {
    expect(layoutText('中文字', 0, 4).rows.map((r) => r.displayWidth)).toEqual([
      4, 2,
    ]);
    const full = layoutText('abcd', 4, 4);
    expect([full.rows.length, full.cursorRow, full.cursorColumn]).toEqual([
      2, 1, 0,
    ]);
    expect(layoutText('abcd', 2, 4).rows.length).toBe(1);
  });
});
