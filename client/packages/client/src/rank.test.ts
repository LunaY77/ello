import { describe, expect, it } from 'vitest';
import { matchText, rankItems, type Rankable } from './rank.js';

describe('matchText', () => {
  it('ranks equal, prefix, word prefix, substring and subsequence', () => {
    expect(matchText('model', 'model')).toEqual({ tier: 1, matches: [0, 1, 2, 3, 4] });
    expect(matchText('mod', 'model')?.tier).toBe(2);
    expect(matchText('fork', 'session-fork')).toEqual({ tier: 3, matches: [8, 9, 10, 11] });
    expect(matchText('ode', 'model')).toEqual({ tier: 4, matches: [1, 2, 3] });
    expect(matchText('mdl', 'model')).toEqual({ tier: 5, matches: [0, 2, 4] });
    expect(matchText('xyz', 'model')).toBeNull();
  });

  it('every word must hit and the worst word decides', () => {
    expect(matchText('re file', 'read file')?.tier).toBe(3);
    expect(matchText('read zzz', 'read file')).toBeNull();
    expect(matchText('  ', 'anything')).toEqual({ tier: 1, matches: [] });
  });

  it('folds case and full-width forms, and splits Chinese from other scripts', () => {
    expect(matchText('ＭＯＤ', 'Model')?.tier).toBe(2);
    expect(matchText('notes', '会话notes')).toEqual({ tier: 3, matches: [2, 3, 4, 5, 6] });
    expect(matchText('导出', 'session导出')?.tier).toBe(3);
    expect(matchText('出', '导出')?.tier).toBe(4);
  });
});

describe('rankItems', () => {
  const item = (key: string, title: string, extra: Partial<Rankable> = {}, order = 0): Rankable => ({ key, title, order, ...extra });

  it('keywords count only for tiers 1–3 and detail only for substrings', () => {
    const items = [item('a', 'effort', { keywords: ['thinking'] }), item('b', 'other', { detail: 'about thinking' }, 1)];
    expect(rankItems(items, 'think').map((r) => [r.item.key, r.tier])).toEqual([
      ['a', 2],
      ['b', 4],
    ]);
    expect(rankItems(items, 'thkng').map((r) => r.item.key)).toEqual([]);
    expect(rankItems(items, 'think')[0]!.matches).toEqual([]);
  });

  it('orders by tier, then recency, then order; empty query keeps order', () => {
    const items = [item('c', 'compact', {}, 0), item('m', 'model', {}, 1), item('x', 'mx', { recency: 5 }, 2), item('y', 'my', { recency: 9 }, 3)];
    expect(rankItems(items, 'm').map((r) => r.item.key)).toEqual(['y', 'x', 'm', 'c']);
    expect(rankItems(items, '').map((r) => [r.item.key, r.tier])).toEqual([
      ['c', 1],
      ['m', 1],
      ['x', 1],
      ['y', 1],
    ]);
  });
});
