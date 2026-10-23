import { width as visibleWidth } from '@/lib/text/ansi';
import type { ThemeToken } from '@/lib/theme/tokens';

export interface FooterItem {
  id: string;
  side: 'left' | 'right';
  /** 越小越重要。 */
  priority: number;
  /** 从完整到最短；全部放不下时整项丢弃。 */
  variants: readonly string[];
  tone?: ThemeToken;
}

export interface FooterPick {
  item: FooterItem;
  text: string;
}

const GAP = 2;
const SEPARATOR = ' · ';

/**
 * 折叠：从全部条目的完整文本开始；放不下时按 priority 从大到小，先换用较短的文本，用尽后丢弃该条目，
 * 直到左右两侧加最少 2 列间隔能放进 columns。结果只依赖条目与宽度，不截断出半个词。
 */
export function layoutFooter(
  items: readonly FooterItem[],
  columns: number,
): { left: FooterPick[]; right: FooterPick[] } {
  const live = items.filter((item) => item.variants.length > 0);
  const choice = new Map(live.map((item) => [item.id, 0]));
  const order = [...live].sort((a, b) => b.priority - a.priority);
  const pick = (side: FooterItem['side']) =>
    live
      .filter((item) => item.side === side && choice.has(item.id))
      .map((item) => ({ item, text: item.variants[choice.get(item.id)!]! }));
  const total = () => {
    const sideWidth = (picks: FooterPick[]) =>
      picks.reduce(
        (sum, p, i) => sum + visibleWidth(p.text) + (i ? SEPARATOR.length : 0),
        0,
      );
    const left = pick('left');
    const right = pick('right');
    return (
      sideWidth(left) +
      sideWidth(right) +
      (left.length && right.length ? GAP : 0)
    );
  };
  for (const item of order) {
    while (total() > columns && choice.has(item.id)) {
      const next = choice.get(item.id)! + 1;
      if (next < item.variants.length) choice.set(item.id, next);
      else choice.delete(item.id);
    }
    if (total() <= columns) break;
  }
  return { left: pick('left'), right: pick('right') };
}
