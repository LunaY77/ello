import { Chalk } from 'chalk';
import { expect, it } from 'vitest';

import { renderDiff } from './diff';

import { createTheme, plainTheme } from '@/lib/theme/tokens';

const hunk = {
  old_start: 12,
  old_lines: 3,
  new_start: 12,
  new_lines: 3,
  lines: [
    ' for item in items:',
    '-    total += item.price',
    '+    total += item.price * item.quantity',
    ' return total',
  ],
};

it('renders a double line-number gutter and separates hunks', () => {
  expect(renderDiff([hunk], 80, plainTheme())).toEqual([
    '  12 12   for item in items:',
    '  13    -     total += item.price',
    '     13 +     total += item.price * item.quantity',
    '  14 14   return total',
  ]);
  const two = renderDiff(
    [hunk, { ...hunk, old_start: 40, new_start: 40 }],
    80,
    plainTheme(),
  );
  expect(two[4]).toBe('  ⋯');
});

it('marks only the changed words of paired lines and caps at 40 lines', () => {
  const lines = renderDiff(
    [hunk],
    80,
    createTheme('dark', new Chalk({ level: 1 })),
  );
  expect(lines[2]).toContain('\x1b[7m');
  expect(lines[2]).not.toContain('\x1b[7m    ');
  expect(lines[0]).not.toContain('\x1b[7m');
  const long = {
    ...hunk,
    lines: Array.from({ length: 60 }, (_, i) => ` line ${i}`),
  };
  const capped = renderDiff([long], 80, plainTheme());
  expect(capped.length).toBe(41);
  expect(capped.at(-1)).toBe('  … +20 lines');
});
