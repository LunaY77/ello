import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  ChevronRight,
  CircleAlert,
  CircleCheck,
  FileText,
  ListCollapse,
  Play,
  Search,
  Square,
  SquarePen,
  SquareTerminal,
  X,
} from 'lucide-react';
import { memo, useId, useLayoutEffect, useMemo, useRef } from 'react';

import type { ChildTask } from '../../model/child';
import {
  buildRawSteps,
  type RawCall,
  type RawOther,
  type RawStep,
} from '../../model/claude-code';
import { EventCard } from '../transcript/Blocks';
import { Markdown } from '../transcript/Markdown';
import { Thinking } from '../transcript/Thinking';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import { queryKeys, useShell } from '@/features/connection';
import { ApiError, type RawPage } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

interface Props {
  sessionId: string;
  /** 已经结束的运行：其中没有结果的工具调用显示成被打断。 */
  endedRuns: ReadonlySet<string>;
  running: boolean;
  /** Ello 交代的任务（来自会话记录），放在它叫起的那次运行的过程前面。 */
  tasks?: readonly ChildTask[];
}

const NO_TASKS: readonly ChildTask[] = [];

type Entry =
  | { kind: 'task'; key: string; task: ChildTask }
  | { kind: 'step'; key: string; step: RawStep };

/** 任务与过程按运行排好：每件任务后面接它那次运行的过程；对不上任务的运行接在最后。 */
function arrange(
  tasks: readonly ChildTask[],
  steps: readonly RawStep[],
): Entry[] {
  const byRun = new Map<string, RawStep[]>();
  for (const step of steps) {
    const list = byRun.get(step.runId) ?? [];
    list.push(step);
    byRun.set(step.runId, list);
  }
  const entries: Entry[] = [];
  const placed = new Set<string>();
  for (const task of tasks) {
    entries.push({ kind: 'task', key: `task:${task.key}`, task });
    if (task.runId && !placed.has(task.runId)) {
      placed.add(task.runId);
      for (const step of byRun.get(task.runId) ?? [])
        entries.push({ kind: 'step', key: step.key, step });
    }
  }
  for (const step of steps)
    if (!placed.has(step.runId))
      entries.push({ kind: 'step', key: step.key, step });
  return entries;
}

/**
 * 外部 Harness（Claude Code）子会话的过程：内容来自原始记录（契约 §10.4 `/raw`），
 * 按 `seq` 续取。显示它说的话、调用的工具（名字、参数摘要、结果摘要，可展开）和最终结果；
 * 认不出的记录折成“其他记录”。
 */
export function RawTranscript({
  sessionId,
  endedRuns,
  running,
  tasks = NO_TASKS,
}: Props) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const rawQuery = useQuery({
    queryKey: queryKeys.raw(sessionId),
    queryFn: async ({ signal }) => {
      if (!shell) throw new Error('未连接');
      const existing = queryClient.getQueryData<RawPage>(
        queryKeys.raw(sessionId),
      );
      const after = existing ? existing.last_seq : -1;
      let page: RawPage;
      try {
        page = await shell.api.rawRecords(
          sessionId,
          { after, limit: 200 },
          signal,
        );
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) {
          return (
            existing ?? {
              format: 'claude-code',
              lines: [],
              last_seq: after,
              has_more_after: false,
            }
          );
        }
        throw error;
      }
      if (!existing) return page;
      if (!page.lines.length) return existing;
      const seen = new Set(existing.lines.map((l) => l.seq));
      return {
        ...page,
        lines: [
          ...existing.lines,
          ...page.lines.filter((l) => !seen.has(l.seq)),
        ],
      };
    },
    enabled: shell !== null,
  });
  const raw = {
    status: rawQuery.isError
      ? ('error' as const)
      : rawQuery.data
        ? ('ready' as const)
        : ('loading' as const),
    lines: rawQuery.data?.lines ?? [],
    error: rawQuery.error ? describeError(rawQuery.error) : null,
  };
  const scroller = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const { steps } = useMemo(
    () => buildRawSteps(raw.lines, endedRuns),
    [raw.lines, endedRuns],
  );
  const entries = useMemo(() => arrange(tasks, steps), [tasks, steps]);

  // 贴底跟随：在底部时新内容出现后仍在底部；往上翻过就不动。
  useLayoutEffect(() => {
    const node = scroller.current;
    if (node && following.current) node.scrollTop = node.scrollHeight;
  }, [entries]);

  const onScroll = () => {
    const node = scroller.current;
    if (!node) return;
    following.current =
      node.scrollHeight - node.clientHeight - node.scrollTop <= 4;
  };

  return (
    <div
      ref={scroller}
      onScroll={onScroll}
      role="log"
      aria-live="off"
      aria-label="Claude Code 的过程"
      className="min-h-0 flex-1 overflow-y-auto"
    >
      <div className="mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-col gap-3 px-6 pt-6 pb-8">
        {raw.status === 'error' && (
          <div
            role="alert"
            className="flex items-center gap-2 rounded-md border border-destructive/40 px-3 py-2 text-sm"
          >
            <span className="text-destructive">
              读取过程失败{raw.error ? `：${raw.error.text}` : ''}
            </span>
            <Button
              variant="outline"
              size="xs"
              className="ml-auto"
              onClick={() => void rawQuery.refetch()}
            >
              重试
            </Button>
          </div>
        )}
        {entries.length === 0 && raw.status !== 'error' && (
          <p className="py-16 text-center text-sm text-muted-foreground">
            {emptyText(raw.status, running)}
          </p>
        )}
        {entries.map((entry) =>
          entry.kind === 'task' ? (
            <EventCard
              key={entry.key}
              sessionId={sessionId}
              stepKey={entry.task.key}
              input={entry.task.input}
              at={entry.task.at}
            />
          ) : (
            <RawStepView
              key={entry.key}
              sessionId={sessionId}
              step={entry.step}
            />
          ),
        )}
        {steps.length === 0 && entries.length > 0 && raw.status !== 'error' && (
          <p className="text-xs text-muted-foreground">
            {emptyText(raw.status, running)}
          </p>
        )}
        {running && (
          <div
            aria-hidden
            className="flex items-center gap-2 text-xs text-muted-foreground"
          >
            <Breathing />
            <span>Claude Code 运行中</span>
          </div>
        )}
      </div>
    </div>
  );
}

function emptyText(status: string, running: boolean): string {
  if (status === 'loading') return '正在读取过程…';
  return running ? 'Claude Code 正在启动…' : '这个任务没有留下过程记录。';
}

const RawStepView = memo(function RawStepView({
  sessionId,
  step,
}: {
  sessionId: string;
  step: RawStep;
}) {
  switch (step.kind) {
    case 'init':
      return (
        <div className="flex h-5 items-center gap-1.5 text-2xs text-muted-foreground">
          <Play aria-hidden className="size-3" />
          <span>Claude Code 开始{step.model ? ` · ${step.model}` : ''}</span>
        </div>
      );
    case 'text':
      return (
        <div className="text-base leading-[1.6]">
          <Markdown text={step.text} streaming={false} />
        </div>
      );
    case 'thinking':
      return (
        <Thinking sessionId={sessionId} stepKey={step.key} text={step.text} />
      );
    case 'tools':
      return (
        <div className="flex flex-col gap-0.5">
          {step.calls.map((call) => (
            <RawToolRow key={call.id} sessionId={sessionId} call={call} />
          ))}
        </div>
      );
    case 'result':
      return <ResultView step={step} />;
    case 'other':
      return (
        <OtherRecords
          sessionId={sessionId}
          stepKey={step.key}
          lines={step.lines}
        />
      );
  }
});

/** Claude Code 内置工具的图标；不认识的工具用方块。 */
const ICONS: Record<string, typeof FileText> = {
  Read: FileText,
  Write: SquarePen,
  Edit: SquarePen,
  MultiEdit: SquarePen,
  NotebookEdit: SquarePen,
  Bash: SquareTerminal,
  Glob: Search,
  Grep: Search,
  WebSearch: Search,
  WebFetch: Search,
};

const RawToolRow = memo(function RawToolRow({
  sessionId,
  call,
}: {
  sessionId: string;
  call: RawCall;
}) {
  const key = `${sessionId}/raw-tool:${call.id}`;
  const expanded = useUiStore(
    (state) => state.expanded[key] ?? call.status === 'failed',
  );
  const setExpanded = useUiStore((state) => state.setExpanded);
  const id = useId();
  const Icon = ICONS[call.name] ?? Square;
  return (
    <div className="@container">
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => {
          setExpanded(key, !expanded);
        }}
        className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <Icon aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="shrink-0 font-medium text-muted-foreground">
          {call.name}
        </span>
        <span className="min-w-0 truncate font-mono text-muted-foreground">
          {call.subject}
        </span>
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
          {call.summary && (
            <span className="hidden max-w-60 truncate text-2xs text-muted-foreground @[480px]:inline">
              {call.summary}
            </span>
          )}
          <CallStatus call={call} />
        </span>
      </button>
      <div id={id} hidden={!expanded} className="mt-1 mb-1.5 ml-6">
        {expanded && (
          <div className="flex flex-col gap-1.5">
            <Panel label="参数">{call.input}</Panel>
            {call.output !== null && (
              <Panel
                label="结果"
                className={cn(
                  call.status === 'failed' && 'border-destructive/40',
                )}
              >
                {call.output || '（没有输出）'}
              </Panel>
            )}
          </div>
        )}
      </div>
    </div>
  );
});

function CallStatus({ call }: { call: RawCall }) {
  switch (call.status) {
    case 'running':
      return <Breathing label="运行中" />;
    case 'ok':
      return (
        <Check aria-label="完成" className="size-3.5 text-muted-foreground" />
      );
    case 'failed':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-destructive">
          <X aria-hidden className="size-3.5" />
          失败
        </span>
      );
    case 'interrupted':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-warning">
          <CircleAlert aria-hidden className="size-3.5" />
          没有结果
        </span>
      );
  }
}

function Panel({
  label,
  className,
  children,
}: {
  label: string;
  className?: string;
  children: string;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className={cn(
        'max-h-[calc(320rem/14)] overflow-auto rounded-md border border-border bg-card p-2 font-mono text-xs leading-[1.6] break-words whitespace-pre-wrap',
        className,
      )}
    >
      {children}
    </div>
  );
}

/** 最终结果：成功时一张轻卡片（轮数、用时），失败时红边并写出原因。 */
function ResultView({ step }: { step: Extract<RawStep, { kind: 'result' }> }) {
  const facts = [
    step.turns !== null ? `${step.turns} 轮` : null,
    step.durationMs !== null ? `用时 ${clock(step.durationMs)}` : null,
  ].filter(Boolean);
  return (
    <section
      aria-label={step.ok ? '最终结果' : '没有完成'}
      className={cn(
        'rounded-lg border border-border bg-card px-3 py-2',
        !step.ok && 'border-destructive/40',
      )}
    >
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {step.ok ? (
          <CircleCheck aria-hidden className="size-3.5 text-success" />
        ) : (
          <X aria-hidden className="size-3.5 text-destructive" />
        )}
        <span className="font-medium text-foreground">
          {step.ok ? '最终结果' : `没有完成：${step.subtype || '出错'}`}
        </span>
        {facts.length > 0 && (
          <span className="ml-auto tabular-nums">{facts.join(' · ')}</span>
        )}
      </div>
      {step.text && (
        <div className="mt-1 text-sm leading-[1.6]">
          <Markdown text={step.text} streaming={false} />
        </div>
      )}
    </section>
  );
}

/** 认不出的记录：一行“其他记录”，展开看每一行的原文。 */
function OtherRecords({
  sessionId,
  stepKey,
  lines,
}: {
  sessionId: string;
  stepKey: string;
  lines: readonly RawOther[];
}) {
  const key = `${sessionId}/${stepKey}`;
  const expanded = useUiStore((state) => state.expanded[key] ?? false);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const id = useId();
  const labels = [...new Set(lines.map((line) => line.label))].join('、');
  return (
    <div className="text-xs text-muted-foreground">
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => {
          setExpanded(key, !expanded);
        }}
        className="-ml-1 flex max-w-full min-w-0 items-center gap-1 rounded-sm px-1 py-0.5 text-left hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3 shrink-0 transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <ListCollapse aria-hidden className="size-3.5 shrink-0" />
        <span className="shrink-0">
          其他记录{lines.length > 1 ? ` ${lines.length} 条` : ''}
        </span>
        <span className="min-w-0 truncate font-mono text-2xs opacity-80">
          {labels}
        </span>
      </button>
      <div
        id={id}
        hidden={!expanded}
        className="mt-1 ml-1.5 flex flex-col gap-1.5 border-l-2 border-border pl-3"
      >
        {expanded &&
          lines.map((line) => (
            <div key={line.seq}>
              <div className="font-mono text-2xs">
                #{line.seq} · {line.label}
              </div>
              <Panel label={`第 ${line.seq} 条原文`}>{line.raw}</Panel>
            </div>
          ))}
      </div>
    </div>
  );
}
