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
import { memo, useId, useState, type ReactNode } from 'react';

import { diffStats, type Hunk } from '../../model/diff';
import {
  outputText,
  toolView,
  type BuiltinView,
  type ToolCall,
  type ToolView,
} from '../../model/tool-view';

import { DiffStats, DiffView } from './DiffView';

import { Breathing } from '@/components/status';
import { ApprovalCallCard, approvalIdOf } from '@/features/approvals';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const GROUP_MIN = 3;
const OUTPUT_LINES = 20;

/** 改动类调用：edit 与覆盖已有文件的 write 不进组，显示在组之后。 */
function isMutation(view: ToolView): boolean {
  if (view.name === 'edit') return true;
  if (view.name === 'write')
    return !(view.builtin?.name === 'write' && view.builtin.output?.created);
  return false;
}

/** 被许可闸询问的调用（结果的 `metadata.approval_id`）：显示成审批卡片，不算普通的成功调用，也不并入工具组。 */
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
  const top = calls;
  const plain = top.filter(
    (call) => !isAsked(call) && !isMutation(toolView(call)),
  );
  const mutations = top.filter(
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
      {top.map((call) => (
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
  const views = calls.map(toolView);
  const key = `${sessionId}/${groupKey}`;
  const expanded = useUiStore((state) => state.expanded[key] ?? false);
  const setExpanded = useUiStore((state) => state.setExpanded);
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
        onClick={() => setExpanded(key, !expanded)}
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
        <span className="shrink-0 font-medium text-muted-foreground">
          {views.length} 个工具调用
        </span>
        <span className="min-w-0 truncate text-2xs text-muted-foreground">
          {[...counts]
            .map(([name, count]) => (count > 1 ? `${name} ×${count}` : name))
            .join('、')}
        </span>
        <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-2">
          {failed > 0 && (
            <span className="text-2xs text-destructive">{failed} 个失败</span>
          )}
          {running ? (
            <Breathing label="运行中" />
          ) : (
            failed === 0 && (
              <Check
                aria-label="完成"
                className="size-3.5 text-muted-foreground"
              />
            )
          )}
        </span>
      </button>
      <div
        id={id}
        hidden={!expanded}
        className="mt-0.5 ml-[5px] border-l border-border pl-3"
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
  const view = toolView(call);
  const key = `${sessionId}/tool:${view.id}`;
  const stored = useUiStore((state) => state.expanded[key]);
  const setExpanded = useUiStore((state) => state.setExpanded);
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
  const stats = changeStats(view.builtin);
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
          onClick={() => setExpanded(key, !expanded)}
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

function changeStats(builtin: BuiltinView | null): ReactNode {
  if (!builtin?.output) return null;
  if (builtin.name === 'edit') {
    const stats = diffStats(builtin.output.patch as Hunk[]);
    return <DiffStats {...stats} />;
  }
  if (builtin.name === 'write') {
    if (builtin.output.created)
      return (
        <span className="shrink-0 font-mono text-xs text-diff-add-fg">
          +{builtin.output.num_lines} 行
        </span>
      );
    if (builtin.output.patch)
      return <DiffStats {...diffStats(builtin.output.patch as Hunk[])} />;
  }
  return null;
}

function ToolStatus({ view }: { view: ToolView }) {
  switch (view.status) {
    case 'running':
      return <Breathing label={view.builtin ? '运行中' : '准备中'} />;
    case 'ok':
      return (
        <Check aria-label="完成" className="size-3.5 text-muted-foreground" />
      );
    case 'cancelled':
      return (
        <CircleSlash
          aria-label="已取消"
          className="size-3.5 text-muted-foreground"
        />
      );
    case 'interrupted':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-warning">
          <CircleAlert aria-hidden className="size-3.5" />
          被打断
        </span>
      );
    case 'failed':
    case 'retry':
      return (
        <span className="flex items-center gap-0.5 text-2xs text-destructive">
          <X aria-hidden className="size-3.5" />
          失败
        </span>
      );
  }
}

function Panel({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        'max-h-[calc(320rem/14)] overflow-auto rounded-md border border-border bg-card p-2 font-mono text-xs leading-[1.6]',
        className,
      )}
    >
      {children}
    </div>
  );
}

/** 展开内容：内置工具按工具名渲染；其余走通用渲染（参数与结果），永不报错。 */
function ToolBody({
  view,
  call,
}: {
  view: ToolView;
  call: ToolCall;
}): ReactNode {
  const builtin = view.builtin;
  if (builtin?.output) {
    switch (builtin.name) {
      case 'edit':
        return (
          <DiffView
            path={builtin.output.path}
            hunks={builtin.output.patch as Hunk[]}
          />
        );
      case 'write':
        if (builtin.output.patch && !builtin.output.created) {
          return (
            <DiffView
              path={builtin.output.path}
              hunks={builtin.output.patch as Hunk[]}
            />
          );
        }
        return (
          <NewFile
            content={builtin.input.content}
            total={builtin.output.num_lines}
          />
        );
      case 'read':
        return (
          <Panel>
            <div>{builtin.output.path}</div>
            <div className="text-muted-foreground">
              {builtin.output.media_type
                ? `图片 · ${builtin.output.media_type}`
                : `第 ${builtin.output.start_line}–${builtin.output.start_line + Math.max(0, builtin.output.num_lines - 1)} 行，共 ${builtin.output.total_lines} 行`}
            </div>
          </Panel>
        );
      case 'bash':
        return (
          <BashBody
            command={builtin.input.command}
            stdout={builtin.output.stdout}
            stderr={builtin.output.stderr}
            exitCode={builtin.output.exit_code}
          />
        );
      case 'bash_output':
        return (
          <Panel className="whitespace-pre">
            {builtin.output.output || '（没有新输出）'}
          </Panel>
        );
      case 'glob':
        return (
          <Panel>
            {builtin.output.paths.slice(0, OUTPUT_LINES).map((path) => (
              <div key={path}>{path}</div>
            ))}
            {builtin.output.total > OUTPUT_LINES && (
              <div className="text-muted-foreground">
                共 {builtin.output.total} 个
              </div>
            )}
          </Panel>
        );
      case 'grep':
        return <GrepBody output={builtin.output} />;
      case 'skill':
        return (
          <Panel>{`${builtin.input.skill} · ${builtin.output.level === 'project' ? '项目级' : '用户级'}`}</Panel>
        );
      case 'task_status':
      case 'task_cancel':
        return (
          <Panel>{`${builtin.output.task_id} · ${builtin.output.status}`}</Panel>
        );
      case 'task_wait':
        return (
          <Panel className="whitespace-pre-wrap">
            {`${builtin.output.task_id} · ${builtin.output.status}`}
            {builtin.output.content ? `\n\n${builtin.output.content}` : ''}
          </Panel>
        );
      default:
        break;
    }
  }
  return <GenericBody view={view} call={call} />;
}

function NewFile({ content, total }: { content: string; total: number }) {
  const lines = content.split('\n');
  return (
    <Panel className="whitespace-pre">
      {lines.slice(0, OUTPUT_LINES).join('\n')}
      {total > OUTPUT_LINES && (
        <div className="mt-1 text-muted-foreground">共 {total} 行</div>
      )}
    </Panel>
  );
}

function Clipped({
  text,
  label,
  tone,
}: {
  text: string;
  label?: string;
  tone?: 'error';
}) {
  const [all, setAll] = useState(false);
  const lines = text.replace(/\n$/, '').split('\n');
  const shown = all ? lines : lines.slice(0, OUTPUT_LINES);
  return (
    <div>
      {label && (
        <div
          className={cn(
            'mb-0.5 font-sans text-2xs font-medium',
            tone === 'error' ? 'text-destructive' : 'text-muted-foreground',
          )}
        >
          {label}
        </div>
      )}
      <div className="whitespace-pre">{shown.join('\n')}</div>
      {lines.length > OUTPUT_LINES && (
        <button
          type="button"
          onClick={() => setAll(!all)}
          className="mt-1 font-sans text-2xs text-link underline underline-offset-2"
        >
          {all ? '收起' : `显示全部（${lines.length} 行）`}
        </button>
      )}
    </div>
  );
}

function BashBody({
  command,
  stdout,
  stderr,
  exitCode,
}: {
  command: string;
  stdout: string;
  stderr: string;
  exitCode: number;
}) {
  return (
    <Panel className="flex flex-col gap-2">
      <div className="whitespace-pre-wrap">
        <span className="text-muted-foreground select-none">$ </span>
        {command}
      </div>
      {stdout && <Clipped text={stdout} />}
      {stderr && <Clipped text={stderr} label="stderr" tone="error" />}
      {exitCode !== 0 && (
        <div className="font-sans text-2xs text-destructive">
          退出码 {exitCode}
        </div>
      )}
    </Panel>
  );
}

function GrepBody({
  output,
}: {
  output: NonNullable<Extract<BuiltinView, { name: 'grep' }>['output']>;
}) {
  if ('lines' in output) {
    return (
      <Panel>
        {output.lines.slice(0, OUTPUT_LINES).map((line, index) => (
          <div key={index} className="whitespace-pre">
            <span className="text-muted-foreground">
              {line.path}:{line.line}
              {line.is_match ? ':' : '-'}
            </span>{' '}
            <span className={cn(line.is_match && 'font-semibold')}>
              {line.text}
            </span>
          </div>
        ))}
      </Panel>
    );
  }
  if ('counts' in output) {
    return (
      <Panel>
        {output.counts.slice(0, OUTPUT_LINES).map((count) => (
          <div key={count.path}>
            {count.path}{' '}
            <span className="text-muted-foreground">×{count.count}</span>
          </div>
        ))}
      </Panel>
    );
  }
  return (
    <Panel>
      {output.paths.slice(0, OUTPUT_LINES).map((path) => (
        <div key={path}>{path}</div>
      ))}
      {output.total > OUTPUT_LINES && (
        <div className="text-muted-foreground">共 {output.total} 个文件</div>
      )}
    </Panel>
  );
}

const GENERIC_LINES = 40;

function GenericBody({ view, call }: { view: ToolView; call: ToolCall }) {
  const args = call.arguments;
  let pretty = args;
  try {
    pretty = JSON.stringify(JSON.parse(args || '{}'), null, 2);
  } catch {
    // 参数不是合法 JSON（例如模型输出被截断）：原样显示。
  }
  const clip = (text: string) =>
    text.split('\n').slice(0, GENERIC_LINES).join('\n');
  return (
    <Panel className="flex flex-col gap-2">
      <div>
        <div className="mb-0.5 font-sans text-2xs font-medium text-muted-foreground">
          参数
        </div>
        <div className="whitespace-pre-wrap">{clip(pretty)}</div>
      </div>
      <div>
        <div
          className={cn(
            'mb-0.5 font-sans text-2xs font-medium',
            view.error ? 'text-destructive' : 'text-muted-foreground',
          )}
        >
          结果
        </div>
        <div className="whitespace-pre-wrap">
          {view.error
            ? `${view.error.message}${view.error.code ? `（${view.error.code}）` : ''}`
            : clip(outputText(call.output))}
        </div>
      </div>
    </Panel>
  );
}
