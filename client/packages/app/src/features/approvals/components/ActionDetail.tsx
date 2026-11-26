import { useId, useState, type ReactNode } from 'react';
import { Link } from 'react-router';

import {
  BASH_DEFAULT_TIMEOUT,
  type ActionView,
  type ExtraArg,
} from '../model/action';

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
        className={cn(
          'w-full overflow-auto rounded-md border border-border bg-muted px-2.5 py-2 font-mono text-xs leading-[1.6] break-words whitespace-pre-wrap',
          long && !open && 'max-h-[calc(160rem/14)] overflow-hidden',
          open && 'max-h-[calc(480rem/14)]',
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

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline gap-2 text-xs">
      <dt className="w-12 shrink-0 text-muted-foreground">{label}</dt>
      <dd className="min-w-0 flex-1 break-words">{children}</dd>
    </div>
  );
}

/** 一个参数的值：空串显示成“（空）”，不让这个字段看起来像没有。 */
function Val({ text, mono }: { text: string; mono?: boolean }) {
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
function Path({ path }: { path: string }) {
  return (
    <div className="font-mono text-xs break-all select-all">
      <Val text={path} />
    </div>
  );
}

/** 子会话 ID，能跳到那个会话。 */
function SessionLink({ id }: { id: string }) {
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

function Tag({ children }: { children: ReactNode }) {
  return (
    <span className="rounded-sm bg-warning/15 px-1.5 py-px text-2xs text-warning">
      {children}
    </span>
  );
}

/** 改动的一侧：每行带 `-` 或 `+`，用 diff 的颜色，和对话里的改动对比一致。 */
function Side({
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

/** 渲染器没有专门显示的参数：原样列在卡片底部，主人批准的就是看到的这些。 */
function Extras({ items }: { items: readonly ExtraArg[] }) {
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
                  这个值的写法不标准，外壳可能按自己的规则理解，也可能拒绝
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

/** 一张审批“要做的事”，按工具渲染：命令、改动前后、路径加内容、人话；不认识的工具显示格式化的参数。 */
export function ActionDetail({ view }: { view: ActionView }) {
  const extra = 'extra' in view ? view.extra : [];
  return (
    <div className="flex flex-col gap-2">
      <Main view={view} />
      <Extras items={extra} />
    </div>
  );
}

/** 参数里根本没有这个键（写得不标准的键会在“其他参数”里，不算没给）。 */
function Missing({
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

function Main({ view }: { view: ActionView }) {
  switch (view.kind) {
    case 'bash':
      return (
        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap items-center gap-2 text-2xs text-muted-foreground">
            {view.background === true && (
              <Tag>想放到后台跑，批准后会改为等它跑完</Tag>
            )}
            {view.background === false && <span>明确写了不放后台</span>}
            {view.timeoutListed ? (
              <span>超时的写法不标准，见下面“其他参数”</span>
            ) : (
              <span>
                {view.timeout !== null
                  ? `超时 ${view.timeout} 秒，超时会被结束`
                  : `超时 ${BASH_DEFAULT_TIMEOUT} 秒（默认），超时会被结束`}
              </span>
            )}
          </div>
          {view.command !== null ? (
            <Folded text={view.command} label="命令" />
          ) : (
            <Missing view={view} arg="command" what="命令" />
          )}
        </div>
      );
    case 'edit':
      return (
        <div className="flex flex-col gap-2">
          {view.path !== null ? (
            <Path path={view.path} />
          ) : (
            <Missing view={view} arg="file_path" what="文件路径" />
          )}
          {view.replaceAll === true && <Tag>替换文件里的每一处</Tag>}
          {view.replaceAll === false && (
            <span className="text-2xs text-muted-foreground">
              只替换一处，改动前的文字不唯一会失败
            </span>
          )}
          {view.before !== null ? (
            <Side label="改动前" text={view.before} sign="-" />
          ) : (
            <Missing view={view} arg="old_string" what="改动前的文字" />
          )}
          {view.after !== null ? (
            <Side label="改动后" text={view.after} sign="+" />
          ) : (
            <Missing view={view} arg="new_string" what="改动后的文字" />
          )}
          <p className="text-2xs text-muted-foreground">
            执行时如果文件在这之后又变了，会失败而不是覆盖。
          </p>
        </div>
      );
    case 'write':
      return (
        <div className="flex flex-col gap-1.5">
          {view.path !== null ? (
            <Path path={view.path} />
          ) : (
            <Missing view={view} arg="file_path" what="文件路径" />
          )}
          {view.content !== null ? (
            <Folded text={view.content} label="文件内容" />
          ) : (
            <Missing view={view} arg="content" what="文件内容" />
          )}
        </div>
      );
    case 'message':
      return view.text === null ? (
        <Missing view={view} arg="text" what="消息内容" />
      ) : (
        <p className="text-sm">
          <Val text={view.text} />
        </p>
      );
    case 'delegate':
      return (
        <dl className="flex flex-col gap-1">
          {view.action !== null && (
            <Field label="动作">
              {view.action === 'cancel' ? '取消任务' : '开始任务'}
            </Field>
          )}
          {view.agent !== null && (
            <Field label="交给">
              <Val text={view.agent} />
            </Field>
          )}
          {view.cwd !== null && (
            <Field label="目录">
              <Val text={view.cwd} mono />
            </Field>
          )}
          {view.continueSession !== null && (
            <Field label="接着做">
              <SessionLink id={view.continueSession} />
            </Field>
          )}
          {view.sessionId !== null && (
            <Field label="子会话">
              <SessionLink id={view.sessionId} />
            </Field>
          )}
          {view.task !== null && (
            <Field label="任务">
              <Val text={view.task} />
            </Field>
          )}
        </dl>
      );
    case 'timer':
      return (
        <dl className="flex flex-col gap-1">
          {view.action === null && (
            <Missing view={view} arg="action" what="动作" />
          )}
          {view.name !== null && (
            <Field label="名称">
              <Val text={view.name} />
            </Field>
          )}
          {view.at !== null && (
            <Field label="时间">
              <Val text={view.at} />
            </Field>
          )}
          {view.cron !== null && (
            <Field label="重复">
              <Val text={view.cron} mono />
            </Field>
          )}
          {view.timezone !== null && (
            <Field label="时区">
              <Val text={view.timezone} />
            </Field>
          )}
          {view.timerId !== null && (
            <Field label="定时器">#{view.timerId}</Field>
          )}
          {view.prompt !== null && (
            <Field label="内容">
              <Val text={view.prompt} />
            </Field>
          )}
        </dl>
      );
    case 'generic':
      return (
        <div className="flex flex-col gap-1">
          <Folded text={view.pretty} label={`${view.tool} 的参数`} />
          {view.inexact && (
            <span className="text-2xs text-warning">
              值里有超出安全整数的数，显示的数字可能不精确
            </span>
          )}
        </div>
      );
    case 'raw':
      return (
        <div className="flex flex-col gap-1">
          <span className="text-2xs text-muted-foreground">
            参数不是合法的 JSON，按原文显示
          </span>
          <Folded text={view.text} label="参数原文" />
        </div>
      );
  }
}
