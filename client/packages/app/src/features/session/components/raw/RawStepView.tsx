import {
  Check,
  CircleAlert,
  CircleCheck,
  ChevronRight,
  FileText,
  ListCollapse,
  Play,
  Search,
  Square,
  SquarePen,
  SquareTerminal,
  X,
} from 'lucide-react';
import { memo, useId } from 'react';

import type { RawCall, RawOther, RawStep } from '../../model/claude-code';
import { Markdown } from '../transcript/Markdown';
import { Thinking } from '../transcript/Thinking';

import { Breathing } from '@/components/status';
import { harnessText } from '@/lib/delegation';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

export const RawStepView = memo(function RawStepView({
  sessionId,
  step,
  harness = 'claude-code',
}: {
  sessionId: string;
  step: RawStep;
  harness?: string;
}) {
  switch (step.kind) {
    case 'init':
      return (
        <div className="flex h-5 items-center gap-1.5 text-2xs text-muted-foreground">
          <Play aria-hidden className="size-3" />
          <span>
            {harnessText(harness)} 开始{step.model ? ` · ${step.model}` : ''}
          </span>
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

/** 外部 Harness 内置工具的图标；未知的工具用方块。 */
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
  read_file: FileText,
  write_to_file: SquarePen,
  replace_file_content: SquarePen,
  multi_replace_file_content: SquarePen,
  run_command: SquareTerminal,
  find_by_name: Search,
  grep_search: Search,
  list_dir: Search,
  search_web: Search,
  read_url_content: Search,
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
