import { expect, it } from 'vitest';

import { layoutFooter, type FooterItem } from './layout';

const items: FooterItem[] = [
  { id: 'hint', side: 'left', priority: 4, variants: ['? for shortcuts'] },
  {
    id: 'model',
    side: 'right',
    priority: 2,
    variants: ['openai:gpt-5 · high', 'gpt-5 · high', 'gpt-5'],
  },
  {
    id: 'context',
    side: 'right',
    priority: 3,
    variants: ['ctx 42% (84k/200k)', 'ctx 42%'],
  },
  { id: 'cache', side: 'right', priority: 5, variants: ['cache 87%'] },
  {
    id: 'tokens',
    side: 'right',
    priority: 6,
    variants: ['↑1.2M ↓34k', '↑1.2M'],
  },
  { id: 'cwd', side: 'right', priority: 8, variants: ['~/work/ello', 'ello'] },
];

it('folds by priority with shorter variants first, never cutting a word', () => {
  const shown = (columns: number) => {
    const { left, right } = layoutFooter(items, columns);
    return [...left, ...right].map((p) => p.text);
  };
  expect(shown(120)).toEqual([
    '? for shortcuts',
    'openai:gpt-5 · high',
    'ctx 42% (84k/200k)',
    'cache 87%',
    '↑1.2M ↓34k',
    '~/work/ello',
  ]);
  expect(shown(80)).toEqual([
    '? for shortcuts',
    'openai:gpt-5 · high',
    'ctx 42% (84k/200k)',
    'cache 87%',
    '↑1.2M',
  ]);
  expect(shown(40)).toEqual(['openai:gpt-5 · high', 'ctx 42% (84k/200k)']);
  for (const columns of [120, 80, 60, 40, 20]) {
    const { left, right } = layoutFooter(items, columns);
    for (const pick of [...left, ...right])
      expect(pick.item.variants).toContain(pick.text);
  }
});
