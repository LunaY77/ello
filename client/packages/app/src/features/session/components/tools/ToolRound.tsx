import {
  BookOpen,
  Check,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  Clock,
  FileText,
  Layers,
  PenLine,
  Search,
  Square,
  SquareTerminal,
  X,
} from 'lucide-react';
import { memo, useId, type ReactNode } from 'react';

import { diffStats } from '../../model/diff';
import {
  toolView,
  type BuiltinView,
  type ToolCall,
  type ToolView,
} from '../../model/tool-view';

import { DiffStats } from './DiffView';
import { ToolBody } from './ToolBodies';

import { Breathing } from '@/components/status';
import { ApprovalCallCard, approvalIdOf } from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import { useExpanded, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const GROUP_MIN = 3;

/** 改动类调用：edit 与覆盖已有文件的 write 不进组，显示在组之后。 */
function isMutation(view: ToolView): boolean {
  if (view.name === 'edit') return true;
  if (view.name === 'write')
    return !(view.builtin?.name === 'write' && view.builtin.output?.created);
  return false;
}

/** 被权限校验询问的调用（结果的 `metadata.approval_id`）：显示成审批卡片，不算普通的成功调用，也不并入工具组。 */
function isAsked(call: ToolCall): boolean {
  return approvalIdOf(call.metadata) !== null;
}

interface RoundProps {
  sessionId: string;
  roundKey: string;
  calls: readonly ToolCall[];
}

/** 一个 ToolRound：3 个或更多非改动类调用合并为一个工具组，改动类调用单独显示在组之后。 */
export const ToolRound = memo(function ToolRound({
  sessionId,
  roundKey,
  calls,
}: RoundProps) {
  const plain = calls.filter(
    (call) => !isAsked(call) && !isMutation(toolView(call)),
  );
  const mutations = calls.filter(
    (call) => isAsked(call) || isMutation(toolView(call)),
  );
  if (plain.length >= GROUP_MIN) {
    return (
      <div className="flex flex-col gap-0.5">
        <ToolGroup
          sessionId={sessionId}
          groupKey={`${roundKey}:group`}
          calls={plain}
        />
        {mutations.map((call) => (
          <CallRow key={call.callId} sessionId={sessionId} call={call} />
        ))}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-0.5">
      {calls.map((call) => (
        <CallRow key={call.callId} sessionId={sessionId} call={call} />
      ))}
    </div>
  );
});

/** 一次调用：被询问的是审批卡片，其余是一条工具行。 */
function CallRow({ sessionId, call }: { sessionId: string; call: ToolCall }) {
  const approvalId = approvalIdOf(call.metadata);
  if (approvalId !== null)
    return (
      <ApprovalCallCard
        approvalId={approvalId}
        tool={call.name}
        args={call.arguments}
      />
    );
  return <ToolRow sessionId={sessionId} call={call} />;
}

function ToolGroup({
  sessionId,
  groupKey,
  calls,
}: {
  sessionId: string;
  groupKey: string;
  calls: readonly ToolCall[];
}) {
  const { locale, pick } = useI18n();
  const views = calls.map((call) => toolView(call, locale));
  const key = `${sessionId}/${groupKey}`;
  const expanded = useExpanded(key) ?? false;
  const setExpanded = useWorkbenchActions().setExpanded;
  const id = useId();
  const counts = new Map<string, number>();
  for (const view of views)
    counts.set(view.name, (counts.get(view.name) ?? 0) + 1);
  const failed = views.filter(
    (view) => view.status === 'failed' || view.status === 'retry',
  ).length;
  const running = views.some((view) => view.status === 'running');
  return (
    <div>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => {
          setExpanded(key, !expanded);
        }}
        className="group/tool flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
            expanded && 'rotate-90',
          )}
        />
        <Layers
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="shrink-0 font-medium whitespace-nowrap text-muted-foreground">
          {pick({
            zh: `${views.length} 个工具调用`,
            en:
              views.length === 1 ? '1 tool call' : `${views.length} tool calls`,
          })}
        </span>
        <span className="min-w-0 truncate text-2xs text-muted-foreground">
          {[...counts]
            .map(([name, count]) => (count > 1 ? `${name} ×${count}` : name))
            .join(locale === 'en' ? ', ' : '、')}
        </span>
        <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-2">
          {failed > 0 && (
            <span className="text-2xs whitespace-nowrap text-destructive">
              {pick({ zh: `${failed} 个失败`, en: `${failed} failed` })}
            </span>
          )}
          {running ? (
            <Breathing label={pick({ zh: '运行中', en: 'Running' })} />
          ) : (
            failed === 0 && (
              <Check
                aria-label={pick({ zh: '完成', en: 'Done' })}
                className="size-3 text-muted-foreground/65"
              />
            )
          )}
        </span>
      </button>
      <div
        id={id}
        hidden={!expanded}
        className="mt-0.5 ml-1.5 space-y-1 border-l border-border pl-3"
      >
        {expanded &&
          calls.map((call) => (
            <ToolRow key={call.callId} sessionId={sessionId} call={call} />
          ))}
      </div>
    </div>
  );
}

const ICONS: Record<string, typeof FileText> = {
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

/** 默认展开：edit、覆盖已有文件的 write、失败的 bash。 */
function defaultExpanded(view: ToolView): boolean {
  const builtin = view.builtin;
  if (!builtin || !builtin.output) return false;
  if (builtin.name === 'edit') return true;
  if (builtin.name === 'write')
    return !builtin.output.created && Boolean(builtin.output.patch?.length);
  if (builtin.name === 'bash') return builtin.output.exit_code !== 0;
  return false;
}

/** 一条 24px 的工具行：做了什么、成功没有；细节按需展开。 */
const ToolRow = memo(function ToolRow({
  sessionId,
  call,
}: {
  sessionId: string;
  call: ToolCall;
}) {
  const { locale, pick } = useI18n();
  const view = toolView(call, locale);
  const key = `${sessionId}/tool:${view.id}`;
  const stored = useExpanded(key);
  const setExpanded = useWorkbenchActions().setExpanded;
  const id = useId();
  const body =
    view.status === 'running' || view.status === 'interrupted' ? null : (
      <ToolBody view={view} call={call} />
    );
  const expandable = body !== null;
  const expanded = expandable && (stored ?? defaultExpanded(view));
  const Icon = ICONS[view.name] ?? Square;
  const pathLike =
    view.name === 'read' || view.name === 'write' || view.name === 'edit';
  const stats = changeStats(view.builtin, pick);
  const head = (
    <>
      <ChevronRight
        aria-hidden
        className={cn(
          'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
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
        {view.summary && (
          <span className="hidden max-w-60 truncate text-2xs text-muted-foreground @[560px]:inline">
            {view.summary}
          </span>
        )}
        <ToolStatus view={view} />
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
          className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs focus-visible:outline-2 focus-visible:outline-ring"
        >
          {head}
        </button>
      ) : (
        <div className="flex h-6 w-full min-w-0 items-center gap-1.5 text-xs">
          {head}
        </div>
      )}
      {expandable && (
        <div id={id} hidden={!expanded} className="mt-1 mb-1.5 ml-6">
          {expanded && body}
        </div>
      )}
    </div>
  );
});

function changeStats(
  builtin: BuiltinView | null,
  pick: (value: { zh: string; en: string }) => string,
): ReactNode {
  if (!builtin?.output) return null;
  if (builtin.name === 'edit') {
    return <DiffStats {...diffStats(builtin.output.patch)} />;
  }
  if (builtin.name === 'write') {
    if (builtin.output.created)
      return (
        <span className="shrink-0 font-mono text-xs whitespace-nowrap text-diff-add-fg">
          {pick({
            zh: `+${builtin.output.num_lines} 行`,
            en:
              builtin.output.num_lines === 1
                ? '+1 line'
                : `+${builtin.output.num_lines} lines`,
          })}
        </span>
      );
    if (builtin.output.patch)
      return <DiffStats {...diffStats(builtin.output.patch)} />;
  }
  return null;
}

function ToolStatus({ view }: { view: ToolView }) {
  const { pick } = useI18n();
  switch (view.status) {
    case 'running':
      return (
        <Breathing
          label={
            view.builtin
              ? pick({ zh: '运行中', en: 'Running' })
              : pick({ zh: '准备中', en: 'Preparing' })
          }
        />
      );
    case 'ok':
      return (
        <Check
          aria-label={pick({ zh: '完成', en: 'Done' })}
          className="size-3 text-muted-foreground/65"
        />
      );
    case 'cancelled':
      return (
        <CircleSlash
          aria-label={pick({ zh: '已取消', en: 'Cancelled' })}
          className="size-3.5 text-muted-foreground"
        />
      );
    case 'interrupted':
      return (
        <span className="flex items-center gap-0.5 text-2xs whitespace-nowrap text-warning">
          <CircleAlert aria-hidden className="size-3.5" />
          {pick({ zh: '被打断', en: 'Interrupted' })}
        </span>
      );
    case 'failed':
    case 'retry':
      return (
        <span className="flex items-center gap-0.5 text-2xs whitespace-nowrap text-[var(--destructive)]">
          <X aria-hidden className="size-3 text-[var(--destructive)]" />
          {pick({ zh: '失败', en: 'Failed' })}
        </span>
      );
  }
}
