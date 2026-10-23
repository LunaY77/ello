export interface Suggestion {
  label: string;
  /** label 中以 muted 显示的区间（文件路径的目录部分、命令的参数提示）。 */
  dim?: [number, number];
  detail?: string;
  /** detail 以 warning 色显示（不可用原因）。 */
  detailTone?: 'muted' | 'warning';
  /** 替换 [from, to) 的文本。 */
  insert: string;
  /** label 中命中字符的下标（UTF-16），accent 色。 */
  matched?: readonly number[];
  /** Enter 接受后立即提交。 */
  submit?: boolean;
  /** 接受后不关闭，以新的 token 重新匹配（进入目录）。 */
  reopen?: boolean;
  /** 初始选中项。 */
  current?: boolean;
}

export interface SuggestionList {
  items: readonly Suggestion[];
  /** items 为空时显示的 muted 行；缺省时候选区关闭。 */
  empty?: string;
  footnote?: string;
  footnoteTone?: 'muted' | 'warning';
}

export interface CompletionMatch {
  from: number;
  to: number;
  query: string;
}

export interface CompletionProvider {
  id: string;
  /** true：suggest 发请求，宿主去抖；false：本地过滤。 */
  remote: boolean;
  match(text: string, cursor: number): CompletionMatch | null;
  suggest(query: string, signal: AbortSignal): Promise<SuggestionList>;
}

/** 光标所在 token：从行首或空白之后开始，到光标为止（光标之后到下一个空白的部分也属于它）。 */
export function tokenAt(
  text: string,
  cursor: number,
): { from: number; to: number; token: string } | null {
  let from = cursor;
  while (from > 0 && !/\s/.test(text[from - 1]!)) from -= 1;
  let to = cursor;
  while (to < text.length && !/\s/.test(text[to]!)) to += 1;
  if (from === cursor && to === cursor) return { from, to, token: '' };
  return { from, to, token: text.slice(from, cursor) };
}
