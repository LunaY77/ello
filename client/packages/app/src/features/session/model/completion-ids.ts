/** listbox 中第 index 个 option 的 DOM id（aria-activedescendant）。 */
export function optionId(listId: string, index: number): string {
  return `${listId}-option-${index}`;
}

export const MAX_ROWS = 8;

/** 浮层显示的区间 [from, to)：最多 8 条；高亮项移出窗口时窗口跟着移动到让它出现在边上。 */
export function visibleWindow(
  count: number,
  active: number,
  rows = MAX_ROWS,
): [number, number] {
  if (count <= rows) return [0, count];
  const from = Math.min(Math.max(0, active - rows + 1), count - rows);
  return [from, from + rows];
}
