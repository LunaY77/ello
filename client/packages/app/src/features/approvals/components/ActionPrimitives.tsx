import { useId, useState, type ReactNode } from 'react';
import { Link } from 'react-router';

import { type ActionView, type ExtraArg } from '../model/action';

import { paths } from '@/config/paths';
import { cn } from '@/utils/cn';

const FOLD_LINES = 8;
const FOLD_CHARS = 600;

/** 一段等宽文字：超过 8 行或 600 字时折叠，可以展开看全文。 */
export function Folded({
  text,
  className,
  label,
}: {
  text: string;
  className?: string;
  /** 折叠按钮的对象，例如“命令”，给读屏用。 */
  label: string;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const long = text.split('\n').length > FOLD_LINES || text.length > FOLD_CHARS;
  return (
    <div className="flex flex-col items-start gap-1">
      <pre
        id={id}
        tabIndex={0}
        className={cn(
          'w-full overflow-x-auto rounded-[6px] border border-[var(--sec-border,var(--border))] bg-[var(--sec-surface,var(--muted))] px-2.5 py-2 font-mono text-[12px] leading-[1.6] whitespace-pre text-[var(--sec-fg,var(--foreground))]',
          long && !open && 'max-h-[calc(160rem/14)] overflow-y-hidden',
          open && 'max-h-[calc(480rem/14)] overflow-y-auto',
          className,
        )}
      >
        {text === '' ? '（空）' : text}
      </pre>
      {long && (
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          aria-label={open ? `收起${label}` : `展开全部${label}`}
          onClick={() => {
            setOpen(!open);
          }}
          className="text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
        >
          {open ? '收起' : '展开全部'}
        </button>
      )}
    </div>
  );
}

export function Field({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  return (
    <div className="flex items-baseline gap-2 text-xs">
      <dt className="w-12 shrink-0 text-muted-foreground">{label}</dt>
      <dd className="min-w-0 flex-1 break-words">{children}</dd>
    </div>
  );
}

/** 一个参数的值：空串显示成“（空）”，不让这个字段看起来像没有。 */
export function Val({ text, mono }: { text: string; mono?: boolean }) {
  if (text === '') return <span className="italic opacity-80">（空）</span>;
  return (
    <span
      className={cn('break-words whitespace-pre-wrap', mono && 'font-mono')}
    >
      {text}
    </span>
  );
}

/** 文件路径：空串显示成“（空）”。 */
export function Path({ path }: { path: string }) {
  return (
    <div className="font-mono text-xs break-all select-all">
      <Val text={path} />
    </div>
  );
}

/** 子会话 ID，能跳到那个会话。 */
export function SessionLink({ id }: { id: string }) {
  if (id === '') return <Val text="" />;
  return (
    <Link
      to={paths.session.getHref(id)}
      className="font-mono underline underline-offset-2 hover:text-foreground"
    >
      {id}
    </Link>
  );
}

export function Tag({ children }: { children: ReactNode }) {
  return (
    <span className="rounded-sm bg-warning/15 px-1.5 py-px text-2xs text-warning">
      {children}
    </span>
  );
}

/** 改动的一侧：每行带 `-` 或 `+`，用 diff 的颜色，和对话里的改动对比一致。 */
export function Side({
  label,
  text,
  sign,
}: {
  label: string;
  text: string;
  sign: '-' | '+';
}) {
  const lines = text === '' ? [] : text.split('\n');
  return (
    <div className="flex flex-col gap-1">
      <span className="text-2xs text-muted-foreground">{label}</span>
      <div
        className={cn(
          'max-h-[calc(240rem/14)] overflow-auto rounded-md border border-border font-mono text-xs leading-[1.6]',
          sign === '-'
            ? 'bg-diff-del-bg text-diff-del-fg'
            : 'bg-diff-add-bg text-diff-add-fg',
        )}
      >
        {lines.length === 0 ? (
          <div className="px-2.5 py-1 italic opacity-80">（空）</div>
        ) : (
          lines.map((line, index) => (
            <div key={index} className="flex gap-2 px-2.5">
              <span aria-hidden className="select-none">
                {sign}
              </span>
              <span className="min-w-0 flex-1 break-words whitespace-pre-wrap">
                {line || ' '}
              </span>
            </div>
          ))
        )}
      </div>
    </div>
  );
}

/** 渲染器没有专门显示的参数：原样列在卡片底部，你批准的就是看到的这些。 */
export function Extras({ items }: { items: readonly ExtraArg[] }) {
  if (items.length === 0) return null;
  return (
    <section
      aria-label="其他参数"
      className="flex flex-col gap-1 border-t border-border pt-2"
    >
      <h4 className="text-2xs text-muted-foreground">其他参数</h4>
      <dl className="flex flex-col gap-1">
        {items.map((item) => (
          <div key={item.key} className="flex items-baseline gap-2 text-xs">
            <dt className="shrink-0 font-mono text-muted-foreground">
              {item.key}
            </dt>
            <dd className="min-w-0 flex-1 font-mono break-all whitespace-pre-wrap">
              {item.value === '' ? '（空）' : item.value}
              {item.inexact && (
                <span className="mt-0.5 block font-sans text-2xs text-warning">
                  值里有超出安全整数的数，显示的数字可能不精确
                </span>
              )}
              {item.nonstandard && (
                <span className="mt-0.5 block font-sans text-2xs text-warning">
                  这个值的写法不标准，服务可能按自己的规则理解，也可能拒绝
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

/** 参数里根本没有这个键（写得不标准的键会在“其他参数”里，不算没给）。 */
export function Missing({
  view,
  arg,
  what,
}: {
  view: ActionView;
  arg: string;
  what: string;
}) {
  const listed = 'extra' in view && view.extra.some((item) => item.key === arg);
  if (listed) return null;
  return (
    <p className="text-xs text-muted-foreground">
      没有给出{what}（{arg}）
    </p>
  );
}
