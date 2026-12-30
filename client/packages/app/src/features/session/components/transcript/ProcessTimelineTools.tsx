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
  SquareTerminal,
  Wrench,
} from 'lucide-react';
import { memo, useId } from 'react';

import {
  categoryActionKey,
  classifyToolCategory,
  isTimelineToolExpandable,
  type TimelineToolBatchNode,
  type TimelineToolCategory,
  type TimelineToolEntry,
  type TimelineToolGroup,
} from '../../model/process-timeline';
import {
  normalizeToolName,
  toolView,
  type ToolView,
} from '../../model/tool-view';
import { ToolBody } from '../tools/ToolBodies';

import { useI18n } from '@/hooks/use-i18n';
import { useExpanded, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

function resolveToolIcon(name: string, category?: TimelineToolCategory) {
  const normalized = normalizeToolName(name);
  if (normalized === 'skill') return BookOpen;
  if (
    normalized === 'task_status' ||
    normalized === 'task_wait' ||
    normalized === 'task_cancel'
  ) {
    return Clock;
  }
  const cat = category ?? classifyToolCategory(name);
  switch (cat) {
    case 'command':
      return SquareTerminal;
    case 'read':
      return FileText;
    case 'edit':
      return PenLine;
    case 'search':
      return Search;
    case 'other':
      return Wrench;
  }
}

function defaultPersistedToolExpanded(view: ToolView): boolean {
  const builtin = view.builtin;
  if (!builtin?.output) return false;
  if (builtin.name === 'edit') return true;
  if (builtin.name === 'write') {
    return !builtin.output.created && Boolean(builtin.output.patch?.length);
  }
  if (builtin.name === 'bash') return builtin.output.exit_code !== 0;
  return false;
}

/** 单条工具调用行（统一渲染流式工具与落盘可展开工具；全屏无二次呼吸点，运行中用 11px 细环）。 */
export const TimelineToolRow = memo(function TimelineToolRow({
  sessionId,
  tool,
  alignWithGroup = false,
  showChevronSlot = false,
  pausedForApproval = false,
}: {
  sessionId: string;
  tool: TimelineToolEntry;
  /** 是否与同批分组行左缘对齐（保留 11px Chevron 槽使图标严格垂直对齐）。 */
  alignWithGroup?: boolean;
  /** 是否显示左侧 Chevron 占位槽。 */
  showChevronSlot?: boolean;
  /** 当前会话正在等待用户审批高危命令时为 true：停止蓝色旋转动画并显示静态琥珀挂起态。 */
  pausedForApproval?: boolean;
}) {
  const { locale } = useI18n();
  const bodyId = useId();
  const persistedCall = tool.persistedCall;
  const view = persistedCall ? toolView(persistedCall, locale) : null;
  const displayTitle = view?.title ?? tool.title;
  const displaySummary = view ? view.summary : tool.summary;
  const storeKey = `${sessionId}/tool:${tool.id}`;
  const stored = useExpanded(storeKey);
  const setExpanded = useWorkbenchActions().setExpanded;

  const body =
    persistedCall &&
    view &&
    view.status !== 'running' &&
    view.status !== 'interrupted' ? (
      <ToolBody view={view} call={persistedCall} />
    ) : null;
  const expandable = body !== null;
  const expanded =
    expandable &&
    view !== null &&
    (stored ?? defaultPersistedToolExpanded(view));

  const Icon = resolveToolIcon(tool.name, tool.category);
  const isRunning = tool.status === 'running' && !pausedForApproval;
  const isAwaitingApproval = tool.status === 'running' && pausedForApproval;
  const isFailed = tool.failed;
  const hasDiff =
    (tool.diffAdded !== null && tool.diffAdded > 0) ||
    (tool.diffDeleted !== null && tool.diffDeleted > 0);
  const needsChevronSlot = alignWithGroup || showChevronSlot || expandable;

  const rowContent = (
    <>
      {needsChevronSlot &&
        (expandable ? (
          <ChevronRight
            aria-hidden="true"
            className={cn(
              'ello-tl-chevron size-[11px]',
              expanded && 'rotate-90',
            )}
          />
        ) : (
          <span aria-hidden="true" className="size-[11px] shrink-0" />
        ))}
      {isAwaitingApproval ? (
        <span
          aria-hidden="true"
          className="inline-flex size-[13px] shrink-0 items-center justify-center"
        >
          <span className="size-1.5 rounded-full bg-warning-dot" />
        </span>
      ) : (
        <Icon
          aria-hidden="true"
          className={cn(
            'size-[13px] shrink-0',
            isRunning
              ? 'text-running'
              : isFailed
                ? 'text-destructive'
                : 'text-[var(--tl-decor)]',
          )}
        />
      )}
      <span className="ello-tl-tool-verb">{displayTitle}</span>
      {tool.subject && (
        <span className="ello-tl-tool-subject">{tool.subject}</span>
      )}
      <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
        {hasDiff && (
          <span className="inline-flex items-center gap-1.5 font-mono text-[11.5px] tabular-nums">
            {tool.diffAdded !== null && tool.diffAdded > 0 && (
              <span className="text-diff-add-fg">+{tool.diffAdded}</span>
            )}
            {tool.diffDeleted !== null && tool.diffDeleted > 0 && (
              <span className="text-diff-del-fg">-{tool.diffDeleted}</span>
            )}
          </span>
        )}
        {tool.exitCode !== null && tool.exitCode !== 0 && (
          <span className="font-mono text-[11px] text-destructive tabular-nums">
            exit {tool.exitCode}
          </span>
        )}
        <TimelineToolStatusMeta
          tool={tool}
          summary={displaySummary}
          pausedForApproval={pausedForApproval}
        />
      </span>
    </>
  );

  const rowClassName = cn(
    'ello-tl-tool-row',
    isRunning && 'ello-tl-tool-row--running',
    alignWithGroup && 'ello-tl-tool-row--align-group',
  );

  return (
    <div
      data-testid="timeline-tool-row"
      data-tool-outcome={isAwaitingApproval ? 'awaiting_approval' : tool.status}
      data-tool-failed={isFailed ? 'true' : 'false'}
      data-chevron-slot={needsChevronSlot ? 'true' : 'false'}
      className="@container w-full max-w-full min-w-0"
    >
      {expandable ? (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={bodyId}
          onClick={() => {
            setExpanded(storeKey, !expanded);
          }}
          className={cn(
            rowClassName,
            'focus-visible:outline-2 focus-visible:outline-ring',
          )}
        >
          {rowContent}
        </button>
      ) : (
        <div className={rowClassName}>{rowContent}</div>
      )}
      {expandable && expanded && (
        <div id={bodyId} className="mt-1 mb-1.5 ml-5">
          {body}
        </div>
      )}
    </div>
  );
});

function TimelineToolStatusMeta({
  tool,
  summary,
  pausedForApproval = false,
}: {
  tool: TimelineToolEntry;
  summary?: string | null;
  pausedForApproval?: boolean;
}) {
  const { t, pick } = useI18n();
  if (tool.status === 'running' && pausedForApproval) {
    return (
      <span className="inline-flex items-center gap-1 text-2xs text-muted-foreground">
        <span>{pick({ zh: '等待批准', en: 'Awaiting approval' })}</span>
      </span>
    );
  }
  if (tool.status === 'running') {
    return (
      <span className="inline-flex items-center gap-1.5">
        <span className="text-[11px] text-muted-foreground">
          {t('timeline.toolRunning')}
        </span>
        <span aria-hidden="true" className="ello-tl-spinner" />
      </span>
    );
  }
  if (tool.failed) {
    return (
      <span className="inline-flex items-center gap-0.5 text-[11px] font-medium text-destructive">
        {t('timeline.toolFailed')}
      </span>
    );
  }
  if (tool.status === 'cancelled') {
    return (
      <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
        <CircleSlash aria-hidden="true" className="size-3" />
        <span>{summary || t('timeline.toolCancelled')}</span>
      </span>
    );
  }
  if (tool.status === 'interrupted') {
    return (
      <span className="inline-flex items-center gap-0.5 text-[11px] text-warning">
        <CircleAlert aria-hidden="true" className="size-3" />
        {t('timeline.toolInterrupted')}
      </span>
    );
  }
  return (
    <Check
      aria-label={t('timeline.toolDone')}
      className="size-3 text-[var(--tl-decor)]"
    />
  );
}

/** 局部相邻同类非编辑工具分组行（含失败项默认展开；单行与分组左图标严格对齐）。 */
const TimelineToolGroupRow = memo(function TimelineToolGroupRow({
  sessionId,
  timelineKey,
  group,
  pausedForApproval = false,
}: {
  sessionId: string;
  timelineKey: string;
  group: TimelineToolGroup;
  pausedForApproval?: boolean;
}) {
  const { t, pick } = useI18n();
  const groupId = useId();
  const storeKey = `${sessionId}/tl-grp:${timelineKey}:${group.id}`;
  const stored = useExpanded(storeKey);
  const setExpanded = useWorkbenchActions().setExpanded;
  const defaultOpen = group.failedCount > 0 || group.runningCount > 0;
  const open = stored ?? defaultOpen;

  const Icon = resolveToolIcon(group.tools[0]?.name ?? '', group.category);
  const title = t(categoryActionKey(group.category, group.tools.length), {
    n: group.tools.length,
  });
  const previewText =
    group.previewItems.length > 0
      ? group.hasMorePreview
        ? t('timeline.andMore', { items: group.previewItems.join(', ') })
        : group.previewItems.join(', ')
      : '';

  return (
    <div
      data-testid="timeline-tool-group"
      data-group-category={group.category}
      className="w-full max-w-full min-w-0"
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={groupId}
        onClick={() => {
          setExpanded(storeKey, !open);
        }}
        className="ello-tl-group-header ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden="true"
          className={cn('ello-tl-chevron size-[11px]', open && 'rotate-90')}
        />
        <Icon
          aria-hidden="true"
          className={cn(
            'size-[13px] shrink-0',
            group.runningCount > 0
              ? pausedForApproval
                ? 'text-warning'
                : 'text-running'
              : 'text-[var(--tl-decor)]',
          )}
        />
        <span className="ello-tl-group-title">{title}</span>
        {!open && previewText && (
          <span className="ello-tl-group-sub">{previewText}</span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
          {(group.diffAdded > 0 || group.diffDeleted > 0) && (
            <span className="inline-flex items-center gap-1.5 font-mono text-[11.5px] tabular-nums">
              {group.diffAdded > 0 && (
                <span className="text-diff-add-fg">+{group.diffAdded}</span>
              )}
              {group.diffDeleted > 0 && (
                <span className="text-diff-del-fg">-{group.diffDeleted}</span>
              )}
            </span>
          )}
          {group.failedCount > 0 ? (
            <span className="text-[11.5px] font-medium text-destructive tabular-nums">
              {t('timeline.failedCount', { n: group.failedCount })}
            </span>
          ) : group.runningCount > 0 ? (
            pausedForApproval ? (
              <span className="inline-flex items-center gap-1.5">
                <span className="text-2xs text-muted-foreground">
                  {pick({ zh: '等待批准', en: 'Awaiting approval' })}
                </span>
                <span
                  aria-hidden="true"
                  className="size-[6px] rounded-full bg-warning-dot"
                />
              </span>
            ) : (
              <span className="inline-flex items-center gap-1.5">
                <span className="text-[11px] text-muted-foreground">
                  {t('timeline.toolRunning')}
                </span>
                <span aria-hidden="true" className="ello-tl-spinner" />
              </span>
            )
          ) : (
            <Check
              aria-label={t('timeline.toolDone')}
              className="size-3 text-[var(--tl-decor)]"
            />
          )}
        </span>
      </button>

      {open && (
        <div id={groupId} className="ello-tl-group-children">
          {(() => {
            const groupHasExpandable = group.tools.some(
              isTimelineToolExpandable,
            );
            return group.tools.map((tool) => (
              <TimelineToolRow
                key={tool.id}
                sessionId={sessionId}
                tool={tool}
                showChevronSlot={groupHasExpandable}
                pausedForApproval={pausedForApproval}
              />
            ));
          })()}
        </div>
      )}
    </div>
  );
});

/** 连续工具批渲染器：状态 C 使用局部归并条目，状态 D 与活态聚焦窗使用扁平直出；混排时统一保留 11px Chevron 槽保证左图标 deltaX = 0px。 */
export const TimelineToolBatchView = memo(function TimelineToolBatchView({
  sessionId,
  timelineKey,
  batch,
  flat = false,
  pausedForApproval = false,
}: {
  sessionId: string;
  timelineKey: string;
  batch: TimelineToolBatchNode;
  flat?: boolean;
  pausedForApproval?: boolean;
}) {
  const batchHasExpandable = batch.tools.some(isTimelineToolExpandable);

  if (flat) {
    return (
      <div className="ello-tl-tool-batch">
        {batch.tools.map((tool) => (
          <TimelineToolRow
            key={tool.id}
            sessionId={sessionId}
            tool={tool}
            showChevronSlot={batchHasExpandable}
            pausedForApproval={pausedForApproval}
          />
        ))}
      </div>
    );
  }

  return (
    <div className="ello-tl-tool-batch">
      {batch.entries.map((entry) =>
        entry.kind === 'group' ? (
          <TimelineToolGroupRow
            key={entry.id}
            sessionId={sessionId}
            timelineKey={timelineKey}
            group={entry}
            pausedForApproval={pausedForApproval}
          />
        ) : (
          <TimelineToolRow
            key={entry.id}
            sessionId={sessionId}
            tool={entry.tool}
            alignWithGroup={batch.hasGroups}
            showChevronSlot={batch.hasGroups || batchHasExpandable}
            pausedForApproval={pausedForApproval}
          />
        ),
      )}
    </div>
  );
});
