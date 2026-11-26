import {
  Archive,
  BellRing,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  Copy,
  GitBranch,
  Info,
  PenLine,
  Play,
  RotateCcw,
  Scissors,
  ShieldCheck,
  X,
} from 'lucide-react';
import { memo, useId, useState, type ReactNode } from 'react';

import {
  channelLabel,
  eventLabel,
  type EventInput,
} from '../../model/event-input';
import type { Step } from '../../model/steps';

import { Breathing } from '@/components/status';
import { copyText } from '@/lib/clipboard';
import { errorText } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock, timeOfDay } from '@/utils/format';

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
  const shape =
    'flex max-w-full items-center gap-1.5 rounded-full border border-border px-3 py-0.5 text-2xs text-muted-foreground';
  return (
    <div className="flex flex-col items-center gap-1">
      {detail ? (
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => {
            setOpen(!open);
          }}
          className={cn(
            shape,
            'hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
          )}
        >
          {inner}
        </button>
      ) : (
        <div className={shape}>{inner}</div>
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

const EVENT_ICONS: Record<string, typeof Info> = {
  'timer.due': BellRing,
  'delegation.task': GitBranch,
  'delegation.done': GitBranch,
  'approval.answered': ShieldCheck,
};

const EVENT_PREVIEW_LINES = 3;

/**
 * 不是你说的话的输入（周期日程、单次提醒到期、分派完成、审批结果……）：左对齐的卡片，标明来源，
 * 和右侧你的气泡区分开。正文超过 3 行时折叠。
 */
export const EventCard = memo(function EventCard({
  sessionId,
  stepKey,
  input,
  at,
}: {
  sessionId: string;
  stepKey: string;
  input: EventInput;
  at: string;
}) {
  const key = `${sessionId}/${stepKey}`;
  const stored = useUiStore((state) => state.expanded[key]);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const id = useId();
  const Icon = EVENT_ICONS[input.kind ?? ''] ?? Info;
  const body = input.body;
  const long =
    body.split('\n').length > EVENT_PREVIEW_LINES || body.length > 240;
  const expanded = stored ?? false;
  const channel = channelLabel(input.attrs.channel);
  return (
    <section
      aria-label={eventLabel(input)}
      className="max-w-[88%] rounded-lg border border-border bg-card px-3 py-2"
    >
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Icon aria-hidden className="size-3.5 shrink-0" />
        <span className="font-medium text-foreground">{eventLabel(input)}</span>
        {channel && <span>· {channel}</span>}
        <span className="ml-auto shrink-0 tabular-nums">{timeOfDay(at)}</span>
      </div>
      {body && (
        <div
          id={id}
          className={cn(
            'mt-1 text-sm break-words whitespace-pre-wrap text-muted-foreground',
            long && !expanded && 'line-clamp-3',
          )}
        >
          {body}
        </div>
      )}
      {input.sentBefore.length > 0 && expanded && (
        <div className="mt-2 flex flex-col gap-1 border-t border-border pt-2 text-xs text-muted-foreground">
          {input.sentBefore.map((item, index) => (
            <div key={index} className="line-clamp-2">
              {item.sentAt} 发过：{item.text}
            </div>
          ))}
        </div>
      )}
      {(long || input.sentBefore.length > 0) && (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => {
            setExpanded(key, !expanded);
          }}
          className="mt-1 text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
        >
          {expanded ? '收起' : '展开'}
        </button>
      )}
    </section>
  );
});

/** 进程重启后续跑：系统写的说明，不是你的话。 */
export const ResumeNote = memo(function ResumeNote({ text }: { text: string }) {
  return (
    <Pill icon={<RotateCcw />} detail={text || undefined}>
      服务重启后继续上一次执行
    </Pill>
  );
});

/** 任务开始：一行细字；还没结束时带呼吸点。 */
export const RunStart = memo(function RunStart({
  at,
  open,
}: {
  at: string;
  open: boolean;
}) {
  return (
    <div className="flex h-5 items-center gap-1.5 text-2xs text-muted-foreground">
      {open ? (
        <Breathing label="运行中" />
      ) : (
        <Play aria-hidden className="size-3" />
      )}
      <span className="tabular-nums">
        {open ? '运行中' : '任务'} · {timeOfDay(at)} 开始
      </span>
    </div>
  );
});

/** 任务结束：失败显示错误块；取消和中断用提示；完成时一行悬停才出现的复制、时间与耗时。 */
export const RunEnd = memo(function RunEnd({
  step,
}: {
  step: Extract<Step, { kind: 'run.ended' }>;
}) {
  if (step.status === 'failed') {
    const code = step.errorCode;
    const text = errorText(code, step.errorMessage || '任务失败');
    return (
      <div
        role="alert"
        className="flex items-start gap-2 rounded-md border-l-2 border-destructive bg-card px-3 py-2 text-sm"
      >
        <X aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />
        <div className="min-w-0">
          <div>
            任务失败：{text}
            {code && (
              <span className="ml-2 font-mono text-2xs text-muted-foreground">
                {code}
              </span>
            )}
          </div>
          {step.errorMessage && text !== step.errorMessage && (
            <details className="mt-1 text-xs text-muted-foreground">
              <summary className="cursor-pointer select-none">详情</summary>
              <div className="mt-1 whitespace-pre-wrap">
                {step.errorMessage}
              </div>
            </details>
          )}
        </div>
      </div>
    );
  }
  if (step.status === 'cancelled')
    return (
      <Pill icon={<CircleSlash />}>任务已取消 · {timeOfDay(step.at)}</Pill>
    );
  if (step.status === 'interrupted')
    return (
      <Pill icon={<CircleAlert />}>
        任务被服务重启打断 · {timeOfDay(step.at)}
      </Pill>
    );
  const started = step.startedAt ? Date.parse(step.startedAt) : null;
  const ended = Date.parse(step.at);
  return (
    <div className="flex h-5 items-center gap-2 text-2xs text-muted-foreground opacity-0 transition-opacity duration-[120ms] group-focus-within/turn:opacity-100 group-hover/turn:opacity-100 focus-within:opacity-100">
      {step.text && (
        <button
          type="button"
          aria-label="复制回答"
          onClick={() => void copyText(step.text)}
          className="flex items-center gap-1 rounded-sm px-1 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <Copy aria-hidden className="size-3" />
          复制
        </button>
      )}
      <span className="tabular-nums">{timeOfDay(step.at)} 完成</span>
      {started !== null && Number.isFinite(started) && (
        <span className="tabular-nums">耗时 {clock(ended - started)}</span>
      )}
    </div>
  );
});

export const CompactionPill = memo(function CompactionPill({
  tokensBefore,
  summary,
}: {
  tokensBefore: number;
  summary: string;
}) {
  return (
    <Pill icon={<Archive />} detail={summary || undefined}>
      上下文已压缩 · 压缩前 {tokens(tokensBefore)} tokens
    </Pill>
  );
});

export function PrunePill() {
  return <Pill icon={<Scissors />}>已裁剪较早的工具输出</Pill>;
}

export function TitlePill({ title }: { title: string }) {
  return <Pill icon={<PenLine />}>已重命名为“{title}”</Pill>;
}
