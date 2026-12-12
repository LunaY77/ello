import {
  BookOpen,
  Check,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  Clock,
  FileText,
  PenLine,
  Search,
  Square,
  SquareTerminal,
  X,
} from 'lucide-react';
import { memo, useId, type ReactNode } from 'react';

import { diffStats } from '../../model/diff';
import type { Step } from '../../model/steps';
import {
  normalizeToolName,
  toolView,
  type BuiltinView,
  type ToolCall,
  type ToolView,
} from '../../model/tool-view';
import { DiffStats } from '../tools/DiffView';
import { ToolBody } from '../tools/ToolBodies';

import { Thinking } from './Thinking';
import type { ProcessNoiseLevel } from './transcript-state';

import { Breathing } from '@/components/status';
import { ApprovalCallCard, approvalIdOf } from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import { useExpanded, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

/** 将毫秒耗时格式化为可读秒/分格式（`<1s`、`18s`、`1m 12s`），对齐冻结微规范 §4.2。 */
function formatTraceDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 1000) return '<1s';
  const totalSeconds = Math.round(ms / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
  }
  const hours = Math.floor(minutes / 60);
  const remMinutes = minutes % 60;
  return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`;
}

export type ProcessStep = Extract<Step, { kind: 'reasoning' | 'tools' }>;

interface ProcessTraceProps {
  sessionId: string;
  traceKey: string;
  steps: readonly ProcessStep[];
  noiseLevel: ProcessNoiseLevel;
  /** 轮次起止耗时（毫秒）；无精确计时时回退展示步数。 */
  durationMs: number | null;
  /** 是否仍在运行中。 */
  live?: boolean;
}

type CategoryKind = 'command' | 'read' | 'search' | 'edit' | 'other';

interface L2Group {
  id: string;
  kind: CategoryKind;
  calls: ToolCall[];
}

function isAskedCall(call: ToolCall): boolean {
  return approvalIdOf(call.metadata) !== null;
}

function isErrorCall(call: ToolCall): boolean {
  const status = toolView(call).status;
  return (
    status === 'failed' ||
    status === 'retry' ||
    status === 'cancelled' ||
    status === 'interrupted'
  );
}

function categoryOf(name: string): CategoryKind {
  const normalized = normalizeToolName(name);
  if (normalized === 'bash' || normalized === 'bash_output') return 'command';
  if (normalized === 'read') return 'read';
  if (normalized === 'glob' || normalized === 'grep') return 'search';
  if (normalized === 'edit' || normalized === 'write') return 'edit';
  return 'other';
}

function defaultToolExpanded(view: ToolView): boolean {
  const builtin = view.builtin;
  if (!builtin?.output) return false;
  if (builtin.name === 'edit') return true;
  if (builtin.name === 'write') {
    return !builtin.output.created && Boolean(builtin.output.patch?.length);
  }
  if (builtin.name === 'bash') return builtin.output.exit_code !== 0;
  return false;
}

/** 把同类别连续或批量常规工具调用折叠为 L2 摘要组（例如 `Ran 3 commands ✓`）；审批与改动单独呈现。 */
function buildL2Groups(calls: readonly ToolCall[]): {
  asked: ToolCall[];
  groups: L2Group[];
} {
  const asked: ToolCall[] = [];
  const buckets = new Map<CategoryKind, ToolCall[]>();
  const order: CategoryKind[] = [];

  for (const call of calls) {
    if (isAskedCall(call)) {
      asked.push(call);
      continue;
    }
    const kind = categoryOf(toolView(call).name);
    let list = buckets.get(kind);
    if (!list) {
      list = [];
      buckets.set(kind, list);
      order.push(kind);
    }
    list.push(call);
  }

  const groups: L2Group[] = order.map((kind) => ({
    id: kind,
    kind,
    calls: buckets.get(kind) ?? [],
  }));

  return { asked, groups };
}

/**
 * 无框 3 级渐进过程展开 + 3 档降噪过滤器（FE-P1-2）：
 * - L1：`Worked for 12s >` 无框单行触发器；
 * - L2：`Ran 3 commands ✓` / `Read 2 files ✓` 分组摘要行；
 * - L3：单条工具/命令输出与 Diff。
 * - `Show all` / `Hide successful` / `Zen` 三档降噪：待处理审批与报错永不隐藏！
 */
export const ProcessTrace = memo(function ProcessTrace({
  sessionId,
  traceKey,
  steps,
  noiseLevel,
  durationMs,
  live = false,
}: ProcessTraceProps) {
  const { t } = useI18n();
  const l1Id = useId();
  const storeKey = `${sessionId}/trace:${traceKey}`;
  const storedL1 = useExpanded(storeKey);
  const setExpanded = useWorkbenchActions().setExpanded;

  const reasoningSteps: Extract<Step, { kind: 'reasoning' }>[] = [];
  const allCalls: ToolCall[] = [];
  for (const step of steps) {
    if (step.kind === 'reasoning') reasoningSteps.push(step);
    else allCalls.push(...step.calls);
  }

  const askedCalls = allCalls.filter(isAskedCall);
  const errorCalls = allCalls.filter(
    (call) => !isAskedCall(call) && isErrorCall(call),
  );
  const routineCalls = allCalls.filter(
    (call) => !isAskedCall(call) && !isErrorCall(call),
  );
  const hasRunningCall = allCalls.some(
    (call) => toolView(call).status === 'running',
  );

  // Zen / Hide successful：待处理审批与报错永不隐藏，直接原位凸显！
  if (noiseLevel === 'zen') {
    if (askedCalls.length === 0 && errorCalls.length === 0) return null;
    return (
      <div
        data-testid="process-trace-critical"
        className="flex flex-col gap-1.5"
      >
        {askedCalls.map((call) => (
          <AskedCallRow key={call.callId} call={call} />
        ))}
        {errorCalls.map((call) => (
          <FramelessToolRow
            key={call.callId}
            sessionId={sessionId}
            call={call}
          />
        ))}
      </div>
    );
  }

  if (noiseLevel === 'hide_successful') {
    const hiddenCount = routineCalls.length + reasoningSteps.length;
    if (askedCalls.length === 0 && errorCalls.length === 0) {
      if (hiddenCount === 0) return null;
      return (
        <div
          data-testid="process-trace-hidden-note"
          className="flex items-center gap-2 text-2xs text-muted-foreground"
        >
          <span>{t('trace.hiddenSteps', { n: hiddenCount })}</span>
        </div>
      );
    }
    return (
      <div
        data-testid="process-trace-filtered"
        className="flex flex-col gap-1.5"
      >
        {askedCalls.map((call) => (
          <AskedCallRow key={call.callId} call={call} />
        ))}
        {errorCalls.map((call) => (
          <FramelessToolRow
            key={call.callId}
            sessionId={sessionId}
            call={call}
          />
        ))}
        {hiddenCount > 0 && (
          <span className="text-2xs text-muted-foreground">
            {t('trace.hiddenSteps', { n: hiddenCount })}
          </span>
        )}
      </div>
    );
  }

  // Show all：若只有审批卡片（无普通工具与思考），直接呈现审批卡，不叠无意义的“完成”汇总。
  if (
    askedCalls.length > 0 &&
    routineCalls.length === 0 &&
    errorCalls.length === 0 &&
    reasoningSteps.length === 0
  ) {
    return (
      <div className="flex flex-col gap-1">
        {askedCalls.map((call) => (
          <AskedCallRow key={call.callId} call={call} />
        ))}
      </div>
    );
  }

  const totalStepsCount =
    reasoningSteps.length + routineCalls.length + errorCalls.length;
  const isLive = live || hasRunningCall;
  // 冻结规范 §4.1：已完成且无错误、无待处理审批的轮次，L1 一律默认收起为 1 行无框摘要
  const defaultOpenL1 =
    isLive || errorCalls.length > 0 || askedCalls.length > 0;
  const l1Open = storedL1 ?? defaultOpenL1;

  const durationText =
    durationMs !== null && Number.isFinite(durationMs) && durationMs >= 0
      ? formatTraceDuration(durationMs)
      : null;
  const l1Label = isLive
    ? durationText
      ? t('trace.workingFor', { duration: durationText })
      : t('trace.working')
    : durationText
      ? t('trace.workedFor', { duration: durationText })
      : t('trace.workedSteps', { count: Math.max(1, totalStepsCount) });

  const { asked, groups } = buildL2Groups(allCalls);

  return (
    <div data-testid="process-trace" className="flex flex-col gap-1">
      {totalStepsCount > 0 && (
        <div>
          <button
            type="button"
            aria-expanded={l1Open}
            aria-controls={l1Id}
            onClick={() => {
              setExpanded(storeKey, !l1Open);
            }}
            className="-ml-1 inline-flex max-w-full items-center gap-1.5 rounded-sm px-1 py-0.5 text-left text-xs text-muted-foreground transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {isLive && <Breathing label={t('trace.working')} />}
            <span className="tabular-nums">{l1Label}</span>
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 shrink-0 transition-transform duration-[150ms]',
                l1Open && 'rotate-90',
              )}
            />
          </button>

          <div
            id={l1Id}
            hidden={!l1Open}
            className="mt-1 ml-1.5 space-y-1 border-l border-border pl-3"
          >
            {l1Open && (
              <>
                {reasoningSteps.map((step) => (
                  <Thinking
                    key={step.key}
                    sessionId={sessionId}
                    stepKey={step.key}
                    text={step.text}
                  />
                ))}
                {groups.map((group) => (
                  <L2CategoryRow
                    key={group.id}
                    sessionId={sessionId}
                    traceKey={traceKey}
                    group={group}
                  />
                ))}
              </>
            )}
          </div>
        </div>
      )}

      {asked.map((call) => (
        <AskedCallRow key={call.callId} call={call} />
      ))}
    </div>
  );
});

function AskedCallRow({ call }: { call: ToolCall }) {
  const approvalId = approvalIdOf(call.metadata);
  if (approvalId === null) return null;
  return (
    <ApprovalCallCard
      approvalId={approvalId}
      tool={call.name}
      args={call.arguments}
    />
  );
}

/** L2 摘要行：同类别 ≥ 2 条且非编辑 Diff 时聚合为无框摘要（如 `Ran 3 commands ✓`），点击展开 L3 工具行与输出。 */
function L2CategoryRow({
  sessionId,
  traceKey,
  group,
}: {
  sessionId: string;
  traceKey: string;
  group: L2Group;
}) {
  const { t } = useI18n();
  const l2Id = useId();
  const shouldGroup = group.calls.length >= 2 && group.kind !== 'edit';
  const groupKey = `${sessionId}/trace-l2:${traceKey}:${group.id}`;
  const stored = useExpanded(groupKey);
  const setExpanded = useWorkbenchActions().setExpanded;

  if (!shouldGroup) {
    return (
      <div className="flex flex-col gap-0.5">
        {group.calls.map((call) => (
          <FramelessToolRow
            key={call.callId}
            sessionId={sessionId}
            call={call}
          />
        ))}
      </div>
    );
  }

  const views = group.calls.map(toolView);
  const failedCount = views.filter(
    (view) => view.status === 'failed' || view.status === 'retry',
  ).length;
  const hasRunning = views.some((view) => view.status === 'running');
  const expanded = stored ?? (failedCount > 0 || hasRunning);

  const label = (() => {
    const n = group.calls.length;
    switch (group.kind) {
      case 'command':
        return n === 1 ? t('trace.ranCommand') : t('trace.ranCommands', { n });
      case 'read':
        return n === 1 ? t('trace.readFile') : t('trace.readFiles', { n });
      case 'search':
        return t('trace.searched', { n });
      case 'edit':
        return t('trace.editedFiles', { n });
      case 'other':
        return t('trace.otherTools', { n });
    }
  })();

  return (
    <div>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={l2Id}
        onClick={() => {
          setExpanded(groupKey, !expanded);
        }}
        className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs text-muted-foreground transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 transition-transform duration-[150ms]',
            expanded && 'rotate-90',
          )}
        />
        <span className="truncate font-medium">{label}</span>
        <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-2">
          {failedCount > 0 && (
            <span className="text-2xs text-destructive">
              {t('trace.failedCount', { n: failedCount })}
            </span>
          )}
          {hasRunning ? (
            <Breathing label={t('trace.working')} />
          ) : (
            failedCount === 0 && (
              <Check aria-hidden className="size-3 text-muted-foreground/65" />
            )
          )}
        </span>
      </button>

      <div
        id={l2Id}
        hidden={!expanded}
        className="mt-0.5 ml-1.5 space-y-1 border-l border-border pl-3"
      >
        {expanded &&
          group.calls.map((call) => (
            <FramelessToolRow
              key={call.callId}
              sessionId={sessionId}
              call={call}
            />
          ))}
      </div>
    </div>
  );
}

const TOOL_ICONS: Record<string, typeof FileText> = {
  read: FileText,
  write: PenLine,
  edit: PenLine,
  bash: SquareTerminal,
  bash_output: SquareTerminal,
  glob: Search,
  grep: Search,
  skill: BookOpen,
  task_status: Clock,
  task_wait: Clock,
  task_cancel: Clock,
};

/** 无框 L2/L3 单条工具行：无卡片包裹，按需展开命令输出或代码 Diff。 */
const FramelessToolRow = memo(function FramelessToolRow({
  sessionId,
  call,
}: {
  sessionId: string;
  call: ToolCall;
}) {
  const { t } = useI18n();
  const view = toolView(call);
  const key = `${sessionId}/tool:${view.id}`;
  const stored = useExpanded(key);
  const setExpanded = useWorkbenchActions().setExpanded;
  const id = useId();
  const body =
    view.status === 'running' || view.status === 'interrupted' ? null : (
      <ToolBody view={view} call={call} />
    );
  const expandable = body !== null;
  const expanded = expandable && (stored ?? defaultToolExpanded(view));
  const normalizedName = normalizeToolName(view.name);
  const Icon = TOOL_ICONS[normalizedName] ?? Square;
  const pathLike =
    normalizedName === 'read' ||
    normalizedName === 'write' ||
    normalizedName === 'edit' ||
    normalizedName === 'bash';
  const bashExitCode =
    view.builtin?.name === 'bash' && view.builtin.output
      ? view.builtin.output.exit_code
      : view.builtin?.name === 'bash_output' && view.builtin.output
        ? view.builtin.output.exit_code
        : null;
  const stats = renderChangeStats(view.builtin, (n) =>
    t('trace.addedLines', { n }),
  );

  const head = (
    <>
      <ChevronRight
        aria-hidden
        className={cn(
          'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[150ms]',
          expanded && 'rotate-90',
          !expandable && 'invisible',
        )}
      />
      <Icon aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
      <span className="shrink-0 font-medium text-muted-foreground">
        {view.title}
      </span>
      <span
        className={cn(
          'min-w-0 truncate font-mono',
          pathLike ? 'text-foreground' : 'text-muted-foreground',
        )}
      >
        {view.subject}
      </span>
      {stats}
      <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
        {bashExitCode !== null ? (
          <span
            className={cn(
              'font-mono text-2xs tabular-nums',
              bashExitCode === 0
                ? 'text-muted-foreground/75'
                : 'text-destructive',
            )}
          >
            exit {bashExitCode}
          </span>
        ) : (
          view.summary && (
            <span className="hidden max-w-60 truncate text-2xs text-muted-foreground @[560px]:inline">
              {view.summary}
            </span>
          )
        )}
        <ToolStatusBadge view={view} />
      </span>
    </>
  );

  return (
    <div className="@container">
      {expandable ? (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => {
            setExpanded(key, !expanded);
          }}
          className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {head}
        </button>
      ) : (
        <div className="flex h-6 w-full min-w-0 items-center gap-1.5 text-xs">
          {head}
        </div>
      )}
      {expandable && (
        <div id={id} hidden={!expanded} className="mt-1 mb-1.5 ml-5">
          {expanded && body}
        </div>
      )}
    </div>
  );
});

function renderChangeStats(
  builtin: BuiltinView | null,
  formatAddedLines: (n: number) => string,
): ReactNode {
  if (!builtin?.output) return null;
  if (builtin.name === 'edit') {
    return <DiffStats {...diffStats(builtin.output.patch)} />;
  }
  if (builtin.name === 'write') {
    if (builtin.output.created) {
      return (
        <span className="shrink-0 font-mono text-xs text-diff-add-fg">
          {formatAddedLines(builtin.output.num_lines)}
        </span>
      );
    }
    if (builtin.output.patch) {
      return <DiffStats {...diffStats(builtin.output.patch)} />;
    }
  }
  return null;
}

function ToolStatusBadge({ view }: { view: ToolView }) {
  const { t } = useI18n();
  switch (view.status) {
    case 'running':
      return (
        <Breathing
          label={
            view.builtin ? t('trace.toolRunning') : t('trace.toolPreparing')
          }
        />
      );
    case 'ok':
      return (
        <Check
          aria-label={t('trace.toolDone')}
          className="size-3 text-muted-foreground/65"
        />
      );
    case 'cancelled':
      return (
        <CircleSlash
          aria-label={t('trace.toolCancelled')}
          className="size-3.5 text-muted-foreground"
        />
      );
    case 'interrupted':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-warning">
          <CircleAlert aria-hidden className="size-3.5" />
          {t('trace.toolInterrupted')}
        </span>
      );
    case 'failed':
    case 'retry':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-[var(--destructive)]">
          <X aria-hidden className="size-3 text-[var(--destructive)]" />
          {t('trace.toolFailed')}
        </span>
      );
  }
}
