const TAIL = 120;

/** 思考尾部：最近 120 个字符，换行压缩为空格，尽量在空格处截断。 */
export function thinkingTail(text: string, limit = TAIL): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  if (flat.length <= limit) return flat;
  const slice = flat.slice(flat.length - limit);
  const space = slice.indexOf(' ');
  return space > 0 && space < limit / 3 ? slice.slice(space + 1) : slice;
}
