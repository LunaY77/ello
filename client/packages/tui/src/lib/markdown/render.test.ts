import { describe, expect, it } from 'vitest';

import { renderMarkdown } from './render';

import { plainTheme } from '@/lib/theme/tokens';

const theme = plainTheme();
const render = (text: string, columns = 40, streaming = false) =>
  renderMarkdown(text, columns, theme, { streaming });

describe('renderMarkdown', () => {
  it('renders headings, lists, quotes, code and rules without markdown syntax', () => {
    expect(render('# Title\n\nSome **bold** and `code`.')).toEqual([
      'Title',
      '',
      'Some bold and code.',
    ]);
    expect(render('- a\n  - b\n    - c\n- [x] done\n- [ ] todo')).toEqual([
      '• a',
      '  ◦ b',
      '    ▪ c',
      '• ☑ done',
      '• ☐ todo',
    ]);
    expect(render('3. three\n4. four')).toEqual(['3. three', '4. four']);
    expect(render('> quoted')).toEqual(['│ quoted']);
    expect(render('```py\nx = 1\n```')).toEqual(['```py', '  x = 1', '```']);
    expect(render('---', 10)).toEqual(['─'.repeat(10)]);
    expect(render('[docs](https://x.dev) and ![logo](a.png)')).toEqual([
      'docs (https://x.dev) and [image: logo]',
    ]);
  });

  it('renders tables with borders and falls back to rows when too narrow', () => {
    expect(render('| a | b |\n| - | - |\n| 1 | 2 |')).toEqual([
      '┌───┬───┐',
      '│ a │ b │',
      '├───┼───┤',
      '│ 1 │ 2 │',
      '└───┴───┘',
    ]);
    expect(render('| name | value |\n| - | - |\n| alpha | beta |', 14)).toEqual(
      ['name: alpha', 'value: beta'],
    );
  });

  it('completes unclosed inline syntax in a streamed tail and trims half closing fences', () => {
    expect(render('some **bold', 40, true)).toEqual(['some bold']);
    expect(render('```js\nlet a = 1\n``', 40, true)).toEqual([
      '```js',
      '  let a = 1',
      '```',
    ]);
    expect(render('a ~ b ~ c')).toEqual(['a ~ b ~ c']);
  });

  it('wraps to the given width', () => {
    expect(render('one two three four five six', 10)).toEqual([
      'one two',
      'three four',
      'five six',
    ]);
  });
});
