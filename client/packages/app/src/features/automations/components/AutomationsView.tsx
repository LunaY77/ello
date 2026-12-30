import { useQuery } from '@tanstack/react-query';
import {
  AlertCircle,
  ArrowRight,
  ArrowUpRight,
  Check,
  Clock,
  History,
  Loader2,
  Pencil,
  Play,
  Plus,
  Terminal,
  Trash2,
  X,
  Zap,
} from 'lucide-react';
import { useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  formatAutomationDuration,
  formatAutomationSchedule,
  formatEventWaitKind,
  formatWaitRemaining,
  isOpaqueInternalPeerId,
  type EventWaitKind,
} from '../model/automation-formatters';

import { AutomationEditorDialog } from './NewAutomationDialog';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Switch } from '@/components/ui/switch';
import {
  useAutomationRuns,
  useAutomations,
  useBots,
  useConnectorWhitelist,
  useConnectors,
  useShell,
  useWorkItems,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  isBotColorToken,
  isBotIconName,
  type Automation,
  type AutomationRun,
  type Bot,
} from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { useOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';
import { formatCompactAge, relativeAgo } from '@/utils/format';

/** 持久化活跃事件等待投影（1:1 对齐 OpenAPI `EventWaitView`）。 */
export interface ActiveEventWaitItem {
  readonly id: string;
  readonly wait_kind: EventWaitKind;
  readonly match_ref_id: string;
  readonly target_bot_id: string;
  readonly target_session_id: string;
  readonly prompt_note: string;
  readonly state: 'active' | 'resolved_by_event' | 'timed_out' | 'cancelled';
  readonly deadline_at?: string | null;
  readonly work_item_id?: string | null;
  readonly created_at: string;
  readonly resolved_at?: string | null;
}

interface EventWaitListPayload {
  readonly ok: boolean;
  readonly items?: readonly ActiveEventWaitItem[];
}

function stripAtPrefix(raw: string | null | undefined): string {
  return (raw ?? '').trim().replace(/^@+/, '');
}

/** 仅展示目标联系人的可读备注名或仓库短引用，彻底隐藏飞书等渠道内部主键（如 `ou_*` / `oc_*`）。 */
function AutomationTargetPeerLabel({
  connectorId,
  peerId,
}: {
  connectorId: string;
  peerId: string;
}) {
  const opaque = isOpaqueInternalPeerId(peerId);
  const { members } = useConnectorWhitelist(connectorId, opaque);

  if (!opaque) {
    return (
      <span className="truncate text-muted-foreground">· {peerId.trim()}</span>
    );
  }

  const matched = members.find((m) => m.peer_id === peerId);
  const displayName = matched?.display_name.trim() ?? '';
  if (!displayName || isOpaqueInternalPeerId(displayName)) {
    return null;
  }

  return (
    <span className="truncate text-muted-foreground">· {displayName}</span>
  );
}

function formatRunStatus(
  status: AutomationRun['status'],
  pick: (labels: { zh: string; en: string }) => string,
): { label: string; className: string } {
  switch (status) {
    case 'queued':
      return {
        label: pick({ zh: '排队中', en: 'Queued' }),
        className: 'bg-muted text-muted-foreground',
      };
    case 'prechecking':
      return {
        label: pick({ zh: '前置检查中', en: 'Checking' }),
        className: 'bg-muted text-foreground',
      };
    case 'running':
      return {
        label: pick({ zh: '运行中', en: 'Running' }),
        className: 'bg-muted text-foreground',
      };
    case 'completed':
      return {
        label: pick({ zh: '已完成', en: 'Completed' }),
        className: 'bg-diff-add-bg text-diff-add-fg',
      };
    case 'failed':
      return {
        label: pick({ zh: '失败', en: 'Failed' }),
        className: 'bg-destructive/15 text-destructive',
      };
    case 'skipped_precheck':
      return {
        label: pick({ zh: '检查未满足已跳过', en: 'Skipped by check' }),
        className: 'bg-muted text-muted-foreground',
      };
  }
}

function formatTriggerSource(
  source: string,
  pick: (labels: { zh: string; en: string }) => string,
): string {
  switch (source) {
    case 'manual':
      return pick({ zh: '手动触发', en: 'Manual' });
    case 'schedule':
    case 'cron':
      return pick({ zh: '定时触发', en: 'Scheduled' });
    case 'interval':
      return pick({ zh: '间隔触发', en: 'Interval' });
    case 'event':
      return pick({ zh: '事件触发', en: 'Event' });
    default:
      return source;
  }
}

function AutomationRunsDrawer({ automationId }: { automationId: string }) {
  const { locale, pick } = useI18n();
  const { data, isLoading } = useAutomationRuns(automationId);
  const runs = data?.items ?? [];

  if (isLoading) {
    return (
      <div className="border-t border-border/60 bg-muted/20 px-4 py-2.5 text-2xs text-muted-foreground">
        {pick({ zh: '正在加载运行记录…', en: 'Loading runs…' })}
      </div>
    );
  }
  if (runs.length === 0) {
    return (
      <div className="border-t border-border/60 bg-muted/20 px-4 py-2.5 text-2xs text-muted-foreground">
        {pick({ zh: '暂无运行记录', en: 'No runs recorded yet' })}
      </div>
    );
  }
  return (
    <div className="divide-y divide-border/50 border-t border-border/60 bg-muted/20 px-4 py-1 text-2xs">
      {runs.slice(0, 8).map((run) => {
        const statusMeta = formatRunStatus(run.status, pick);
        const sourceLabel = formatTriggerSource(run.trigger_source, pick);
        const startedText =
          locale === 'en'
            ? formatCompactAge(run.started_at, undefined, 'en')
            : relativeAgo(run.started_at, undefined, locale);
        return (
          <div
            key={run.id}
            className="flex flex-wrap items-center justify-between gap-2 py-1.5"
          >
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={cn(
                  'inline-flex items-center rounded-full px-1.5 py-0.5 text-2xs font-medium',
                  statusMeta.className,
                )}
              >
                {statusMeta.label}
              </span>
              <span className="text-muted-foreground">{sourceLabel}</span>
              {run.precheck_exit !== null &&
                run.precheck_exit !== undefined && (
                  <span className="font-mono text-muted-foreground">
                    {pick({
                      zh: `检查退出码 ${run.precheck_exit}`,
                      en: `Check exit ${run.precheck_exit}`,
                    })}
                  </span>
                )}
              {run.error_message && (
                <span className="truncate text-destructive">
                  {run.error_message}
                </span>
              )}
            </div>
            <div className="flex items-center gap-2 font-mono text-muted-foreground tabular-nums">
              {run.session_id && (
                <button
                  type="button"
                  data-testid={`automation-run-session-${run.id}`}
                  onClick={() => {
                    if (!run.session_id) return;
                    navigate(run.session_id);
                  }}
                  className="inline-flex items-center gap-0.5 font-sans text-2xs font-medium text-foreground underline-offset-2 hover:underline"
                >
                  <span>{pick({ zh: '查看会话', en: 'Open session' })}</span>
                  <ArrowUpRight aria-hidden="true" className="size-3" />
                </button>
              )}
              {(() => {
                const durationLabel = formatAutomationDuration(
                  run.duration_ms,
                  locale,
                );
                return durationLabel ? (
                  <span className="font-sans tabular-nums">
                    {durationLabel}
                  </span>
                ) : null;
              })()}
              <span>{startedText}</span>
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** 自动化页面：支持创建、编辑、删除确认、异步触发与人类可读的计划/耗时展示。 */
export function AutomationsView() {
  const { t, locale, pick } = useI18n();
  const shell = useShell();
  const { automations, isLoading, refetch } = useAutomations();
  const { bots } = useBots();
  const { connectors } = useConnectors();
  const overlaysActions = useOverlaysActions();
  const openDialog = overlaysActions.openDialog;

  const [runningIds, setRunningIds] = useState<Set<string>>(() => new Set());
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [cancellingWaitIds, setCancellingWaitIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [cancellingEventWaitIds, setCancellingEventWaitIds] = useState<
    Set<string>
  >(() => new Set());
  const [expandedRunsId, setExpandedRunsId] = useState<string | null>(null);
  const [editingAutomation, setEditingAutomation] = useState<Automation | null>(
    null,
  );
  const [deleteTarget, setDeleteTarget] = useState<Automation | null>(null);
  const [deleting, setDeleting] = useState(false);
  const cancelDeleteRef = useRef<HTMLButtonElement>(null);

  // 实时查询活跃持久化 event_waits（GET /v1/waits?state=active）
  const activeWaitsQuery = useQuery<readonly ActiveEventWaitItem[]>({
    queryKey: ['waits', 'active'],
    queryFn: async ({ signal }) => {
      if (!shell) return [];
      try {
        const res = await shell.api.requestJson<EventWaitListPayload>(
          'GET',
          '/v1/waits?state=active',
          { signal },
        );
        return (res.items ?? []).filter((item) => item.state === 'active');
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) {
          return [];
        }
        throw error;
      }
    },
    enabled: shell !== null,
    refetchInterval: 15_000,
  });

  const activeEventWaits = useMemo(
    () => activeWaitsQuery.data ?? [],
    [activeWaitsQuery.data],
  );

  const { recurringAutomations, onceWaits } = useMemo(() => {
    const recurring: Automation[] = [];
    const waits: Automation[] = [];
    for (const auto of automations) {
      if (auto.once) {
        waits.push(auto);
      } else {
        recurring.push(auto);
      }
    }
    return { recurringAutomations: recurring, onceWaits: waits };
  }, [automations]);

  const totalPendingWaitsCount = activeEventWaits.length + onceWaits.length;

  const hasLinkedWorkItems =
    onceWaits.some((waitAuto) => Boolean(waitAuto.work_item_id)) ||
    activeEventWaits.some((wait) => Boolean(wait.work_item_id));
  const { items: workItems } = useWorkItems({}, hasLinkedWorkItems);

  const workItemTitleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const item of workItems) {
      map.set(item.id, item.title);
    }
    return map;
  }, [workItems]);

  const botByIdMap = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of bots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [bots]);

  const botHandleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      map.set(bot.id, stripAtPrefix(bot.name) || bot.id);
    }
    return map;
  }, [bots]);

  const connectorNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const connector of connectors) {
      map.set(connector.id, connector.name);
    }
    return map;
  }, [connectors]);

  const invalidateAutomations = async () => {
    if (!shell) return;
    await Promise.all([
      shell.queryClient.invalidateQueries({ queryKey: ['automations'] }),
      shell.queryClient.invalidateQueries({ queryKey: ['waits'] }),
      shell.queryClient.invalidateQueries({ queryKey: ['bootstrap'] }),
    ]);
    await refetch();
  };

  const handleCancelEventWait = async (wait: ActiveEventWaitItem) => {
    if (!shell || cancellingEventWaitIds.has(wait.id)) return;
    setCancellingEventWaitIds((prev) => new Set(prev).add(wait.id));
    try {
      await shell.api.requestJson(
        'POST',
        `/v1/waits/${encodeURIComponent(wait.id)}/cancel`,
        { body: {} },
      );
      await invalidateAutomations();
      await activeWaitsQuery.refetch();
      const targetLabel = wait.match_ref_id.trim() || wait.prompt_note.trim();
      toast.success(
        pick({
          zh: targetLabel ? `已取消等待「${targetLabel}」` : '已取消活跃等待',
          en: targetLabel
            ? `Cancelled wait "${targetLabel}"`
            : 'Cancelled active wait',
        }),
      );
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setCancellingEventWaitIds((prev) => {
        const next = new Set(prev);
        next.delete(wait.id);
        return next;
      });
    }
  };

  const handleRunNow = async (automation: Automation) => {
    if (!shell || !automation.enabled || runningIds.has(automation.id)) return;
    setRunningIds((prev) => new Set(prev).add(automation.id));
    try {
      const res = await shell.api.triggerAutomation(automation.id, {});
      await invalidateAutomations();
      await shell.queryClient.invalidateQueries({
        queryKey: ['automation', automation.id, 'runs'],
      });
      toast.success(
        res.disposition === 'queued' || res.accepted
          ? `${automation.name} · ${pick({ zh: '已入队异步执行', en: 'Queued for execution' })}`
          : `${automation.name} · ${t('auto.justRan')}`,
      );
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setRunningIds((prev) => {
        const next = new Set(prev);
        next.delete(automation.id);
        return next;
      });
    }
  };

  const handleToggleEnabled = async (
    automation: Automation,
    enabled: boolean,
  ) => {
    if (!shell || togglingId === automation.id) return;
    setTogglingId(automation.id);
    try {
      await shell.api.updateAutomation(automation.id, {
        enabled,
        expected_revision: automation.revision,
      });
      await invalidateAutomations();
    } catch (error) {
      if (isConflict(error)) {
        await invalidateAutomations();
        toast.error(
          pick({
            zh: '自动化已被其他端修改，已自动刷新',
            en: 'Automation modified concurrently; refreshed',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
    } finally {
      setTogglingId(null);
    }
  };

  const handleCancelOnceWait = async (waitAutomation: Automation) => {
    if (!shell || cancellingWaitIds.has(waitAutomation.id)) return;
    setCancellingWaitIds((prev) => new Set(prev).add(waitAutomation.id));
    try {
      await shell.api.deleteAutomation(waitAutomation.id);
      await invalidateAutomations();
      toast.success(
        pick({
          zh: `已取消等待「${waitAutomation.name}」`,
          en: `Cancelled wait "${waitAutomation.name}"`,
        }),
      );
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setCancellingWaitIds((prev) => {
        const next = new Set(prev);
        next.delete(waitAutomation.id);
        return next;
      });
    }
  };

  const handleConfirmDelete = async () => {
    if (!shell || !deleteTarget || deleting) return;
    setDeleting(true);
    try {
      await shell.api.deleteAutomation(deleteTarget.id);
      if (expandedRunsId === deleteTarget.id) {
        setExpandedRunsId(null);
      }
      await invalidateAutomations();
      toast.success(
        pick({
          zh: `已删除自动化 ${deleteTarget.name}`,
          en: `Deleted automation ${deleteTarget.name}`,
        }),
      );
      setDeleteTarget(null);
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-paper">
      <div className="mx-auto flex w-full max-w-4xl flex-col gap-5 px-6 py-5">
        <div
          data-testid="automations-action-bar"
          className="flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex flex-wrap items-center gap-2">
            {totalPendingWaitsCount > 0 ? (
              <span
                data-testid="automations-active-waits-summary"
                className="inline-flex h-6 items-center gap-1.5 rounded-full bg-running-pill-bg px-2.5 text-2xs font-medium text-running tabular-nums"
              >
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-running"
                />
                <span>
                  {pick({
                    zh: `${totalPendingWaitsCount} 项挂起等待中`,
                    en: `${totalPendingWaitsCount} active waits`,
                  })}
                </span>
              </span>
            ) : null}
            {recurringAutomations.length > 0 ? (
              <span className="inline-flex h-6 items-center rounded-full border border-border bg-card px-2.5 text-2xs font-medium text-muted-foreground tabular-nums">
                {pick({
                  zh: `${recurringAutomations.length} 条周期规则`,
                  en: `${recurringAutomations.length} recurring rules`,
                })}
              </span>
            ) : null}
          </div>

          <Button
            type="button"
            size="xs"
            onClick={() => {
              openDialog('new-automation');
            }}
          >
            <Plus className="size-3.5" />
            <span>{t('auto.new')}</span>
          </Button>
        </div>

        {(shell === null || isLoading) &&
          automations.length === 0 &&
          activeEventWaits.length === 0 && (
            <div className="rounded-[var(--radius-md)] border border-border bg-card p-8 text-center text-sm text-muted-foreground">
              {pick({ zh: '正在加载自动化…', en: 'Loading automations…' })}
            </div>
          )}

        {shell !== null &&
          !isLoading &&
          recurringAutomations.length === 0 &&
          totalPendingWaitsCount === 0 && (
            <div className="flex flex-col items-center justify-center gap-3 rounded-[var(--radius-md)] border border-dashed border-border bg-card/40 px-6 py-14 text-center">
              <Zap className="size-6 text-muted-foreground/70" />
              <p className="text-sm font-medium text-muted-foreground">
                {t('auto.empty')}
              </p>
            </div>
          )}

        {totalPendingWaitsCount > 0 && (
          <section
            data-testid="automations-once-waits-section"
            aria-label={pick({ zh: '挂起等待中', en: 'Active waits' })}
            className="flex flex-col gap-2.5"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-running"
                />
                <h2 className="text-xs font-semibold text-foreground">
                  {pick({ zh: '挂起等待中', en: 'Active waits' })}
                </h2>
                <span
                  data-testid="automations-waits-count"
                  className="rounded-full bg-muted px-2 py-0.5 font-mono text-2xs text-muted-foreground tabular-nums"
                >
                  {totalPendingWaitsCount}
                </span>
              </div>
              <span className="text-2xs text-muted-foreground">
                {pick({
                  zh: '事件与定时等待',
                  en: 'Event & timer waits',
                })}
              </span>
            </div>
            <div
              role="list"
              aria-label={pick({ zh: '挂起等待中', en: 'Active waits' })}
              className="divide-y divide-border overflow-hidden rounded-[var(--radius-md)] border border-border bg-card"
            >
              {activeEventWaits.map((wait) => {
                const targetBot = botByIdMap.get(wait.target_bot_id);
                const botHandle =
                  botHandleMap.get(wait.target_bot_id) ?? wait.target_bot_id;
                const kindLabel = formatEventWaitKind(wait.wait_kind, locale);
                const matchRef = wait.match_ref_id.trim();
                const promptNote = wait.prompt_note.trim();
                const primaryLabel =
                  matchRef ||
                  promptNote ||
                  pick({ zh: '活跃等待', en: 'Active wait' });
                const linkedWorkItemTitle = wait.work_item_id
                  ? (workItemTitleMap.get(wait.work_item_id) ??
                    pick({ zh: '关联任务', en: 'Linked task' }))
                  : null;
                const remainingLabel = formatWaitRemaining(
                  wait.deadline_at,
                  locale,
                );
                const cancelling = cancellingEventWaitIds.has(wait.id);
                const isTimerKind = wait.wait_kind === 'timer';
                return (
                  <div
                    key={wait.id}
                    role="listitem"
                    data-testid={`event-wait-row-${wait.id}`}
                    className="flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap"
                  >
                    <BotAvatar
                      botId={targetBot?.id ?? wait.target_bot_id}
                      icon={
                        targetBot && isBotIconName(targetBot.icon)
                          ? targetBot.icon
                          : undefined
                      }
                      color={
                        targetBot && isBotColorToken(targetBot.color)
                          ? targetBot.color
                          : 'indigo'
                      }
                      avatar={targetBot?.avatar_ref}
                      name={botHandle}
                      size="sm"
                      className="size-7 shrink-0"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className={cn(
                            'inline-flex h-5 shrink-0 items-center rounded-[var(--radius-sm)] px-1.5 text-2xs font-medium whitespace-nowrap',
                            isTimerKind
                              ? 'bg-muted text-foreground'
                              : 'bg-running-pill-bg text-running',
                          )}
                        >
                          {kindLabel}
                        </span>
                        <span
                          data-testid={`event-wait-target-${wait.id}`}
                          title={primaryLabel}
                          className="min-w-0 truncate font-mono text-sm font-medium text-foreground"
                        >
                          {primaryLabel}
                        </span>
                        {wait.work_item_id && linkedWorkItemTitle && (
                          <button
                            type="button"
                            data-testid={`event-wait-work-item-link-${wait.id}`}
                            onClick={() => {
                              if (!wait.work_item_id) return;
                              overlaysActions.openDeckItem(wait.work_item_id);
                            }}
                            className="inline-flex max-w-[220px] items-center gap-0.5 truncate rounded-[var(--radius-sm)] bg-muted px-1.5 py-0.5 text-2xs font-medium text-foreground transition-colors hover:bg-accent"
                          >
                            <span className="truncate">
                              {linkedWorkItemTitle}
                            </span>
                            <ArrowUpRight
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground"
                            />
                          </button>
                        )}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span>
                          {pick({
                            zh: `归属 ${botHandle}`,
                            en: `Owner ${botHandle}`,
                          })}
                        </span>
                        {promptNote && promptNote !== matchRef ? (
                          <>
                            <span aria-hidden="true">·</span>
                            <span className="min-w-0 truncate">
                              {promptNote}
                            </span>
                          </>
                        ) : null}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {remainingLabel ? (
                        <span
                          data-testid={`event-wait-remaining-${wait.id}`}
                          className="font-mono text-2xs whitespace-nowrap text-muted-foreground tabular-nums"
                        >
                          {remainingLabel}
                        </span>
                      ) : null}
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        data-testid={`cancel-event-wait-${wait.id}`}
                        disabled={cancelling}
                        onClick={() => {
                          void handleCancelEventWait(wait);
                        }}
                        className="border-destructive/30 text-destructive hover:bg-destructive/10 hover:text-destructive"
                      >
                        {cancelling ? (
                          <Loader2 className="size-3 animate-spin" />
                        ) : (
                          <X className="size-3" />
                        )}
                        <span>
                          {pick({ zh: '取消等待', en: 'Cancel wait' })}
                        </span>
                      </Button>
                    </div>
                  </div>
                );
              })}

              {onceWaits.map((waitAuto) => {
                const targetBot = botByIdMap.get(waitAuto.bot_id);
                const botHandle =
                  botHandleMap.get(waitAuto.bot_id) ?? waitAuto.bot_id;
                const conditionSummary = formatAutomationSchedule(
                  waitAuto.trigger_kind,
                  waitAuto.schedule_expr,
                  locale,
                );
                const rawConditionTitle = waitAuto.schedule_expr
                  ? `${waitAuto.trigger_kind}: ${waitAuto.schedule_expr}`
                  : waitAuto.trigger_kind;
                const linkedWorkItemTitle = waitAuto.work_item_id
                  ? (workItemTitleMap.get(waitAuto.work_item_id) ??
                    pick({ zh: '关联任务', en: 'Linked task' }))
                  : null;
                const cancelling = cancellingWaitIds.has(waitAuto.id);
                const remainingLabel = formatWaitRemaining(
                  waitAuto.deadline_at,
                  locale,
                );
                return (
                  <div
                    key={waitAuto.id}
                    role="listitem"
                    data-testid={`once-wait-row-${waitAuto.id}`}
                    className="flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap"
                  >
                    <BotAvatar
                      botId={targetBot?.id ?? waitAuto.bot_id}
                      icon={
                        targetBot && isBotIconName(targetBot.icon)
                          ? targetBot.icon
                          : undefined
                      }
                      color={
                        targetBot && isBotColorToken(targetBot.color)
                          ? targetBot.color
                          : 'indigo'
                      }
                      avatar={targetBot?.avatar_ref}
                      name={botHandle}
                      size="sm"
                      className="size-7 shrink-0"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-medium text-foreground">
                          {waitAuto.name}
                        </span>
                        <span className="inline-flex h-5 items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-secondary px-1.5 text-2xs font-medium text-muted-foreground">
                          <span
                            aria-hidden="true"
                            className={cn(
                              'size-1.5 rounded-full',
                              waitAuto.enabled &&
                                waitAuto.last_status === 'idle'
                                ? 'bg-running'
                                : waitAuto.last_status === 'completed'
                                  ? 'bg-success'
                                  : waitAuto.last_status === 'failed'
                                    ? 'bg-destructive'
                                    : 'bg-muted-foreground/60',
                            )}
                          />
                          <span>
                            {waitAuto.enabled && waitAuto.last_status === 'idle'
                              ? pick({ zh: '等待中', en: 'Waiting' })
                              : waitAuto.last_status === 'completed'
                                ? pick({ zh: '已触发', en: 'Fired' })
                                : waitAuto.last_status === 'failed'
                                  ? pick({ zh: '失败', en: 'Failed' })
                                  : pick({ zh: '已结束', en: 'Inactive' })}
                          </span>
                        </span>
                        {waitAuto.work_item_id && linkedWorkItemTitle && (
                          <button
                            type="button"
                            data-testid={`once-wait-work-item-link-${waitAuto.id}`}
                            onClick={() => {
                              if (!waitAuto.work_item_id) return;
                              overlaysActions.openDeckItem(
                                waitAuto.work_item_id,
                              );
                            }}
                            className="inline-flex max-w-[220px] items-center gap-0.5 truncate rounded-[var(--radius-sm)] bg-muted px-1.5 py-0.5 text-2xs font-medium text-foreground transition-colors hover:bg-accent"
                          >
                            <span className="truncate">
                              {linkedWorkItemTitle}
                            </span>
                            <ArrowUpRight
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground"
                            />
                          </button>
                        )}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <Clock aria-hidden="true" className="size-3 shrink-0" />
                        <span title={rawConditionTitle}>
                          {conditionSummary}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span className="font-sans font-medium text-foreground/85">
                          {botHandle}
                        </span>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {remainingLabel ? (
                        <span className="font-mono text-2xs whitespace-nowrap text-muted-foreground tabular-nums">
                          {remainingLabel}
                        </span>
                      ) : null}
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        data-testid={`cancel-once-wait-${waitAuto.id}`}
                        disabled={cancelling}
                        onClick={() => {
                          void handleCancelOnceWait(waitAuto);
                        }}
                        className="border-destructive/30 text-destructive hover:bg-destructive/10 hover:text-destructive"
                      >
                        {cancelling ? (
                          <Loader2 className="size-3 animate-spin" />
                        ) : (
                          <X className="size-3" />
                        )}
                        <span>
                          {pick({ zh: '取消等待', en: 'Cancel wait' })}
                        </span>
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          </section>
        )}

        {recurringAutomations.length > 0 && (
          <div
            role="list"
            aria-label={t('nav.automations')}
            className="divide-y divide-border overflow-hidden rounded-[var(--radius-md)] border border-border bg-card"
          >
            {recurringAutomations.map((automation) => {
              const botHandle =
                botHandleMap.get(automation.bot_id) ?? automation.bot_id;
              const targetLabel = automation.target_connector_id
                ? (connectorNameMap.get(automation.target_connector_id) ??
                  automation.target_connector_id)
                : pick({ zh: '工作台内部', en: 'In-app' });
              const isRunning =
                runningIds.has(automation.id) ||
                automation.last_status === 'running';
              const isDone =
                !isRunning && automation.last_status === 'completed';
              const isFailed =
                !isRunning && automation.last_status === 'failed';
              const scheduleSummary = formatAutomationSchedule(
                automation.trigger_kind,
                automation.schedule_expr,
                locale,
              );
              const rawScheduleTitle = automation.schedule_expr
                ? `${automation.trigger_kind}: ${automation.schedule_expr}`
                : automation.trigger_kind;
              const historyOpen = expandedRunsId === automation.id;

              return (
                <div key={automation.id} role="listitem">
                  <div
                    className={cn(
                      'flex flex-wrap items-center gap-3 px-4 py-3.5 transition-opacity sm:flex-nowrap',
                      !automation.enabled && 'opacity-60',
                    )}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-medium text-foreground">
                          {automation.name}
                        </span>
                        {automation.precheck_cmd && (
                          <span
                            title={automation.precheck_cmd}
                            className="inline-flex h-5 max-w-[260px] items-center gap-1 truncate rounded-[var(--radius-sm)] bg-muted px-1.5 font-mono text-2xs text-muted-foreground"
                          >
                            <Terminal className="size-2.5 shrink-0" />
                            <span className="truncate">
                              {automation.precheck_cmd}
                            </span>
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span title={rawScheduleTitle} className="tabular-nums">
                          {scheduleSummary}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span className="font-sans font-medium text-foreground/85">
                          {botHandle}
                        </span>
                        <ArrowRight
                          aria-hidden="true"
                          className="size-3 shrink-0 opacity-70"
                        />
                        <span>{targetLabel}</span>
                        {automation.target_connector_id &&
                          automation.target_peer_id && (
                            <AutomationTargetPeerLabel
                              connectorId={automation.target_connector_id}
                              peerId={automation.target_peer_id}
                            />
                          )}
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5">
                      {isRunning && (
                        <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
                          <Loader2 className="size-3.5 animate-spin" />
                          <span>{pick({ zh: '运行中…', en: 'Running…' })}</span>
                        </span>
                      )}
                      {isDone && (
                        <span className="inline-flex items-center gap-1 rounded-full bg-diff-add-bg px-2 py-0.5 text-2xs font-medium text-diff-add-fg">
                          <Check className="size-3" />
                          <span>{t('auto.justRan')}</span>
                        </span>
                      )}
                      {isFailed && (
                        <span className="inline-flex items-center gap-1 rounded-full bg-destructive/15 px-2 py-0.5 text-2xs font-medium text-destructive">
                          <AlertCircle className="size-3" />
                          <span>{pick({ zh: '失败', en: 'Failed' })}</span>
                        </span>
                      )}

                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={pick({ zh: '运行历史', en: 'Run history' })}
                        aria-expanded={historyOpen}
                        onClick={() => {
                          setExpandedRunsId(historyOpen ? null : automation.id);
                        }}
                      >
                        <History className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={pick({
                          zh: `编辑 ${automation.name}`,
                          en: `Edit ${automation.name}`,
                        })}
                        title={pick({ zh: '编辑', en: 'Edit' })}
                        onClick={() => {
                          setEditingAutomation(automation);
                        }}
                      >
                        <Pencil className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={pick({
                          zh: `删除 ${automation.name}`,
                          en: `Delete ${automation.name}`,
                        })}
                        title={pick({ zh: '删除', en: 'Delete' })}
                        onClick={() => {
                          setDeleteTarget(automation);
                        }}
                        className="text-muted-foreground hover:text-destructive"
                      >
                        <Trash2 className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={!automation.enabled || isRunning}
                        onClick={() => {
                          void handleRunNow(automation);
                        }}
                      >
                        {isRunning ? (
                          <Loader2 className="size-3 animate-spin" />
                        ) : (
                          <Play className="size-3" />
                        )}
                        <span>{t('auto.runNow')}</span>
                      </Button>

                      <Switch
                        checked={automation.enabled}
                        disabled={togglingId === automation.id}
                        aria-label={automation.name}
                        onCheckedChange={(checked) => {
                          void handleToggleEnabled(automation, checked);
                        }}
                      />
                    </div>
                  </div>
                  {historyOpen && (
                    <AutomationRunsDrawer automationId={automation.id} />
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Edit automation modal */}
      {editingAutomation && (
        <AutomationEditorDialog
          open
          automation={editingAutomation}
          onOpenChange={(nextOpen) => {
            if (!nextOpen) setEditingAutomation(null);
          }}
        />
      )}

      {/* Delete confirmation dialog */}
      <Dialog
        open={deleteTarget !== null}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) setDeleteTarget(null);
        }}
      >
        <DialogContent
          className="max-w-[420px]"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            cancelDeleteRef.current?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '删除自动化', en: 'Delete automation' })}
            </DialogTitle>
            <DialogDescription className="text-xs">
              {deleteTarget
                ? pick({
                    zh: `确认永久删除自动化「${deleteTarget.name}」？删除后将停止后续自动触发。`,
                    en: `Permanently delete automation "${deleteTarget.name}"? Future scheduled or event triggers will stop.`,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              ref={cancelDeleteRef}
              type="button"
              variant="outline"
              size="sm"
              disabled={deleting}
              onClick={() => {
                setDeleteTarget(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              loading={deleting}
              onClick={() => {
                void handleConfirmDelete();
              }}
            >
              {pick({ zh: '确认删除', en: 'Delete' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
