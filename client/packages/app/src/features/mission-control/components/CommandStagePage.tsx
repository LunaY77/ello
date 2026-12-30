import {
  AlertCircle,
  Check,
  Code2,
  ExternalLink,
  GitBranch,
  Layers,
  RotateCcw,
} from 'lucide-react';
import { useMemo, useState, type CSSProperties } from 'react';

import {
  countCommandStageFilters,
  filterCommandStageFormations,
  type CommandStageChildTrack,
  type CommandStageFilter,
  type CommandStageFormation,
  type CommandStageFormationState,
  type CommandStageStandbyBot,
  type CommandStageTriageEntry,
} from './command-stage-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { InlineCodeText } from '@/components/ui/inline-code-text';
import { Skeleton } from '@/components/ui/skeleton';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

export interface CommandStagePageProps {
  readonly triageEntries: readonly CommandStageTriageEntry[];
  readonly formations: readonly CommandStageFormation[];
  readonly standbyBots: readonly CommandStageStandbyBot[];
  readonly loading?: boolean;
  readonly error?: string | null;
  readonly onRetry?: () => void;
  readonly initialFilter?: CommandStageFilter;
  readonly onFilterChange?: (filter: CommandStageFilter) => void;
  readonly onOpenDeck?: (targetId: string) => void;
  readonly onOpenFormation?: (formation: CommandStageFormation) => void;
  readonly onOpenPreview?: (formation: CommandStageFormation) => void;
  readonly onOpenDiff?: (formation: CommandStageFormation) => void;
  readonly onMarkFormationDone?: (formation: CommandStageFormation) => void;
  readonly onCancelFormation?: (formation: CommandStageFormation) => void;
  readonly onOpenChildTrack?: (
    child: CommandStageChildTrack,
    parent: CommandStageFormation,
  ) => void;
  readonly onOpenStandbyBot?: (bot: CommandStageStandbyBot) => void;
  readonly now?: number;
  readonly className?: string;
}

const NEUTRAL_FLOOR_STYLE: CSSProperties = {
  '--bot-chroma': '0',
} as CSSProperties;

function FormationStateBadge({
  state,
  label,
  pendingChildAsksCount = 0,
}: {
  state: CommandStageFormationState;
  label: string;
  pendingChildAsksCount?: number;
}) {
  const { pick } = useI18n();

  if (state === 'running') {
    return (
      <span
        data-formation-badge="running"
        className="inline-flex h-5 items-center gap-1.5 rounded-full bg-[var(--running-pill-bg)] px-2 text-xs font-medium whitespace-nowrap text-running tabular-nums"
      >
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
        />
        <span>{label}</span>
      </span>
    );
  }

  if (state === 'done') {
    return (
      <>
        <span
          data-formation-badge="done"
          className="inline-flex h-5 items-center gap-1 rounded-full bg-[var(--success-pill-bg)] px-2 text-xs font-medium whitespace-nowrap text-success"
        >
          <Check aria-hidden="true" className="size-3 shrink-0" />
          <span>{label}</span>
        </span>
        {pendingChildAsksCount > 0 ? (
          <span
            data-testid="formation-pending-child-asks-pill"
            className="inline-flex h-5 items-center rounded-full bg-[var(--warning-pill-bg)] px-2 text-xs font-semibold whitespace-nowrap text-warning tabular-nums"
          >
            {pick({
              zh: `含 ${pendingChildAsksCount} 项子提问待拍板`,
              en: `${pendingChildAsksCount} child ask${pendingChildAsksCount === 1 ? '' : 's'} pending`,
            })}
          </span>
        ) : null}
      </>
    );
  }

  if (state === 'cancelled') {
    return (
      <span
        data-formation-badge="cancelled"
        className="inline-flex h-5 items-center gap-1 rounded-[var(--radius-sm)] bg-muted px-2 text-xs font-medium whitespace-nowrap text-muted-foreground"
      >
        <span aria-hidden="true">—</span>
        <span>{label}</span>
      </span>
    );
  }

  if (state === 'needs_you') {
    return (
      <span
        data-formation-badge="needs_you"
        className="inline-flex h-5 items-center rounded-full bg-[var(--warning-pill-bg)] px-2 text-xs font-semibold whitespace-nowrap text-warning"
      >
        {label}
      </span>
    );
  }

  return (
    <span
      data-formation-badge={state}
      className="inline-flex h-5 items-center gap-1.5 rounded-[var(--radius-sm)] bg-muted px-2 text-xs font-medium whitespace-nowrap text-muted-foreground"
    >
      <span
        aria-hidden="true"
        className="size-1.5 shrink-0 rounded-full bg-muted-foreground/75"
      />
      <span>{label}</span>
    </span>
  );
}

/**
 * 全局指挥舞台（`/` 唯一首页）：
 * 1. 第一段 · 拍板聚光灯（Triage Spotlight）：微缩叠卡锚点 + 6 类统一阻塞单行结构化分诊轨 + 0 待办静谧态；
 * 2. 第二段 · 活跃协同编队（Active Formation Streams）：`depth=1 -> depth=2` `↳` 委派树、真实运行态区分、
 *    已完成父任务挂 `pending_child_asks_count` 琥珀微丸、独立灰色 `— 已取消` Tab 与预览/Diff 跳板；
 * 3. 第三段 · 待命专家席位（Standby Specialist Roster）：底部紧凑席位阵列，零 0 消息空占位卡。
 */
export function CommandStagePage({
  triageEntries,
  formations,
  standbyBots,
  loading = false,
  error = null,
  onRetry,
  initialFilter = 'all',
  onFilterChange,
  onOpenDeck,
  onOpenFormation,
  onOpenPreview,
  onOpenDiff,
  onMarkFormationDone,
  onCancelFormation,
  onOpenChildTrack,
  onOpenStandbyBot,
  now,
  className,
}: CommandStagePageProps) {
  const { pick } = useI18n();
  const [filter, setFilter] = useState<CommandStageFilter>(initialFilter);

  const filterCounts = useMemo(
    () => countCommandStageFilters(formations),
    [formations],
  );
  const visibleFormations = useMemo(
    () => filterCommandStageFormations(formations, filter),
    [filter, formations],
  );

  const deckShortcutCap = isMac() ? '⌘⇧D' : 'Ctrl+Shift+D';
  const pendingCount = triageEntries.length;
  const firstDeckTargetId = triageEntries[0]?.deckTargetId ?? null;

  const handleSelectFilter = (next: CommandStageFilter) => {
    setFilter(next);
    onFilterChange?.(next);
  };

  return (
    <div
      data-testid="command-stage"
      data-bot-floor=""
      style={NEUTRAL_FLOOR_STYLE}
      className={cn(
        'flex min-h-0 flex-1 flex-col overflow-y-auto bg-paper px-6 pt-6 pb-8 sm:px-8',
        className,
      )}
    >
      <div className="mx-auto flex w-full max-w-[1280px] flex-col gap-6">
        {/* 顶栏标题、4 档状态分段器与主行动钮 */}
        <header className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="m-0 text-lg font-semibold tracking-[-0.02em] text-foreground">
              {pick({ zh: '全局指挥舞台', en: 'Command Stage' })}
            </h1>

            <div
              role="tablist"
              aria-label={pick({
                zh: '任务状态筛选',
                en: 'Filter formations by status',
              })}
              data-testid="command-stage-filter-tabs"
              className="inline-flex items-center gap-0.5 rounded-[var(--radius-sm)] bg-muted p-0.5"
            >
              {(
                [
                  {
                    id: 'all',
                    label: pick({
                      zh: `全部 ${filterCounts.all}`,
                      en: `All ${filterCounts.all}`,
                    }),
                  },
                  {
                    id: 'active',
                    label: pick({
                      zh: `推进中 ${filterCounts.active}`,
                      en: `Active ${filterCounts.active}`,
                    }),
                  },
                  {
                    id: 'done',
                    label: pick({
                      zh: `已完成 ${filterCounts.done}`,
                      en: `Done ${filterCounts.done}`,
                    }),
                  },
                  {
                    id: 'cancelled',
                    label: pick({
                      zh: `— 已取消 ${filterCounts.cancelled}`,
                      en: `— Cancelled ${filterCounts.cancelled}`,
                    }),
                  },
                ] as const
              ).map((tab) => {
                const active = filter === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    data-testid={`command-stage-filter-${tab.id}`}
                    onClick={() => {
                      handleSelectFilter(tab.id);
                    }}
                    className={cn(
                      'inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs font-medium whitespace-nowrap tabular-nums transition-colors duration-[140ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                      active
                        ? 'bg-paper text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
          </div>

          {pendingCount > 0 && firstDeckTargetId ? (
            <button
              type="button"
              data-testid="command-stage-open-deck-cta"
              onClick={() => {
                onOpenDeck?.(firstDeckTargetId);
              }}
              className="ello-press inline-flex h-8 cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] bg-primary px-3 text-sm font-medium whitespace-nowrap text-primary-foreground transition-opacity hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
            >
              <Layers aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="tabular-nums">
                {pick({
                  zh: `打开一叠集中批阅 ${pendingCount} ↵`,
                  en: `Review deck (${pendingCount}) ↵`,
                })}
              </span>
              <kbd className="rounded-[var(--radius-sm)] bg-primary-foreground/15 px-1.5 py-0.5 font-mono text-2xs leading-none">
                {deckShortcutCap}
              </kbd>
            </button>
          ) : null}
        </header>

        {/* 第一段 · 拍板聚光灯（Triage Spotlight） */}
        <section
          aria-label={pick({ zh: '拍板聚光灯', en: 'Triage Spotlight' })}
          data-testid="command-stage-spotlight"
          className="overflow-hidden rounded-[var(--radius-paper)] border border-border bg-card"
        >
          {pendingCount > 0 ? (
            <>
              <div className="flex items-center justify-between gap-3 border-b border-border-subtle px-4 py-3">
                <div className="inline-flex items-center gap-2.5">
                  {/* 3 层微缩叠卡视觉锚点 */}
                  <div aria-hidden="true" className="relative h-6 w-7 shrink-0">
                    <span className="absolute inset-x-0.5 top-1 bottom-0 left-1.5 rounded-[var(--radius-sm)] border border-border bg-paper opacity-45" />
                    <span className="absolute top-0.5 right-1 bottom-0.5 left-0.5 rounded-[var(--radius-sm)] border border-border bg-paper opacity-75" />
                    <span className="absolute top-0 right-1.5 bottom-1 left-0 flex items-center justify-center rounded-[var(--radius-sm)] border border-border bg-paper">
                      <span className="size-1.5 rounded-full bg-warning-dot" />
                    </span>
                  </div>
                  <span className="text-base font-semibold text-foreground">
                    {pick({ zh: '等你拍板', en: 'Needs your decision' })}
                  </span>
                  <span
                    data-testid="command-stage-pending-count"
                    className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-[var(--warning-pill-bg)] px-2 text-xs font-semibold text-warning tabular-nums"
                  >
                    {pick({
                      zh: `${pendingCount} 项`,
                      en: `${pendingCount}`,
                    })}
                  </span>
                </div>

                {firstDeckTargetId ? (
                  <button
                    type="button"
                    data-testid="command-stage-quick-triage-btn"
                    onClick={() => {
                      onOpenDeck?.(firstDeckTargetId);
                    }}
                    className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                  >
                    {pick({ zh: '1–9 键盘瞬批', en: '1–9 quick triage' })}
                  </button>
                ) : null}
              </div>

              <div className="flex flex-col divide-y divide-border-subtle">
                {triageEntries.map((entry) => {
                  const isFail = entry.inboxKind === 'fail';
                  return (
                    <button
                      key={entry.id}
                      type="button"
                      data-testid={`command-stage-triage-row-${entry.id}`}
                      data-triage-kind={entry.inboxKind}
                      onClick={() => {
                        onOpenDeck?.(entry.deckTargetId);
                      }}
                      className="group flex w-full cursor-pointer items-center gap-3 px-4 py-2.5 text-left transition-colors duration-[140ms] hover:bg-accent/55 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                    >
                      <span className="inline-flex h-[22px] shrink-0 items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-xs font-medium whitespace-nowrap text-muted-foreground">
                        <span
                          aria-hidden="true"
                          className={cn(
                            'size-[7px] shrink-0 rounded-full',
                            isFail ? 'bg-destructive' : 'bg-warning-dot',
                          )}
                        />
                        <span>{entry.kindLabel}</span>
                      </span>

                      <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
                        <InlineCodeText text={entry.title} codeSize="xs" />
                      </span>

                      <span className="hidden shrink-0 items-center gap-1.5 text-xs text-muted-foreground md:inline-flex">
                        <BotAvatar
                          botId={entry.botId}
                          avatar={entry.botAvatar}
                          name={entry.botName}
                          size="xs"
                          className="size-5 rounded-full"
                        />
                        <span className="max-w-[260px] truncate">
                          {entry.lineage}
                        </span>
                      </span>

                      <span className="min-w-14 shrink-0 text-right text-xs whitespace-nowrap text-muted-foreground tabular-nums">
                        {entry.timeLabel}
                      </span>

                      <span className="inline-flex h-6 shrink-0 items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-xs font-medium whitespace-nowrap text-muted-foreground transition-colors group-hover:border-primary group-hover:bg-primary group-hover:text-primary-foreground">
                        {pick({ zh: '批阅 ↵', en: 'Review ↵' })}
                      </span>
                    </button>
                  );
                })}
              </div>
            </>
          ) : (
            <div
              data-testid="command-stage-spotlight-calm"
              className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-sm"
            >
              <span className="inline-flex items-center gap-2 font-medium text-foreground">
                <span
                  aria-hidden="true"
                  className="size-[7px] shrink-0 rounded-full bg-success"
                />
                <span>
                  {pick({
                    zh: '当前无阻塞拍板 · 编队自治推进中',
                    en: 'No blocking decisions · Squads progressing autonomously',
                  })}
                </span>
              </span>
              <span className="text-xs text-muted-foreground">
                {pick({
                  zh: '下次需人工拍板时将自动归集到一叠',
                  en: 'Incoming decisions will collect in the deck automatically',
                })}
              </span>
            </div>
          )}
        </section>

        {/* 加载错误态 */}
        {error ? (
          <div
            role="alert"
            data-testid="command-stage-error"
            className="flex items-center justify-between gap-3 rounded-[var(--radius-paper)] border border-destructive/35 bg-card px-4 py-3 text-sm text-destructive"
          >
            <span className="inline-flex items-center gap-2">
              <AlertCircle aria-hidden="true" className="size-4 shrink-0" />
              <span>{error}</span>
            </span>
            {onRetry ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={onRetry}
              >
                <RotateCcw aria-hidden="true" className="size-3" />
                <span>{pick({ zh: '重试', en: 'Retry' })}</span>
              </Button>
            ) : null}
          </div>
        ) : null}

        {/* 第二段 · 活跃协同编队（Active Formation Streams） */}
        <section
          aria-label={pick({
            zh: '活跃协同编队',
            en: 'Active Formation Streams',
          })}
          data-testid="command-stage-formations"
          className="flex flex-col gap-2.5"
        >
          <div className="flex items-center justify-between gap-2">
            <h2 className="m-0 inline-flex items-center gap-2 text-sm font-semibold text-foreground">
              <span>
                {pick({ zh: '活跃协同编队', en: 'Active Formations' })}
              </span>
              <span className="inline-flex h-5 items-center rounded-[var(--radius-sm)] bg-muted px-2 text-xs font-medium text-muted-foreground tabular-nums">
                {visibleFormations.length}
              </span>
            </h2>
          </div>

          {loading && visibleFormations.length === 0 ? (
            <div className="flex flex-col gap-2.5">
              <Skeleton className="h-20 w-full rounded-[var(--radius-paper)]" />
              <Skeleton className="h-20 w-full rounded-[var(--radius-paper)]" />
            </div>
          ) : visibleFormations.length === 0 ? (
            <div
              data-testid="command-stage-formations-empty"
              className="flex items-center justify-between rounded-[var(--radius-paper)] border border-border bg-card px-4 py-5 text-sm text-muted-foreground"
            >
              <span>
                {filter === 'cancelled'
                  ? pick({
                      zh: '暂无已取消任务',
                      en: 'No cancelled tasks',
                    })
                  : filter === 'done'
                    ? pick({
                        zh: '暂无已完成任务',
                        en: 'No completed tasks',
                      })
                    : pick({
                        zh: '当前没有活跃推进中的任务流',
                        en: 'No active formation streams right now',
                      })}
              </span>
            </div>
          ) : (
            <div className="flex flex-col gap-2.5">
              {visibleFormations.map((formation) => {
                const isActive =
                  formation.state !== 'done' && formation.state !== 'cancelled';
                return (
                  <article
                    key={formation.id}
                    data-testid={`command-stage-formation-${formation.id}`}
                    data-formation-state={formation.state}
                    className="group overflow-hidden rounded-[var(--radius-paper)] border border-border bg-paper transition-colors duration-[140ms] hover:border-input"
                  >
                    <div className="flex flex-wrap items-center gap-3 px-4 py-3">
                      <button
                        type="button"
                        onClick={() => {
                          onOpenFormation?.(formation);
                        }}
                        className="flex min-w-0 flex-1 cursor-pointer items-center gap-3 text-left focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                      >
                        <BotAvatar
                          botId={formation.ownerBotId}
                          avatar={formation.ownerBotAvatar}
                          name={formation.ownerBotName}
                          size="sm"
                          className={cn(
                            'size-8 shrink-0 rounded-full',
                            formation.state === 'running' &&
                              'ring-[1.5px] ring-running ring-offset-1 ring-offset-paper',
                          )}
                        />

                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="truncate text-base font-semibold text-foreground">
                              {formation.title}
                            </span>
                            <FormationStateBadge
                              state={formation.state}
                              label={formation.stateLabel}
                              pendingChildAsksCount={
                                formation.pendingChildAsksCount
                              }
                            />
                          </div>

                          <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                            <span>
                              {pick({
                                zh: `主责 ${formation.ownerBotName}`,
                                en: `Lead ${formation.ownerBotName}`,
                              })}
                            </span>
                            {formation.branch ? (
                              <>
                                <span aria-hidden="true">·</span>
                                <span className="inline-flex items-center gap-1 font-mono text-xs">
                                  <GitBranch
                                    aria-hidden="true"
                                    className="size-3 shrink-0"
                                  />
                                  <span>{formation.branch}</span>
                                </span>
                              </>
                            ) : null}
                            <span aria-hidden="true">·</span>
                            <span>
                              {pick({ zh: '更新于 ', en: 'Updated ' })}
                              <RelativeTime
                                value={formation.updatedAt}
                                mode="ago"
                                now={now}
                              />
                            </span>
                          </div>
                        </div>
                      </button>

                      {/* 右侧跳板与悬停快捷操作 */}
                      <div className="flex shrink-0 flex-wrap items-center gap-2">
                        {formation.previewPort !== null ? (
                          <button
                            type="button"
                            data-testid={`formation-preview-btn-${formation.id}`}
                            onClick={() => {
                              onOpenPreview?.(formation);
                            }}
                            className="ello-press inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-success/30 bg-[var(--success-pill-bg)] px-2.5 text-xs font-medium whitespace-nowrap text-success focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                          >
                            <span
                              aria-hidden="true"
                              className="size-1.5 shrink-0 rounded-full bg-success"
                            />
                            <span className="tabular-nums">
                              {pick({
                                zh: `预览就绪 :${formation.previewPort}`,
                                en: `Preview :${formation.previewPort}`,
                              })}
                            </span>
                            <ExternalLink
                              aria-hidden="true"
                              className="size-3 shrink-0"
                            />
                          </button>
                        ) : null}

                        {formation.diffLabel ? (
                          <button
                            type="button"
                            data-testid={`formation-diff-btn-${formation.id}`}
                            onClick={() => {
                              onOpenDiff?.(formation);
                            }}
                            className="ello-press inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-card px-2.5 text-xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                          >
                            <Code2
                              aria-hidden="true"
                              className="size-3 shrink-0"
                            />
                            <span>{formation.diffLabel}</span>
                            <ExternalLink
                              aria-hidden="true"
                              className="size-3 shrink-0"
                            />
                          </button>
                        ) : null}

                        {isActive &&
                        (onMarkFormationDone || onCancelFormation) ? (
                          <span className="inline-flex items-center gap-1 opacity-100 transition-opacity md:opacity-0 md:group-focus-within:opacity-100 md:group-hover:opacity-100">
                            {onMarkFormationDone ? (
                              <button
                                type="button"
                                data-testid={`formation-done-btn-${formation.id}`}
                                onClick={() => {
                                  onMarkFormationDone(formation);
                                }}
                                className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                              >
                                {pick({ zh: '标记完成', en: 'Mark done' })}
                              </button>
                            ) : null}
                            {onCancelFormation ? (
                              <button
                                type="button"
                                data-testid={`formation-cancel-btn-${formation.id}`}
                                onClick={() => {
                                  onCancelFormation(formation);
                                }}
                                className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                              >
                                {pick({ zh: '取消', en: 'Cancel' })}
                              </button>
                            ) : null}
                          </span>
                        ) : null}
                      </div>
                    </div>

                    {/* depth=1 -> depth=2 ↳ 子委派脉络轨道 */}
                    {formation.children.length > 0 ? (
                      <div
                        data-testid={`formation-children-${formation.id}`}
                        className="flex flex-col gap-1 border-t border-border-subtle bg-paper-inset py-1.5 pr-4 pl-10"
                      >
                        {formation.children.map((child) => (
                          <button
                            key={child.id}
                            type="button"
                            data-testid={`formation-child-row-${child.id}`}
                            data-depth={String(child.depth)}
                            onClick={() => {
                              onOpenChildTrack?.(child, formation);
                            }}
                            className={cn(
                              'flex w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-sm)] px-2 py-1 text-left text-xs transition-colors duration-[140ms] hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                              child.depth === 2 && 'pl-7',
                            )}
                          >
                            <span
                              aria-hidden="true"
                              className="shrink-0 font-mono text-muted-foreground"
                            >
                              ↳
                            </span>
                            <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-foreground">
                              <BotAvatar
                                botId={child.botId}
                                avatar={child.botAvatar}
                                name={child.botName}
                                size="xs"
                                className={cn(
                                  'size-[18px] rounded-full',
                                  child.state === 'running' &&
                                    'ring-[1.5px] ring-running',
                                )}
                              />
                              <span>{child.botName}</span>
                            </span>
                            {child.engineLabel ? (
                              <span className="hidden h-5 shrink-0 items-center rounded-[var(--radius-sm)] bg-muted px-2 text-xs text-muted-foreground sm:inline-flex">
                                {child.engineLabel}
                              </span>
                            ) : null}
                            <span className="min-w-0 flex-1 truncate text-muted-foreground">
                              {child.description}
                            </span>
                            <span className="inline-flex shrink-0 items-center gap-1.5">
                              <FormationStateBadge
                                state={child.state}
                                label={child.stateLabel}
                                pendingChildAsksCount={
                                  child.pendingChildAsksCount
                                }
                              />
                            </span>
                          </button>
                        ))}
                      </div>
                    ) : null}
                  </article>
                );
              })}
            </div>
          )}
        </section>

        {/* 第三段 · 待命专家席位（Standby Specialist Roster） */}
        {standbyBots.length > 0 ? (
          <section
            aria-label={pick({
              zh: '待命专家席位',
              en: 'Standby Specialist Roster',
            })}
            data-testid="command-stage-standby"
            className="flex flex-col gap-2.5"
          >
            <div className="flex items-center justify-between gap-2">
              <h2 className="m-0 inline-flex items-center gap-2 text-sm font-semibold text-foreground">
                <span>
                  {pick({ zh: '待命专家席位', en: 'Standby Specialists' })}
                </span>
                <span className="inline-flex h-5 items-center rounded-[var(--radius-sm)] bg-muted px-2 text-xs font-medium text-muted-foreground tabular-nums">
                  {pick({
                    zh: `${standbyBots.length} 位空闲`,
                    en: `${standbyBots.length} idle`,
                  })}
                </span>
              </h2>
            </div>

            <div className="grid grid-cols-[repeat(auto-fill,minmax(220px,1fr))] gap-2">
              {standbyBots.map((bot) => (
                <button
                  key={bot.id}
                  type="button"
                  data-testid={`command-stage-standby-bot-${bot.id}`}
                  onClick={() => {
                    onOpenStandbyBot?.(bot);
                  }}
                  className="ello-press-subtle flex cursor-pointer items-center gap-2.5 rounded-[var(--radius-sm)] border border-border bg-card px-3 py-2 text-left transition-colors duration-[140ms] hover:border-input hover:bg-accent/55 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <BotAvatar
                    botId={bot.id}
                    avatar={bot.avatar}
                    name={bot.name}
                    size="xs"
                    className="size-7 shrink-0 rounded-full"
                  />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium text-foreground">
                      {bot.name}
                    </span>
                    <span className="block truncate text-xs text-muted-foreground">
                      {bot.modelLabel}
                    </span>
                  </span>
                  <span className="shrink-0 text-xs whitespace-nowrap text-muted-foreground">
                    {pick({ zh: '开聊 →', en: 'Chat →' })}
                  </span>
                </button>
              ))}
            </div>
          </section>
        ) : null}
      </div>
    </div>
  );
}
