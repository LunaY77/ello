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
  Workflow as WorkflowIcon,
  X,
} from 'lucide-react';
import { useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  formatWorkflowDuration,
  formatWorkflowSchedule,
  isOpaqueInternalPeerId,
} from '../model/workflow-formatters';

import { WorkflowEditorDialog } from './NewWorkflowDialog';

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
  useBots,
  useConnectorWhitelist,
  useConnectors,
  useShell,
  useWorkItems,
  useWorkflowRuns,
  useWorkflows,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Workflow, WorkflowRun } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { useOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';
import { formatCompactAge, relativeAgo } from '@/utils/format';

/** 仅展示目标联系人的可读备注名或仓库短引用，彻底隐藏飞书等渠道内部主键（如 `ou_*` / `oc_*`）。 */
function WorkflowTargetPeerLabel({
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
  status: WorkflowRun['status'],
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

function WorkflowRunsDrawer({ wfId }: { wfId: string }) {
  const { locale, pick } = useI18n();
  const { data, isLoading } = useWorkflowRuns(wfId);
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
                  'inline-flex items-center rounded-full px-1.5 py-0.5 text-[10px] font-medium',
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
                  data-testid={`workflow-run-session-${run.id}`}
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
                const durationLabel = formatWorkflowDuration(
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
export function WorkflowsView() {
  const { t, locale, pick } = useI18n();
  const shell = useShell();
  const { workflows, isLoading, refetch } = useWorkflows();
  const { bots } = useBots();
  const { connectors } = useConnectors();
  const overlaysActions = useOverlaysActions();
  const openDialog = overlaysActions.openDialog;

  const [runningIds, setRunningIds] = useState<Set<string>>(() => new Set());
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [cancellingWaitIds, setCancellingWaitIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [expandedRunsId, setExpandedRunsId] = useState<string | null>(null);
  const [editingWorkflow, setEditingWorkflow] = useState<Workflow | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Workflow | null>(null);
  const [deleting, setDeleting] = useState(false);
  const cancelDeleteRef = useRef<HTMLButtonElement>(null);

  const { recurringWorkflows, onceWaits } = useMemo(() => {
    const recurring: Workflow[] = [];
    const waits: Workflow[] = [];
    for (const wf of workflows) {
      if (wf.once) {
        waits.push(wf);
      } else {
        recurring.push(wf);
      }
    }
    return { recurringWorkflows: recurring, onceWaits: waits };
  }, [workflows]);

  const hasLinkedWorkItems = onceWaits.some((waitWf) =>
    Boolean(waitWf.work_item_id),
  );
  const { items: workItems } = useWorkItems({}, hasLinkedWorkItems);

  const workItemTitleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const item of workItems) {
      map.set(item.id, item.title);
    }
    return map;
  }, [workItems]);

  const botHandleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      map.set(bot.id, bot.name);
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

  const invalidateWorkflows = async () => {
    if (!shell) return;
    await shell.queryClient.invalidateQueries({ queryKey: ['workflows'] });
    await refetch();
  };

  const handleRunNow = async (workflow: Workflow) => {
    if (!shell || !workflow.enabled || runningIds.has(workflow.id)) return;
    setRunningIds((prev) => new Set(prev).add(workflow.id));
    try {
      const res = await shell.api.triggerWorkflow(workflow.id, {});
      await invalidateWorkflows();
      await shell.queryClient.invalidateQueries({
        queryKey: ['workflow', workflow.id, 'runs'],
      });
      toast.success(
        res.disposition === 'queued' || res.accepted
          ? `${workflow.name} · ${pick({ zh: '已入队异步执行', en: 'Queued for execution' })}`
          : `${workflow.name} · ${t('wf.justRan')}`,
      );
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setRunningIds((prev) => {
        const next = new Set(prev);
        next.delete(workflow.id);
        return next;
      });
    }
  };

  const handleToggleEnabled = async (workflow: Workflow, enabled: boolean) => {
    if (!shell || togglingId === workflow.id) return;
    setTogglingId(workflow.id);
    try {
      await shell.api.updateWorkflow(workflow.id, {
        enabled,
        expected_revision: workflow.revision,
      });
      await invalidateWorkflows();
    } catch (error) {
      if (isConflict(error)) {
        await invalidateWorkflows();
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

  const handleCancelOnceWait = async (waitWorkflow: Workflow) => {
    if (!shell || cancellingWaitIds.has(waitWorkflow.id)) return;
    setCancellingWaitIds((prev) => new Set(prev).add(waitWorkflow.id));
    try {
      await shell.api.deleteWorkflow(waitWorkflow.id);
      await invalidateWorkflows();
      toast.success(
        pick({
          zh: `已取消等待「${waitWorkflow.name}」`,
          en: `Cancelled wait "${waitWorkflow.name}"`,
        }),
      );
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setCancellingWaitIds((prev) => {
        const next = new Set(prev);
        next.delete(waitWorkflow.id);
        return next;
      });
    }
  };

  const handleConfirmDelete = async () => {
    if (!shell || !deleteTarget || deleting) return;
    setDeleting(true);
    try {
      await shell.api.deleteWorkflow(deleteTarget.id);
      if (expandedRunsId === deleteTarget.id) {
        setExpandedRunsId(null);
      }
      await invalidateWorkflows();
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
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-5 px-6 py-5">
        <div
          data-testid="workflows-action-bar"
          className="flex items-center justify-end gap-2"
        >
          <Button
            type="button"
            size="xs"
            onClick={() => {
              openDialog('new-workflow');
            }}
          >
            <Plus className="size-3.5" />
            <span>{t('wf.new')}</span>
          </Button>
        </div>

        {(shell === null || isLoading) && workflows.length === 0 && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            {pick({ zh: '正在加载自动化…', en: 'Loading automations…' })}
          </div>
        )}

        {shell !== null &&
          !isLoading &&
          recurringWorkflows.length === 0 &&
          onceWaits.length === 0 && (
            <div className="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-border bg-card/40 px-6 py-14 text-center">
              <WorkflowIcon className="size-6 text-muted-foreground/70" />
              <p className="text-sm font-medium text-muted-foreground">
                {t('wf.empty')}
              </p>
            </div>
          )}

        {onceWaits.length > 0 && (
          <section
            data-testid="workflows-once-waits-section"
            aria-label={pick({ zh: '等待中（一次）', en: 'Waiting (once)' })}
            className="flex flex-col gap-2.5"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Clock
                  aria-hidden="true"
                  className="size-3.5 text-muted-foreground"
                />
                <h2 className="text-xs font-medium text-foreground">
                  {pick({ zh: '等待中（一次）', en: 'Waiting (once)' })}
                </h2>
                <span className="rounded-full bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground tabular-nums">
                  {onceWaits.length}
                </span>
              </div>
            </div>
            <div
              role="list"
              aria-label={pick({ zh: '等待中（一次）', en: 'Waiting (once)' })}
              className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card"
            >
              {onceWaits.map((waitWf) => {
                const botHandle =
                  botHandleMap.get(waitWf.bot_id) ?? waitWf.bot_id;
                const conditionSummary = formatWorkflowSchedule(
                  waitWf.trigger_kind,
                  waitWf.schedule_expr,
                  locale,
                );
                const rawConditionTitle = waitWf.schedule_expr
                  ? `${waitWf.trigger_kind}: ${waitWf.schedule_expr}`
                  : waitWf.trigger_kind;
                const linkedWorkItemTitle = waitWf.work_item_id
                  ? (workItemTitleMap.get(waitWf.work_item_id) ??
                    pick({ zh: '关联任务', en: 'Linked task' }))
                  : null;
                const cancelling = cancellingWaitIds.has(waitWf.id);
                const deadlineLabel = waitWf.deadline_at
                  ? pick({
                      zh: `截止 ${new Date(waitWf.deadline_at).toLocaleString()}`,
                      en: `Until ${new Date(waitWf.deadline_at).toLocaleString()}`,
                    })
                  : null;
                return (
                  <div
                    key={waitWf.id}
                    role="listitem"
                    data-testid={`once-wait-row-${waitWf.id}`}
                    className="flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-medium text-foreground">
                          {waitWf.name}
                        </span>
                        <span className="inline-flex items-center gap-1 rounded-[5px] border border-border bg-secondary px-1.5 py-px text-[10.5px] font-medium text-muted-foreground">
                          <span
                            aria-hidden="true"
                            className={cn(
                              'size-1.5 rounded-full',
                              waitWf.enabled && waitWf.last_status === 'idle'
                                ? 'bg-running'
                                : waitWf.last_status === 'completed'
                                  ? 'bg-success'
                                  : waitWf.last_status === 'failed'
                                    ? 'bg-destructive'
                                    : 'bg-muted-foreground/60',
                            )}
                          />
                          <span>
                            {waitWf.enabled && waitWf.last_status === 'idle'
                              ? pick({ zh: '等待中', en: 'Waiting' })
                              : waitWf.last_status === 'completed'
                                ? pick({ zh: '已触发', en: 'Fired' })
                                : waitWf.last_status === 'failed'
                                  ? pick({ zh: '失败', en: 'Failed' })
                                  : pick({ zh: '已结束', en: 'Inactive' })}
                          </span>
                        </span>
                        {waitWf.work_item_id && linkedWorkItemTitle && (
                          <button
                            type="button"
                            data-testid={`once-wait-work-item-link-${waitWf.id}`}
                            onClick={() => {
                              if (!waitWf.work_item_id) return;
                              overlaysActions.openDeckItem(waitWf.work_item_id);
                            }}
                            className="inline-flex max-w-[220px] items-center gap-0.5 truncate rounded bg-muted px-1.5 py-0.5 text-2xs font-medium text-foreground transition-colors hover:bg-accent"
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
                        <span title={rawConditionTitle}>
                          {conditionSummary}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span className="font-sans font-medium text-foreground/85">
                          {botHandle}
                        </span>
                        {deadlineLabel && (
                          <>
                            <span aria-hidden="true">·</span>
                            <span className="text-2xs tabular-nums">
                              {deadlineLabel}
                            </span>
                          </>
                        )}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        data-testid={`cancel-once-wait-${waitWf.id}`}
                        disabled={cancelling}
                        onClick={() => {
                          void handleCancelOnceWait(waitWf);
                        }}
                        className="text-muted-foreground hover:text-destructive"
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

        {recurringWorkflows.length > 0 && (
          <div
            role="list"
            aria-label={t('nav.workflows')}
            className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card"
          >
            {recurringWorkflows.map((workflow) => {
              const botHandle =
                botHandleMap.get(workflow.bot_id) ?? workflow.bot_id;
              const targetLabel = workflow.target_connector_id
                ? (connectorNameMap.get(workflow.target_connector_id) ??
                  workflow.target_connector_id)
                : pick({ zh: '工作台内部', en: 'In-app' });
              const isRunning =
                runningIds.has(workflow.id) ||
                workflow.last_status === 'running';
              const isDone = !isRunning && workflow.last_status === 'completed';
              const isFailed = !isRunning && workflow.last_status === 'failed';
              const scheduleSummary = formatWorkflowSchedule(
                workflow.trigger_kind,
                workflow.schedule_expr,
                locale,
              );
              const rawScheduleTitle = workflow.schedule_expr
                ? `${workflow.trigger_kind}: ${workflow.schedule_expr}`
                : workflow.trigger_kind;
              const historyOpen = expandedRunsId === workflow.id;

              return (
                <div key={workflow.id} role="listitem">
                  <div
                    className={cn(
                      'flex flex-wrap items-center gap-3 px-4 py-3.5 transition-opacity sm:flex-nowrap',
                      !workflow.enabled && 'opacity-60',
                    )}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-medium text-foreground">
                          {workflow.name}
                        </span>
                        {workflow.precheck_cmd && (
                          <span
                            title={workflow.precheck_cmd}
                            className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-2xs text-muted-foreground"
                          >
                            <Terminal className="size-2.5" />
                            <span>
                              {pick({ zh: '前置检查', en: 'Pre-check' })}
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
                        {workflow.target_connector_id &&
                          workflow.target_peer_id && (
                            <WorkflowTargetPeerLabel
                              connectorId={workflow.target_connector_id}
                              peerId={workflow.target_peer_id}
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
                          <span>{t('wf.justRan')}</span>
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
                          setExpandedRunsId(historyOpen ? null : workflow.id);
                        }}
                      >
                        <History className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={pick({
                          zh: `编辑 ${workflow.name}`,
                          en: `Edit ${workflow.name}`,
                        })}
                        title={pick({ zh: '编辑', en: 'Edit' })}
                        onClick={() => {
                          setEditingWorkflow(workflow);
                        }}
                      >
                        <Pencil className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={pick({
                          zh: `删除 ${workflow.name}`,
                          en: `Delete ${workflow.name}`,
                        })}
                        title={pick({ zh: '删除', en: 'Delete' })}
                        onClick={() => {
                          setDeleteTarget(workflow);
                        }}
                        className="text-muted-foreground hover:text-destructive"
                      >
                        <Trash2 className="size-3.5" />
                      </Button>

                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={!workflow.enabled || isRunning}
                        onClick={() => {
                          void handleRunNow(workflow);
                        }}
                      >
                        {isRunning ? (
                          <Loader2 className="size-3 animate-spin" />
                        ) : (
                          <Play className="size-3" />
                        )}
                        <span>{t('wf.runNow')}</span>
                      </Button>

                      <Switch
                        checked={workflow.enabled}
                        disabled={togglingId === workflow.id}
                        aria-label={workflow.name}
                        onCheckedChange={(checked) => {
                          void handleToggleEnabled(workflow, checked);
                        }}
                      />
                    </div>
                  </div>
                  {historyOpen && <WorkflowRunsDrawer wfId={workflow.id} />}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Edit workflow modal */}
      {editingWorkflow && (
        <WorkflowEditorDialog
          open
          workflow={editingWorkflow}
          onOpenChange={(nextOpen) => {
            if (!nextOpen) setEditingWorkflow(null);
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
