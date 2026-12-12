import {
  Archive,
  ArrowRightLeft,
  BellRing,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  GitBranch,
  Info,
  PenLine,
  RotateCcw,
  Scissors,
  ShieldCheck,
} from 'lucide-react';
import { memo, useId, useState, type ReactNode } from 'react';

import {
  channelLabel,
  eventLabel,
  type EventInput,
} from '../../model/event-input';
import type { HandoffNoticeStep, Step } from '../../model/steps';

import { RunErrorCard } from './RunErrorCard';

import { Breathing } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import { navigate } from '@/lib/navigation';
import {
  getWorkbenchActions,
  useExpanded,
  useWorkbenchActions,
} from '@/store/workbench';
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
  const { pick } = useI18n();
  const key = `${sessionId}/${stepKey}`;
  const stored = useExpanded(key);
  const setExpanded = useWorkbenchActions().setExpanded;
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
              {pick({
                zh: `${item.sentAt} 发过：${item.text}`,
                en: `Sent at ${item.sentAt}: ${item.text}`,
              })}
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
          {expanded
            ? pick({ zh: '收起', en: 'Collapse' })
            : pick({ zh: '展开', en: 'Expand' })}
        </button>
      )}
    </section>
  );
});

/** 进程重启后续跑：系统写的说明，不是你的话。 */
export const ResumeNote = memo(function ResumeNote({ text }: { text: string }) {
  const { pick } = useI18n();
  return (
    <Pill icon={<RotateCcw />} detail={text || undefined}>
      {pick({
        zh: '服务重启后继续上一次执行',
        en: 'Resumed previous run after server restart',
      })}
    </Pill>
  );
});

/** 任务开始：仅运行中显示呼吸点与开始时间；已完成轮次不渲染多余任务开始行。 */
export const RunStart = memo(function RunStart({
  at,
  open,
}: {
  at: string;
  open: boolean;
}) {
  const { pick } = useI18n();
  if (!open) return null;
  const startedClock = timeOfDay(at);
  return (
    <div className="flex h-5 items-center gap-1.5 text-2xs text-muted-foreground">
      <Breathing label={pick({ zh: '运行中', en: 'Running' })} />
      <span className="tabular-nums">
        {pick({
          zh: `运行中 · ${startedClock} 开始`,
          en: `Running · started ${startedClock}`,
        })}
      </span>
    </div>
  );
});

/** 任务结束：失败显示错误卡；取消和中断用提示；完成时一行悬停才出现的耗时。 */
export const RunEnd = memo(function RunEnd({
  step,
}: {
  step: Extract<Step, { kind: 'run.ended' }>;
}) {
  const { pick } = useI18n();
  if (step.status === 'failed') {
    return (
      <RunErrorCard
        errorCode={step.errorCode}
        errorMessage={step.errorMessage}
        at={step.at}
      />
    );
  }
  if (step.status === 'cancelled')
    return (
      <Pill icon={<CircleSlash />}>
        {pick({
          zh: `任务已取消 · ${timeOfDay(step.at)}`,
          en: `Run cancelled · ${timeOfDay(step.at)}`,
        })}
      </Pill>
    );
  if (step.status === 'interrupted')
    return (
      <Pill icon={<CircleAlert />}>
        {pick({
          zh: `任务被服务重启打断 · ${timeOfDay(step.at)}`,
          en: `Run interrupted by restart · ${timeOfDay(step.at)}`,
        })}
      </Pill>
    );
  const started = step.startedAt ? Date.parse(step.startedAt) : null;
  const ended = Date.parse(step.at);
  if (started === null || !Number.isFinite(started)) return null;
  return (
    <div className="flex h-5 items-center gap-2 text-2xs text-muted-foreground opacity-0 transition-opacity duration-[120ms] group-focus-within/turn:opacity-100 group-hover/turn:opacity-100 focus-within:opacity-100">
      <span className="tabular-nums">
        {pick({
          zh: `耗时 ${clock(ended - started)}`,
          en: `Duration ${clock(ended - started)}`,
        })}
      </span>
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
  const { pick } = useI18n();
  return (
    <Pill icon={<Archive />} detail={summary || undefined}>
      {pick({
        zh: `上下文已压缩 · 压缩前 ${tokens(tokensBefore)} tokens`,
        en: `Context compacted · ${tokens(tokensBefore)} tokens before`,
      })}
    </Pill>
  );
});

export function PrunePill() {
  const { pick } = useI18n();
  return (
    <Pill icon={<Scissors />}>
      {pick({
        zh: '已裁剪较早的工具输出',
        en: 'Pruned earlier tool outputs',
      })}
    </Pill>
  );
}

export function TitlePill({ title }: { title: string }) {
  const { pick } = useI18n();
  return (
    <Pill icon={<PenLine />}>
      {pick({
        zh: `已重命名为“${title}”`,
        en: `Renamed to "${title}"`,
      })}
    </Pill>
  );
}

/** 持久化双向会话交接回执卡（源自 `.v4.jsonl` `handoff.sent` / `handoff.received`，刷新后完整保留并支持双向直跳）。 */
export const HandoffReceiptCard = memo(function HandoffReceiptCard({
  step,
}: {
  step: HandoffNoticeStep;
}) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const detailsId = useId();
  const peerName =
    step.peerBotName ??
    step.peerSessionTitle ??
    pick({ zh: '另一位 Bot', en: 'another bot' });
  const peerLinkLabel =
    step.peerSessionTitle ??
    step.peerBotName ??
    pick({ zh: '查看会话', en: 'Open session' });
  const isReceived = step.direction === 'received';
  const showSummary = isReceived && step.summary.trim().length > 0;

  const handleJumpPeer = () => {
    if (!step.peerSessionId) return;
    if (step.peerBotId) {
      getWorkbenchActions().openSessionTab({
        botId: step.peerBotId,
        sessionId: step.peerSessionId,
        title: peerLinkLabel,
      });
    }
    navigate(step.peerSessionId);
  };

  return (
    <div
      data-testid={
        isReceived ? 'handoff-receipt-received' : 'handoff-receipt-sent'
      }
      className="flex flex-col gap-1.5 rounded-[10px] border border-border bg-card px-3.5 py-2.5 text-xs text-muted-foreground"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <ArrowRightLeft
          aria-hidden
          className="size-3.5 shrink-0 text-foreground"
        />
        <span className="font-medium text-foreground">
          {isReceived
            ? pick({
                zh: `承接自 ${peerName} 的移交会话`,
                en: `Handed over from ${peerName}`,
              })
            : pick({
                zh: `已移交给 ${peerName} 接力处理`,
                en: `Handed over to ${peerName}`,
              })}
        </span>
        {step.peerSessionId ? (
          <button
            type="button"
            onClick={handleJumpPeer}
            className="text-link underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
          >
            {peerLinkLabel}
          </button>
        ) : null}
        {showSummary ? (
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={detailsId}
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
            className="ml-auto inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-2xs text-muted-foreground hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span>
              {pick({
                zh: expanded ? '收起交接摘要' : '查看交接摘要',
                en: expanded ? 'Hide summary' : 'View summary',
              })}
            </span>
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 transition-transform duration-[120ms]',
                expanded && 'rotate-90',
              )}
            />
          </button>
        ) : null}
      </div>
      {step.note ? (
        <p className="text-xs leading-relaxed text-foreground/85">
          {step.note}
        </p>
      ) : null}
      {showSummary && expanded ? (
        <pre
          id={detailsId}
          className="max-h-60 overflow-auto rounded-[8px] border border-border bg-muted/35 p-2.5 font-mono text-2xs leading-relaxed whitespace-pre-wrap text-foreground/85"
        >
          {step.summary}
        </pre>
      ) : null}
    </div>
  );
});
