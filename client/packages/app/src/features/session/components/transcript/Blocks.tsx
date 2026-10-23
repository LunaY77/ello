import {
  contentText,
  effortLevel,
  type CompactionEntry,
  type InputEntry,
  type Notice,
  type ParamsEntry,
  type RunEntry,
  type ShellEntry,
} from '@ello/client';
import {
  Archive,
  ChevronRight,
  CircleAlert,
  Copy,
  Cpu,
  Info,
  PenLine,
  RefreshCw,
  Scissors,
  SquareTerminal,
  Wifi,
  X,
} from 'lucide-react';
import { memo, useId, useState, type ReactNode } from 'react';

import { Breathing } from '@/components/status';
import { messageText } from '@/features/commands';
import { copyText } from '@/lib/clipboard';
import { errorText } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

/** 系统提示：居中药丸，最轻的层级。可展开时点击显示详情。 */
export function Pill({
  icon,
  children,
  detail,
  busy,
}: {
  icon?: ReactNode;
  children: ReactNode;
  detail?: string;
  busy?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const inner = (
    <>
      {busy ? (
        <Breathing />
      ) : (
        <span className="flex size-3 items-center justify-center [&_svg]:size-3">
          {icon}
        </span>
      )}
      <span>{children}</span>
      {detail && (
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 transition-transform duration-[120ms]',
            open && 'rotate-90',
          )}
        />
      )}
    </>
  );
  return (
    <div className="flex animate-in flex-col items-center gap-1 duration-160 fade-in-0 slide-in-from-bottom-1">
      {detail ? (
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen(!open)}
          className="flex max-w-full items-center gap-1.5 rounded-full border border-border px-3 py-0.5 text-2xs text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {inner}
        </button>
      ) : (
        <div className="flex max-w-full items-center gap-1.5 rounded-full border border-border px-3 py-0.5 text-2xs text-muted-foreground">
          {inner}
        </div>
      )}
      {detail && (
        <div
          id={id}
          hidden={!open}
          className="max-w-[80%] rounded-md bg-muted px-3 py-2 text-xs whitespace-pre-wrap text-muted-foreground"
        >
          {open && detail}
        </div>
      )}
    </div>
  );
}

function tokens(value: number): string {
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1)}M`;
  if (value >= 1000) return `${Math.round(value / 1000)}k`;
  return String(value);
}

export const NoticePill = memo(function NoticePill({
  notice,
}: {
  notice: Notice;
}) {
  switch (notice.kind) {
    case 'retry':
      return (
        <Pill
          icon={<RefreshCw />}
          detail={`${notice.error.code}：${notice.error.message}`}
        >
          模型请求失败，{Math.max(1, Math.round(notice.delay))}s 后第{' '}
          {notice.attempt} 次重试
        </Pill>
      );
    case 'pruned':
      return (
        <Pill icon={<Scissors />}>
          已裁剪 {notice.pruned} 段旧的工具输出 · {tokens(notice.tokensBefore)}{' '}
          → {tokens(notice.tokensAfter)} tokens
        </Pill>
      );
    case 'compacted':
      return (
        <Pill icon={<Archive />}>
          上下文已压缩 · {tokens(notice.tokensBefore)} →{' '}
          {tokens(notice.tokensAfter)} tokens
        </Pill>
      );
    case 'compaction_failed':
      return (
        <Pill
          icon={<CircleAlert />}
          detail={`${notice.error.code}：${errorText(notice.error.code, notice.error.message)}`}
        >
          上下文压缩失败{notice.disabled ? ' · 本会话不再自动压缩' : ''}
        </Pill>
      );
  }
});

export const CompactionPill = memo(function CompactionPill({
  entry,
}: {
  entry: CompactionEntry;
}) {
  return (
    <Pill icon={<Archive />}>
      上下文已压缩 · 压缩前 {tokens(entry.tokensBefore)} tokens
    </Pill>
  );
});

export const ParamsPill = memo(function ParamsPill({
  entry,
}: {
  entry: ParamsEntry;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      {entry.changed.map((change) => {
        if (change === 'model') {
          return (
            <Pill key={change} icon={<Cpu />}>
              已切换到 {entry.params.model} · 下一条消息起生效
            </Pill>
          );
        }
        if (change === 'effort') {
          const level = effortLevel(entry.params.model_settings);
          return (
            <Pill key={change} icon={<Cpu />}>
              思考强度：{messageText({ key: `effort.${level}` })} ·
              下一条消息起生效
            </Pill>
          );
        }
        return (
          <Pill key={change} icon={<PenLine />}>
            已重命名为“{entry.params.title ?? ''}”
          </Pill>
        );
      })}
    </div>
  );
});

/** 系统投递的输入（后台任务完成、定时任务）：不是用户说的话，用系统提示显示，可展开看全文。 */
export const DeliveredInput = memo(function DeliveredInput({
  entry,
}: {
  entry: InputEntry;
}) {
  const text = contentText(entry.content);
  const prefix = entry.source === 'task' ? '后台任务完成' : '定时任务';
  const short = Array.from(text.replace(/\s+/g, ' ').trim())
    .slice(0, 60)
    .join('');
  return (
    <Pill
      icon={<Info />}
      detail={text.length > short.length ? text : undefined}
    >
      {prefix}：{short}
    </Pill>
  );
});

/** `!` 命令：工具行样式，标签“你运行的命令”；展开为输出。 */
export const ShellBlock = memo(function ShellBlock({
  sessionId,
  entry,
}: {
  sessionId: string;
  entry: ShellEntry;
}) {
  const key = `${sessionId}/shell:${entry.key}`;
  const stored = useUiStore((state) => state.expanded[key]);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const expanded = stored ?? entry.exitCode !== 0;
  const id = useId();
  return (
    <div>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => setExpanded(key, !expanded)}
        className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <SquareTerminal
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="shrink-0 font-medium text-muted-foreground">
          你运行的命令
        </span>
        <span className="min-w-0 truncate font-mono text-foreground">
          $ {entry.command}
        </span>
        <span
          className={cn(
            'ml-auto shrink-0 pl-2 text-2xs tabular-nums',
            entry.exitCode === 0 ? 'text-muted-foreground' : 'text-destructive',
          )}
        >
          退出码 {entry.exitCode}
        </span>
      </button>
      <div id={id} hidden={!expanded} className="mt-1 mb-1.5 ml-6">
        {expanded && (
          <div className="max-h-[calc(320rem/14)] overflow-auto rounded-md border border-border bg-card p-2 font-mono text-xs leading-[1.6] whitespace-pre">
            {entry.text || '（没有输出）'}
          </div>
        )}
      </div>
    </div>
  );
});

/** 运行结束：失败显示错误块；中断显示“已中断”；完成时一行悬停才出现的复制、时间与耗时。 */
export const RunEnd = memo(function RunEnd({
  entry,
  runText,
}: {
  entry: RunEntry;
  runText: string;
}) {
  if (entry.status === 'failed') {
    const code = entry.error?.code ?? null;
    return (
      <div className="flex flex-col gap-1">
        <div
          role="alert"
          className="flex items-start gap-2 rounded-md border-l-2 border-destructive bg-card px-3 py-2 text-sm"
        >
          <X aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />
          <div className="min-w-0">
            <div>
              {errorText(code, entry.error?.message || '运行失败')}
              {code && (
                <span className="ml-2 font-mono text-2xs text-muted-foreground">
                  {code}
                </span>
              )}
            </div>
            {entry.error?.message && errorText(code, '') && (
              <details className="mt-1 text-xs text-muted-foreground">
                <summary className="cursor-pointer select-none">详情</summary>
                <div className="mt-1 whitespace-pre-wrap">
                  {entry.error.message}
                </div>
              </details>
            )}
          </div>
        </div>
      </div>
    );
  }
  if (entry.status === 'cancelled' || entry.status === 'interrupted') {
    return (
      <Pill icon={<Wifi className="rotate-45" />}>
        {entry.status === 'interrupted' ? '运行被意外中断' : '已中断'}
      </Pill>
    );
  }
  const started = entry.startedAt ? Date.parse(entry.startedAt) : null;
  const ended = Date.parse(entry.endedAt);
  const time = new Date(ended).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
  });
  return (
    <div className="flex h-5 items-center gap-2 text-2xs text-muted-foreground opacity-0 transition-opacity duration-[120ms] group-focus-within/turn:opacity-100 group-hover/turn:opacity-100 focus-within:opacity-100">
      {runText && (
        <button
          type="button"
          aria-label="复制回答"
          onClick={() => void copyText(runText)}
          className="flex items-center gap-1 rounded-sm px-1 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <Copy aria-hidden className="size-3" />
          复制
        </button>
      )}
      <span>{time} 完成</span>
      {started !== null && Number.isFinite(started) && (
        <span className="tabular-nums">耗时 {clock(ended - started)}</span>
      )}
    </div>
  );
});
