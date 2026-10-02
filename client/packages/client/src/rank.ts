export type Tier = 1 | 2 | 3 | 4 | 5;

export interface Rankable {
  key: string;
  title: string;
  keywords?: readonly string[];
  detail?: string;
  order: number;
  recency?: number;
}

export interface Ranked<T extends Rankable> {
  item: T;
  tier: Tier;
  /** title 中命中字符的 UTF-16 下标。 */
  matches: readonly number[];
}

interface Normalized {
  text: string;
  /** text 每个 UTF-16 单元对应的原文下标。 */
  origin: number[];
}

const SEPARATOR = /[\s\-_/.]/u;
const HAN = /\p{Script=Han}/u;

/** 查询的每个词都必须命中；条目取各词最好档位中最差的一档。 */
export function matchText(query: string, text: string): { tier: Tier; matches: readonly number[] } | null {
  const words = queryWords(query);
  if (!words.length) return { tier: 1, matches: [] };
  const target = normalize(text);
  let tier: Tier = 1;
  const matches = new Set<number>();
  for (const word of words) {
    const hit = matchWord(word, target, 5);
    if (!hit) return null;
    tier = Math.max(tier, hit.tier) as Tier;
    for (const index of hit.matches) matches.add(index);
  }
  return { tier, matches: [...matches].sort((a, b) => a - b) };
}

/** 空查询按 order 返回全部；否则按档位、recency 降序、order 升序。 */
export function rankItems<T extends Rankable>(items: readonly T[], query: string): Ranked<T>[] {
  const words = queryWords(query);
  const ranked: Ranked<T>[] = [];
  for (const item of items) {
    if (!words.length) {
      ranked.push({ item, tier: 1, matches: [] });
      continue;
    }
    const result = rankItem(item, words);
    if (result) ranked.push({ item, ...result });
  }
  return ranked.sort(
    (a, b) =>
      a.tier - b.tier ||
      (words.length ? (b.item.recency ?? -Infinity) - (a.item.recency ?? -Infinity) || 0 : 0) ||
      a.item.order - b.item.order,
  );
}

function rankItem(item: Rankable, words: string[]): { tier: Tier; matches: number[] } | null {
  const title = normalize(item.title);
  const keywords = (item.keywords ?? []).map(normalize);
  const detail = item.detail === undefined ? null : normalize(item.detail);
  let tier: Tier = 1;
  const matches = new Set<number>();
  for (const word of words) {
    const inTitle = matchWord(word, title, 5);
    let best = inTitle?.tier ?? 6;
    for (const keyword of keywords) best = Math.min(best, matchWord(word, keyword, 3)?.tier ?? 6);
    if (detail && best > 4 && detail.text.includes(word)) best = 4;
    if (best === 6) return null;
    tier = Math.max(tier, best) as Tier;
    if (inTitle && inTitle.tier === best) for (const index of inTitle.matches) matches.add(index);
  }
  return { tier, matches: [...matches].sort((a, b) => a - b) };
}

function matchWord(word: string, target: Normalized, worst: Tier): { tier: Tier; matches: number[] } | null {
  const { text } = target;
  const span = (start: number) => indices(target, Array.from({ length: word.length }, (_, i) => start + i));
  if (text === word) return { tier: 1, matches: span(0) };
  if (text.startsWith(word)) return { tier: 2, matches: span(0) };
  for (let i = 1; i < text.length; i++) {
    if (isBoundary(text, i) && text.startsWith(word, i)) return { tier: 3, matches: span(i) };
  }
  if (worst <= 3) return null;
  const at = text.indexOf(word);
  if (at >= 0) return { tier: 4, matches: span(at) };
  if (worst <= 4) return null;
  const picked: number[] = [];
  let from = 0;
  for (const char of word) {
    const found = text.indexOf(char, from);
    if (found < 0) return null;
    for (let k = 0; k < char.length; k++) picked.push(found + k);
    from = found + char.length;
  }
  return { tier: 5, matches: indices(target, picked) };
}

function isBoundary(text: string, i: number): boolean {
  const previous = text[i - 1]!;
  const current = text[i]!;
  if (SEPARATOR.test(current)) return false;
  return SEPARATOR.test(previous) || HAN.test(previous) !== HAN.test(current);
}

function queryWords(query: string): string[] {
  return normalize(query).text.split(/\s+/u).filter(Boolean);
}

function normalize(text: string): Normalized {
  let out = '';
  const origin: number[] = [];
  let index = 0;
  for (const char of text) {
    const folded = char.normalize('NFKC').toLowerCase();
    out += folded;
    for (let k = 0; k < folded.length; k++) origin.push(index);
    index += char.length;
  }
  return { text: out, origin };
}

function indices(target: Normalized, positions: number[]): number[] {
  const original = new Set<number>();
  for (const position of positions) original.add(target.origin[position]!);
  return [...original];
}
