import { Check, CornerLeftUp, File, Folder } from 'lucide-react';

import type { CompletionState } from '../../api/use-completion';
import type { Suggestion } from '../../model/completion';
import { optionId, visibleWindow } from '../../model/completion-ids';

import { cn } from '@/utils/cn';

interface Props {
  id: string;
  state: CompletionState;
  items: readonly Suggestion[];
  onPick(index: number): void;
  onHover(index: number): void;
}

/**
 * 补全浮层：listbox，由 textarea 的 aria-activedescendant 驱动，焦点始终留在 textarea。
 * 不做内部滚动：只渲染高亮项所在的 8 条（列表区域因此不需要可聚焦），
 * 每条带 aria-setsize/aria-posinset，读屏仍报出总数与位置。
 */
export function CompletionList({ id, state, items, onPick, onHover }: Props) {
  const list = state.list;
  const [from, to] = visibleWindow(items.length, state.active);
  return (
    <div className="absolute inset-x-0 bottom-full z-30 mb-2 animate-in overflow-hidden rounded-lg border border-border bg-popover text-popover-foreground shadow-lg duration-160 fade-in-0 slide-in-from-bottom-1">
      <div
        id={id}
        role="listbox"
        aria-label={state.provider?.label ?? '补全'}
        className="p-1"
        // 鼠标按下不让 textarea 失焦。
        onMouseDown={(event) => event.preventDefault()}
      >
        {items.slice(from, to).map((item, offset) => {
          const index = from + offset;
          return (
            <div
              key={item.key}
              id={optionId(id, index)}
              role="option"
              aria-setsize={items.length}
              aria-posinset={index + 1}
              // 命中字符与目录部分拆成多个 span：可访问名称取完整的 label 与说明。
              aria-label={[item.label, item.hint, item.disabled ?? item.detail]
                .filter(Boolean)
                .join(' ')}
              aria-selected={index === state.active}
              aria-disabled={item.disabled ? true : undefined}
              onMouseMove={() => index !== state.active && onHover(index)}
              onClick={() => onPick(index)}
              className={cn(
                'flex h-8 cursor-default items-center gap-2 rounded-md px-2 text-sm',
                index === state.active && 'bg-accent text-accent-foreground',
                item.disabled && 'text-muted-foreground',
              )}
            >
              {item.icon && <ItemIcon icon={item.icon} />}
              <Label item={item} />
              {item.hint && (
                <span className="shrink-0 font-mono text-xs text-muted-foreground">
                  {item.hint}
                </span>
              )}
              <span className="min-w-0 flex-1 truncate text-right text-xs text-muted-foreground">
                {item.disabled ?? item.detail}
              </span>
              {item.current && (
                <Check aria-label="当前" className="size-3.5 shrink-0" />
              )}
            </div>
          );
        })}
        {!items.length && (
          <div className="px-2 py-1.5 text-sm text-muted-foreground">
            {state.error ?? (state.slow && !list ? '搜索中…' : list?.empty)}
          </div>
        )}
      </div>
      {(list?.footnote || (state.slow && items.length > 0)) && (
        <div className="border-t border-border px-3 py-1 text-2xs text-muted-foreground">
          {state.slow ? '搜索中…' : list?.footnote}
        </div>
      )}
    </div>
  );
}

function ItemIcon({ icon }: { icon: NonNullable<Suggestion['icon']> }) {
  const Icon =
    icon === 'dir' ? Folder : icon === 'parent' ? CornerLeftUp : File;
  return (
    <Icon aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
  );
}

/** 命中字符加粗；路径的目录部分 muted，过长时只截断目录部分。 */
function Label({ item }: { item: Suggestion }) {
  const matched = new Set(item.matched ?? []);
  const chars = Array.from(item.label);
  let offset = 0;
  const render = (from: number, to: number) => {
    const out: React.ReactNode[] = [];
    for (let index = from; index < to; index++) {
      const char = chars[index]!;
      out.push(
        matched.has(offset) ? (
          <span key={index} className="font-semibold text-foreground">
            {char}
          </span>
        ) : (
          char
        ),
      );
      offset += char.length;
    }
    return out;
  };
  const isPath = item.icon !== undefined;
  if (isPath && item.dimPrefix) {
    const prefixChars = Array.from(item.label.slice(0, item.dimPrefix)).length;
    return (
      <span className="flex min-w-0 shrink items-baseline font-mono text-sm">
        <span className="min-w-0 truncate text-muted-foreground" dir="rtl">
          <bdi>{render(0, prefixChars)}</bdi>
        </span>
        <span className="shrink-0">{render(prefixChars, chars.length)}</span>
      </span>
    );
  }
  return (
    <span
      className={cn(
        'shrink-0',
        (isPath || item.label.startsWith('/') || item.label.startsWith('$')) &&
          'font-mono',
      )}
    >
      {render(0, chars.length)}
    </span>
  );
}
