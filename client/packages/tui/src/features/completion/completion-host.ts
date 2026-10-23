import type {
  CompletionMatch,
  CompletionProvider,
  Suggestion,
  SuggestionList,
} from './provider';

import type { KeyEvent } from '@/lib/input/keys';
import { padEnd, truncateEnd, width as visibleWidth } from '@/lib/text/ansi';
import type { Theme } from '@/lib/theme/tokens';

const DEBOUNCE_MS = 80;
const SEARCHING_MS = 300;
const VISIBLE = 6;

export interface Acceptance {
  provider: string;
  from: number;
  to: number;
  insert: string;
  submit: boolean;
  reopen: boolean;
}

interface Active {
  provider: CompletionProvider;
  match: CompletionMatch;
  list: SuggestionList | null;
  error: string | null;
  selected: number;
  searching: boolean;
}

/**
 * 补全宿主：按注册顺序找第一个匹配的 provider；remote provider 去抖 80 ms、取消上一次查询、
 * 新结果到达前保留上一批候选，超过 300 ms 显示 `Searching…`。关闭后直到开始另一个 token 才重新打开。
 */
export class CompletionHost {
  private active: Active | null = null;
  private dismissed: { provider: string; from: number } | null = null;
  private controller: AbortController | null = null;
  private debounce: ReturnType<typeof setTimeout> | null = null;
  private searchingTimer: ReturnType<typeof setTimeout> | null = null;
  private generation = 0;

  constructor(
    private readonly providers: readonly CompletionProvider[],
    private readonly changed: () => void,
  ) {}

  /** composer 每次变化后调用。 */
  update(text: string, cursor: number): void {
    let found: { provider: CompletionProvider; match: CompletionMatch } | null =
      null;
    for (const provider of this.providers) {
      const match = provider.match(text, cursor);
      if (match) {
        found = { provider, match };
        break;
      }
    }
    if (!found) {
      this.dismissed = null;
      return this.close();
    }
    const { provider, match } = found;
    if (
      this.dismissed &&
      (this.dismissed.provider !== provider.id ||
        this.dismissed.from !== match.from)
    )
      this.dismissed = null;
    if (this.dismissed) return this.close();
    const previous = this.active;
    if (
      previous &&
      previous.provider === provider &&
      previous.match.from === match.from &&
      previous.match.query === match.query
    ) {
      previous.match = match;
      return;
    }
    const sameToken =
      previous?.provider === provider && previous.match.from === match.from;
    this.active = {
      provider,
      match,
      list: sameToken ? previous!.list : null,
      error: null,
      selected: sameToken ? previous!.selected : 0,
      searching: false,
    };
    this.request(provider, match, !sameToken);
  }

  private request(
    provider: CompletionProvider,
    match: CompletionMatch,
    fresh: boolean,
  ): void {
    this.controller?.abort();
    if (this.debounce) clearTimeout(this.debounce);
    if (this.searchingTimer) clearTimeout(this.searchingTimer);
    const generation = ++this.generation;
    const run = () => {
      const controller = new AbortController();
      this.controller = controller;
      if (provider.remote) {
        this.searchingTimer = setTimeout(() => {
          if (this.active && generation === this.generation) {
            this.active.searching = true;
            this.changed();
          }
        }, SEARCHING_MS);
      }
      provider
        .suggest(match.query, controller.signal)
        .then((list) => {
          if (generation !== this.generation || !this.active) return;
          const current = list.items.findIndex((item) => item.current);
          this.active.list = list;
          this.active.error = null;
          this.active.searching = false;
          this.active.selected = fresh
            ? Math.max(0, current)
            : Math.min(
                this.active.selected,
                Math.max(0, list.items.length - 1),
              );
          this.changed();
        })
        .catch((error: unknown) => {
          if (
            generation !== this.generation ||
            !this.active ||
            controller.signal.aborted
          )
            return;
          this.active.error =
            error instanceof Error ? error.message : String(error);
          this.active.searching = false;
          this.changed();
        })
        .finally(() => {
          if (this.searchingTimer && generation === this.generation)
            clearTimeout(this.searchingTimer);
        });
    };
    if (provider.remote) this.debounce = setTimeout(run, DEBOUNCE_MS);
    else run();
  }

  private close(): void {
    if (!this.active) return;
    this.controller?.abort();
    if (this.debounce) clearTimeout(this.debounce);
    if (this.searchingTimer) clearTimeout(this.searchingTimer);
    this.generation += 1;
    this.active = null;
  }

  dispose(): void {
    this.close();
  }

  /** 候选区是否打开（有候选、空提示或错误行）。 */
  get open(): boolean {
    const a = this.active;
    return (
      !!a &&
      (!!a.list?.items.length ||
        !!(a.list && a.list.empty) ||
        !!a.error ||
        a.searching)
    );
  }

  /** 有可接受的候选。 */
  get hasItems(): boolean {
    return !!this.active?.list?.items.length;
  }

  get providerId(): string | null {
    return this.active?.provider.id ?? null;
  }

  dismiss(): void {
    if (this.active)
      this.dismissed = {
        provider: this.active.provider.id,
        from: this.active.match.from,
      };
    this.close();
  }

  /** 候选打开时的按键：返回 null 表示不处理；`accept` 时给出替换。 */
  key(event: KeyEvent): { handled: true; accept?: Acceptance } | null {
    const a = this.active;
    if (!a || event.type !== 'key') return null;
    if (event.name === 'escape' && this.open) {
      this.dismiss();
      return { handled: true };
    }
    const items = a.list?.items ?? [];
    if (!items.length) return null;
    if (event.name === 'up' || event.name === 'down') {
      a.selected =
        (a.selected + (event.name === 'up' ? -1 : 1) + items.length) %
        items.length;
      return { handled: true };
    }
    if (event.name === 'tab' || event.name === 'enter') {
      const item = items[a.selected]!;
      const accept: Acceptance = {
        provider: a.provider.id,
        from: a.match.from,
        to: a.match.to,
        insert: item.insert,
        submit: event.name === 'enter' && !!item.submit,
        reopen: !!item.reopen,
      };
      this.close();
      return { handled: true, accept };
    }
    return null;
  }

  /** 候选区的行：至多 6 行候选，加空提示、错误、Searching… 或 footnote 一行。 */
  render(theme: Theme, columns: number): string[] {
    const a = this.active;
    if (!a || !this.open) return [];
    const items = a.list?.items ?? [];
    const lines: string[] = [];
    if (items.length) {
      const top = Math.max(
        0,
        Math.min(a.selected - VISIBLE + 1, items.length - VISIBLE),
      );
      const start = Math.max(0, Math.min(top, a.selected));
      const shown = items.slice(start, start + VISIBLE);
      // 说明列对齐：label 补齐到可见项中最长的一个（至多占一半宽度）
      const labelWidth = Math.min(
        Math.floor(columns / 2),
        Math.max(...shown.map((item) => visibleWidth(item.label))),
      );
      shown.forEach((item, i) => {
        const index = start + i;
        const counter =
          i === 0 && items.length > VISIBLE
            ? theme.muted(` ${a.selected + 1}/${items.length}`)
            : '';
        lines.push(
          row(item, index === a.selected, theme, columns, counter, labelWidth),
        );
      });
    } else if (a.list?.empty) {
      lines.push(theme.muted(truncateEnd(`  ${a.list.empty}`, columns)));
    }
    if (a.error)
      lines.push(theme.error(truncateEnd(`  ✗ ${a.error}`, columns)));
    else if (a.searching) lines.push(theme.muted('  Searching…'));
    else if (a.list?.footnote)
      lines.push(
        (a.list.footnoteTone === 'warning' ? theme.warning : theme.muted)(
          truncateEnd(`  ${a.list.footnote}`, columns),
        ),
      );
    return lines;
  }
}

function row(
  item: Suggestion,
  selected: boolean,
  theme: Theme,
  columns: number,
  counter: string,
  labelWidth: number,
): string {
  const matched = new Set(item.matched ?? []);
  let label = '';
  for (let i = 0; i < item.label.length; i++) {
    const ch = item.label[i]!;
    const dim = item.dim && i >= item.dim[0] && i < item.dim[1];
    label += matched.has(i) ? theme.accent(ch) : dim ? theme.muted(ch) : ch;
  }
  const padded = padEnd(label, labelWidth);
  const detailRoom = Math.max(
    0,
    columns - 4 - visibleWidth(padded) - visibleWidth(counter),
  );
  const detail =
    item.detail && detailRoom > 6
      ? `  ${(item.detailTone === 'warning' ? theme.warning : theme.muted)(truncateEnd(item.detail, detailRoom - 2))}`
      : '';
  const line =
    padEnd(
      truncateEnd(`  ${padded}${detail}`, columns - visibleWidth(counter)),
      columns - visibleWidth(counter),
    ) + counter;
  return selected ? theme.selected(line) : line;
}
