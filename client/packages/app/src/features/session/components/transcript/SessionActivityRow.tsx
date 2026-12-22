import { ChevronRight, GitFork, MessageSquare, Send } from 'lucide-react';
import { memo, useId, useState, type ReactNode } from 'react';
import { Link } from 'react-router';

import type { SessionActivityStep } from '../../model/step-types';

import { CollapsibleRegion } from '@/components/motion';
import {
  BotItemStatusIcon,
  Breathing,
  type BotItemStatus,
} from '@/components/status';
import { paths } from '@/config/paths';
import { useBots } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';
import { formatRowTime } from '@/utils/format';

/** 单色 GitHub 图标（无硬编码色值，严格继承 `currentColor`）。 */
function GitHubMark({ className }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
      className={cn('size-[13.5px] shrink-0 opacity-80', className)}
    >
      <path d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z" />
    </svg>
  );
}

/** 纸飞机 + 列表微组合图标（用于 `N updates` 聚合折叠头，与定稿效果图 1:1 对齐）。 */
function UpdatesStackIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className="size-[15px] shrink-0 text-muted-foreground/80"
    >
      <path d="M2 7.5 11.5 3 8.8 12.5 7 9.2 2 7.5Z" />
      <path d="M14 6h7" />
      <path d="M14 11.5h7" />
      <path d="M14 17h5" />
    </svg>
  );
}

function mapWorkItemStatusIcon(rawState: string | null): BotItemStatus {
  switch (rawState?.toLowerCase()) {
    case 'planned':
      return 'planned';
    case 'needs_you':
      return 'needs_you';
    case 'waiting':
      return 'waiting';
    case 'done':
    case 'completed':
      return 'done';
    case 'cancelled':
    case 'canceled':
      return 'canceled';
    default:
      return 'in_progress';
  }
}

function formatWorkItemStateLabel(
  rawState: string | null,
  pick: (labels: { zh: string; en: string }) => string,
): string {
  switch (rawState?.toLowerCase()) {
    case 'planned':
      return pick({ zh: '已规划', en: 'Planned' });
    case 'needs_you':
      return pick({ zh: '待你处理', en: 'Needs you' });
    case 'waiting':
      return pick({ zh: '等待中', en: 'Waiting' });
    case 'done':
    case 'completed':
      return pick({ zh: '已完成', en: 'Done' });
    case 'cancelled':
    case 'canceled':
      return pick({ zh: '已取消', en: 'Cancelled' });
    default:
      return pick({ zh: '进行中', en: 'In progress' });
  }
}

/** 格式化 GitHub Watch 实体标签（确保以 `PR <owner/repo#n>` 呈现，避免重复前缀）。 */
function formatWatchSubject(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return 'PR';
  if (/^PR\s+/i.test(trimmed)) return trimmed;
  return `PR ${trimmed}`;
}

/** 归一化活动摘要文本，用于识别与 `verb + subject_label` 语义重复的冗余后缀。 */
function normalizeActivityToken(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[·•:|()[\]]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

/**
 * 过滤空摘要或与行首 `verb + subject_label` 语义重复的尾随摘要：
 * 例如 `Watching · PR owner/repo` 不再重复拼接 `· Watching PR owner/repo`
 * 或 `· PR owner/repo (running)`。
 */
function resolveVisibleActivitySummary(
  step: SessionActivityStep,
  verbPrefix: string | null,
  displaySubject: string,
): string | null {
  const trimmed = step.summary.trim();
  if (!trimmed) return null;

  const normSummary = normalizeActivityToken(trimmed);
  if (!normSummary) return null;

  const normSubject = normalizeActivityToken(displaySubject);
  const normVerb = verbPrefix ? normalizeActivityToken(verbPrefix) : '';
  const normCombined = normalizeActivityToken(
    `${verbPrefix ?? ''} ${displaySubject}`,
  );
  const normSubjectWithState = step.state
    ? normalizeActivityToken(`${displaySubject} ${step.state}`)
    : '';

  if (
    normSummary === normSubject ||
    normSummary === normCombined ||
    (normSubjectWithState && normSummary === normSubjectWithState)
  ) {
    return null;
  }

  if (step.verb === 'watch_armed') {
    const bareSubject = normSubject.replace(/^pr\s+/, '');
    if (
      normSummary === 'watching' ||
      normSummary === `watching ${bareSubject}` ||
      normSummary === `watching pr ${bareSubject}`
    ) {
      return null;
    }
  }

  if (step.verb === 'watch_cancelled') {
    const bareSubject = normSubject.replace(/^pr\s+/, '');
    if (
      normSummary === 'watch cancelled' ||
      normSummary === 'watch canceled' ||
      normSummary === 'cancelled' ||
      normSummary === 'canceled' ||
      normSummary === `cancelled ${bareSubject}` ||
      normSummary === `canceled ${bareSubject}` ||
      normSummary === `cancelled pr ${bareSubject}` ||
      normSummary === `canceled pr ${bareSubject}`
    ) {
      return null;
    }
  }

  if (normVerb && normSummary === normVerb) {
    return null;
  }
  return trimmed;
}

/** 提取 `N updates` 聚合折叠头尾部展示的最新一条事件单行摘要。 */
function formatActivityLatestSummary(
  step: SessionActivityStep,
  pick: (labels: { zh: string; en: string }) => string,
): string {
  if (step.verb === 'commented') {
    const verbLabel = pick({ zh: '评论了', en: 'Commented on' });
    const visible = resolveVisibleActivitySummary(
      step,
      verbLabel,
      step.subjectLabel,
    );
    return visible
      ? `${verbLabel} ${step.subjectLabel} · ${visible}`
      : `${verbLabel} ${step.subjectLabel}`;
  }
  if (step.verb === 'item_updated' || step.domain === 'work_item') {
    const stateLabel = formatWorkItemStateLabel(step.state, pick);
    return `${step.subjectLabel} · ${stateLabel}`;
  }
  const cleanName = step.subjectLabel.replace(/^@+/, '').trim();
  switch (step.verb) {
    case 'asked': {
      const visible = resolveVisibleActivitySummary(step, 'Asked', cleanName);
      return visible ? `Asked ${cleanName} · ${visible}` : `Asked ${cleanName}`;
    }
    case 'handed': {
      const visible = resolveVisibleActivitySummary(
        step,
        'Handed to',
        cleanName,
      );
      return visible
        ? `Handed to ${cleanName} · ${visible}`
        : `Handed to ${cleanName}`;
    }
    case 'spawned': {
      const visible = resolveVisibleActivitySummary(step, 'Spawned', cleanName);
      return visible
        ? `Spawned ${cleanName} · ${visible}`
        : `Spawned ${cleanName}`;
    }
    case 'watch_armed':
      return `Watching · ${formatWatchSubject(step.subjectLabel)}`;
    case 'watch_over': {
      const watchSubject = formatWatchSubject(step.subjectLabel);
      const visible = resolveVisibleActivitySummary(
        step,
        'Wait over ·',
        watchSubject,
      );
      return visible
        ? `Wait over · ${watchSubject} · ${visible}`
        : `Wait over · ${watchSubject}`;
    }
    case 'watch_cancelled':
      return `Cancelled · ${formatWatchSubject(step.subjectLabel)}`;
  }
}

/** 渲染图标右下角 6px 微型状态角标（描边与 `--background` 镂空隔离）。 */
function MicroCornerBadge({ state }: { state: string | null }) {
  const normalized = state?.toLowerCase() ?? '';
  if (!normalized) return null;
  if (normalized === 'in_progress' || normalized === 'pending') {
    return (
      <span
        aria-hidden="true"
        className="absolute -right-0.5 -bottom-0.5 inline-flex size-[7px] items-center justify-center rounded-full bg-background"
      >
        <svg viewBox="0 0 10 10" className="size-[6px]">
          <circle
            cx={5}
            cy={5}
            r={3.6}
            fill="none"
            stroke="var(--warning-dot)"
            strokeWidth={1.8}
          />
          <path d="M5 1.4 A3.6 3.6 0 0 1 5 8.6 Z" fill="var(--warning-dot)" />
        </svg>
      </span>
    );
  }
  if (normalized === 'running') {
    return (
      <span
        aria-hidden="true"
        className="absolute -right-0.5 -bottom-0.5 inline-flex size-[7px] items-center justify-center rounded-full bg-background"
      >
        <span className="size-[5px] rounded-full bg-running" />
      </span>
    );
  }
  if (
    normalized === 'done' ||
    normalized === 'completed' ||
    normalized === 'passed' ||
    normalized === 'resolved'
  ) {
    return (
      <span
        aria-hidden="true"
        className="absolute -right-0.5 -bottom-0.5 inline-flex size-[7px] items-center justify-center rounded-full bg-background"
      >
        <span className="size-[5px] rounded-full bg-success" />
      </span>
    );
  }
  return null;
}

function openWorkItemSidebar(workItemId: string): void {
  getPrefsActions().setRightPanelOpen(true);
  const wb = getWorkbenchActions();
  wb.setActiveTab('info');
  wb.setInspectorTab('home');
  wb.setBotDrill(null);
  wb.selectInbox(null);
  wb.selectItem(workItemId);
}

/**
 * 统一无框单行会话活动事件行（覆盖 6+1 类事件，严格遵循规范 §4.1–§4.4）：
 * - 零卡片边框、零背景色块、零 `@` 前缀；
 * - 无障碍兄弟分层：`absolute inset-0` 背景交互按钮 + 前景 `pointer-events-none` / 实体链接 `pointer-events-auto`，`axe-core` 0 违规。
 */
export const SessionActivityStreamRow = memo(function SessionActivityStreamRow({
  step,
  nestedInRail = false,
  defaultExpanded = false,
}: {
  step: SessionActivityStep;
  nestedInRail?: boolean;
  defaultExpanded?: boolean;
}) {
  const { locale, pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const drawerId = useId();
  const { bots } = useBots({ include_paused: true });

  const isWorkItemComment = step.verb === 'commented';
  const isWorkItem =
    step.verb === 'item_updated' ||
    isWorkItemComment ||
    step.domain === 'work_item';
  const isWorkItemStatus = isWorkItem && !isWorkItemComment;
  const isWatch =
    step.verb === 'watch_armed' ||
    step.verb === 'watch_over' ||
    step.verb === 'watch_cancelled' ||
    step.domain === 'watch';
  const cleanSubject = isWatch
    ? formatWatchSubject(step.subjectLabel)
    : step.subjectLabel.replace(/^@+/, '').trim() || step.entityId;

  const matchedBot =
    !isWorkItem && !isWatch
      ? bots.find(
          (b) =>
            b.id === cleanSubject ||
            b.name.toLowerCase() === cleanSubject.toLowerCase(),
        )
      : undefined;
  const displaySubject = matchedBot ? matchedBot.name : cleanSubject;

  const workItemTargetId =
    step.targetKind === 'work_item' || isWorkItem
      ? (step.targetId ?? step.entityId)
      : null;
  const sessionHref =
    step.targetKind === 'session' && step.targetId
      ? paths.session.getHref(step.targetId)
      : matchedBot
        ? paths.bot.getHref(matchedBot.id)
        : null;
  const externalUrl =
    step.targetKind === 'url' &&
    step.targetId &&
    /^https?:\/\//i.test(step.targetId)
      ? step.targetId
      : null;
  const watchPrRef =
    isWatch && !externalUrl
      ? (step.targetId ?? step.entityId).replace(/^PR\s+/i, '').trim()
      : null;

  const detailText =
    step.detailBody && step.detailBody.trim() !== displaySubject
      ? step.detailBody.trim()
      : null;
  const canExpandDrawer = Boolean(detailText) && !isWorkItem;
  const timeLabel = formatRowTime(step.at, locale);
  const isSwarmRunning =
    step.verb === 'spawned' &&
    (step.state === 'running' || step.state === 'in_progress');

  const entityClass =
    'pointer-events-auto cursor-pointer rounded-[3px] font-medium text-foreground underline-offset-[3px] hover:underline focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring';

  let entityNode: ReactNode;
  if (workItemTargetId) {
    entityNode = (
      <button
        type="button"
        data-testid="activity-entity-work-item"
        onClick={() => {
          openWorkItemSidebar(workItemTargetId);
        }}
        className={cn(entityClass, 'min-w-0 truncate text-left')}
      >
        {displaySubject}
      </button>
    );
  } else if (sessionHref) {
    entityNode = (
      <Link
        to={sessionHref}
        data-testid="activity-entity-session"
        className={cn(entityClass, 'shrink-0')}
      >
        {displaySubject}
      </Link>
    );
  } else if (externalUrl) {
    entityNode = (
      <a
        href={externalUrl}
        target="_blank"
        rel="noopener noreferrer"
        data-testid="activity-entity-url"
        className={cn(entityClass, 'shrink-0')}
      >
        {displaySubject}
      </a>
    );
  } else if (watchPrRef) {
    entityNode = (
      <button
        type="button"
        data-testid="activity-entity-pr"
        onClick={() => {
          getWorkbenchActions().openPanelTab({
            id: `pr:${watchPrRef}`,
            kind: 'pr',
            pr: watchPrRef,
          });
        }}
        className={cn(entityClass, 'shrink-0')}
      >
        {displaySubject}
      </button>
    );
  } else {
    entityNode = (
      <span
        data-testid="activity-entity-text"
        className={cn(
          'font-medium text-foreground',
          isWorkItem ? 'min-w-0 truncate' : 'shrink-0',
        )}
      >
        {displaySubject}
      </span>
    );
  }

  let leadingIcon: ReactNode;
  if (isWorkItemComment) {
    leadingIcon = (
      <span className="relative inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground/75">
        <MessageSquare aria-hidden className="size-[13px]" strokeWidth={1.8} />
      </span>
    );
  } else if (isWorkItemStatus) {
    leadingIcon = (
      <BotItemStatusIcon
        status={mapWorkItemStatusIcon(step.state)}
        className="size-[13px]"
      />
    );
  } else if (step.verb === 'spawned') {
    leadingIcon = (
      <span className="relative inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground/75">
        <GitFork aria-hidden className="size-[13px]" strokeWidth={1.8} />
        <MicroCornerBadge state={nestedInRail ? step.state : null} />
      </span>
    );
  } else if (isWatch) {
    leadingIcon = (
      <span className="relative inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground/80">
        <GitHubMark />
        <MicroCornerBadge
          state={
            nestedInRail
              ? (step.state ?? (step.verb === 'watch_over' ? 'done' : null))
              : null
          }
        />
      </span>
    );
  } else {
    leadingIcon = (
      <span className="relative inline-flex size-[15px] shrink-0 items-center justify-center text-muted-foreground/75">
        <Send aria-hidden className="size-[13px]" strokeWidth={1.8} />
        <MicroCornerBadge state={nestedInRail ? step.state : null} />
      </span>
    );
  }

  let verbPrefix: string | null = null;
  switch (step.verb) {
    case 'asked':
      verbPrefix = 'Asked';
      break;
    case 'commented':
      verbPrefix = pick({ zh: '评论了', en: 'Commented on' });
      break;
    case 'handed':
      verbPrefix = 'Handed to';
      break;
    case 'spawned':
      verbPrefix = 'Spawned';
      break;
    case 'watch_armed':
      verbPrefix = 'Watching ·';
      break;
    case 'watch_over':
      verbPrefix = 'Wait over ·';
      break;
    case 'watch_cancelled':
      verbPrefix = 'Cancelled ·';
      break;
    case 'item_updated':
      verbPrefix = null;
      break;
  }

  const workItemStateLabel = isWorkItemStatus
    ? formatWorkItemStateLabel(step.state, pick)
    : null;
  const visibleSummary = isWorkItemStatus
    ? null
    : resolveVisibleActivitySummary(step, verbPrefix, displaySubject);

  return (
    <div
      data-testid="session-activity-row"
      data-activity-domain={step.domain}
      data-activity-verb={step.verb}
      className="flex flex-col"
    >
      <div
        className={cn(
          'group/act relative flex min-h-[28px] items-center gap-1.5 rounded-[7px] py-0.5 text-[13.5px] leading-[1.5] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.04]',
          nestedInRail ? '-mx-1.5 px-1.5' : '-mx-1.5 px-2',
        )}
      >
        {canExpandDrawer ? (
          <button
            type="button"
            data-testid="activity-row-toggle"
            aria-expanded={expanded}
            aria-controls={drawerId}
            aria-label={pick({
              zh: `${expanded ? '收起' : '展开'} ${displaySubject} 详情`,
              en: `${expanded ? 'Collapse' : 'Expand'} ${displaySubject} details`,
            })}
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
            className="absolute inset-0 z-[1] cursor-pointer rounded-[7px] outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
        ) : null}

        <span className="pointer-events-none relative z-[2] flex min-w-0 flex-1 items-center gap-1.5">
          {leadingIcon}
          {verbPrefix && (
            <span data-testid="activity-verb" className="shrink-0">
              {verbPrefix}
            </span>
          )}
          {entityNode}
          {workItemStateLabel ? (
            <>
              <span aria-hidden className="shrink-0 opacity-60">
                ·
              </span>
              <span className="shrink-0 text-muted-foreground">
                {workItemStateLabel}
              </span>
            </>
          ) : visibleSummary ? (
            <span
              data-testid="activity-summary"
              title={visibleSummary}
              className="min-w-0 flex-1 truncate"
            >
              · {visibleSummary}
            </span>
          ) : null}
        </span>

        {isSwarmRunning ? (
          <span
            data-testid="activity-swarm-running"
            className="pointer-events-none relative z-[2] ml-auto inline-flex shrink-0 items-center gap-1.5 pl-2 text-[11.5px] text-muted-foreground"
          >
            <Breathing />
            <span>{pick({ zh: '运行中', en: 'Running' })}</span>
          </span>
        ) : (
          (canExpandDrawer || timeLabel) && (
            <span
              className={cn(
                'pointer-events-none relative z-[2] ml-auto flex shrink-0 items-center gap-1.5 pl-2.5 transition-opacity duration-[120ms]',
                expanded
                  ? 'opacity-100'
                  : 'opacity-0 group-focus-within/act:opacity-100 group-hover/act:opacity-100 [@media(pointer:coarse)]:opacity-100',
              )}
            >
              {canExpandDrawer && (
                <ChevronRight
                  aria-hidden
                  className={cn(
                    'size-[13px] shrink-0 text-muted-foreground transition-transform duration-[140ms]',
                    expanded && 'rotate-90',
                  )}
                />
              )}
              {timeLabel && (
                <span className="text-[11.5px] whitespace-nowrap text-muted-foreground tabular-nums">
                  {timeLabel}
                </span>
              )}
            </span>
          )
        )}
      </div>

      {canExpandDrawer && (
        <CollapsibleRegion
          id={drawerId}
          open={expanded}
          slot="session-activity-drawer"
        >
          <div
            data-testid="activity-drawer"
            className="mt-1 mb-1.5 ml-6 rounded-[10px] bg-foreground/[0.035] px-3 py-2.5 text-[12.5px] leading-[1.55] text-muted-foreground dark:bg-foreground/[0.045]"
          >
            <div className="mb-0.5 font-medium text-foreground">
              {verbPrefix ? `${verbPrefix} ${displaySubject}` : displaySubject}
            </div>
            <div className="[overflow-wrap:anywhere] break-words whitespace-pre-wrap">
              {detailText}
            </div>
          </div>
        </CollapsibleRegion>
      )}
    </div>
  );
});

/**
 * 统一会话活动流自动折叠组（规范 §4.4）：
 * - `steps.length === 1`：直接按无框单行渲染，不包裹折叠头；
 * - `steps.length >= 2`：默认折叠为 1 行无框聚合头（`N updates` + 最新一条摘要），
 *   点击通过 `CollapsibleRegion`（CSS Grid `0fr -> 1fr`）原地展开并挂载左侧 `1px` 细竖线引导轴。
 */
export const SessionActivityRunGroup = memo(function SessionActivityRunGroup({
  steps,
  defaultExpanded = false,
}: {
  steps: readonly SessionActivityStep[];
  defaultExpanded?: boolean;
}) {
  const { locale, pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const regionId = useId();

  if (steps.length === 0) return null;
  if (steps.length === 1 && steps[0]) {
    return <SessionActivityStreamRow step={steps[0]} />;
  }

  const latest = steps[steps.length - 1];
  if (!latest) return null;
  const latestSummary = formatActivityLatestSummary(latest, pick);
  const latestTime = formatRowTime(latest.at, locale);

  return (
    <div
      data-testid="session-activity-updates-group"
      data-updates-count={String(steps.length)}
      className="flex flex-col"
    >
      <button
        type="button"
        data-testid="activity-updates-toggle"
        aria-expanded={expanded}
        aria-controls={regionId}
        onClick={() => {
          setExpanded((prev) => !prev);
        }}
        className="group/upd ello-press-subtle -mx-1.5 flex min-h-[28px] w-[calc(100%+12px)] cursor-pointer items-center gap-[7px] rounded-[7px] px-2 py-0.5 text-left text-[13.5px] leading-[1.5] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.04] focus-visible:outline-2 focus-visible:outline-ring"
      >
        <UpdatesStackIcon />
        <span className="shrink-0 font-[550] text-foreground tabular-nums">
          {steps.length} updates
        </span>
        <span
          data-testid="activity-updates-latest-summary"
          title={latestSummary}
          className="min-w-0 flex-1 truncate text-muted-foreground"
        >
          {latestSummary}
        </span>
        <span className="ml-auto inline-flex shrink-0 items-center gap-1 pl-2 text-[11.5px] text-muted-foreground tabular-nums">
          <ChevronRight
            aria-hidden
            className={cn(
              'size-[13px] shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
              expanded && 'rotate-90',
            )}
          />
          {latestTime && <span>{latestTime}</span>}
        </span>
      </button>

      <CollapsibleRegion
        id={regionId}
        open={expanded}
        slot="session-activity-updates"
      >
        <div
          data-testid="activity-updates-rail"
          className="mt-0.5 ml-[7px] flex flex-col gap-1 border-l border-border py-1 pl-3.5"
        >
          {steps.map((step) => (
            <SessionActivityStreamRow key={step.key} step={step} nestedInRail />
          ))}
        </div>
      </CollapsibleRegion>
    </div>
  );
});
