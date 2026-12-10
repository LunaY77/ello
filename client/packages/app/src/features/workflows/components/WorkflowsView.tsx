import {
  AlertCircle,
  ArrowRight,
  Check,
  History,
  Loader2,
  Play,
  Plus,
  Terminal,
  Workflow as WorkflowIcon,
} from 'lucide-react';
import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import { PageHeader } from '@/components/layouts';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  useBots,
  useConnectors,
  useShell,
  useWorkflowRuns,
  useWorkflows,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Workflow } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { useOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';

function WorkflowRunsDrawer({ wfId }: { wfId: string }) {
  const { pick } = useI18n();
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
      {runs.slice(0, 8).map((run) => (
        <div
          key={run.id}
          className="flex flex-wrap items-center justify-between gap-2 py-1.5"
        >
          <div className="flex items-center gap-2">
            <span className="font-mono text-muted-foreground">
              {run.status}
            </span>
            <span className="text-muted-foreground">
              ({run.trigger_source})
            </span>
            {run.precheck_exit !== null && run.precheck_exit !== undefined && (
              <span className="font-mono text-muted-foreground">
                precheck={run.precheck_exit}
              </span>
            )}
            {run.error_message && (
              <span className="truncate text-destructive">
                {run.error_message}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2 font-mono text-muted-foreground tabular-nums">
            {run.duration_ms !== null && run.duration_ms !== undefined && (
              <span>{run.duration_ms}ms</span>
            )}
            <RelativeTime value={run.started_at} mode="ago" />
          </div>
        </div>
      ))}
    </div>
  );
}

/** 工作流页面：支持 Cron/间隔/事件、`precheck_cmd`、`202 Accepted` 异步触发与运行历史抽屉。 */
export function WorkflowsView() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { workflows, isLoading, refetch } = useWorkflows();
  const { bots } = useBots();
  const { connectors } = useConnectors();
  const openDialog = useOverlaysActions().openDialog;

  const [runningIds, setRunningIds] = useState<Set<string>>(() => new Set());
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [expandedRunsId, setExpandedRunsId] = useState<string | null>(null);

  const botHandleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      map.set(bot.id, bot.handle);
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
          ? `${workflow.name} · ${pick({ zh: '已入队异步执行（202）', en: 'Queued for async run (202)' })}`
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
            zh: '工作流已被其他端修改，已自动刷新',
            en: 'Workflow modified concurrently; refreshed',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
    } finally {
      setTogglingId(null);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <PageHeader>
        <h1 className="text-[13px] font-medium text-foreground">
          {t('nav.workflows')}
        </h1>
        <div className="ml-auto flex shrink-0 items-center">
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
      </PageHeader>
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 px-6 py-6">
        {isLoading && workflows.length === 0 && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            {pick({ zh: '正在加载工作流…', en: 'Loading workflows…' })}
          </div>
        )}

        {!isLoading && workflows.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-border bg-card/40 px-6 py-14 text-center">
            <WorkflowIcon className="size-6 text-muted-foreground/70" />
            <p className="text-sm font-medium text-muted-foreground">
              {t('wf.empty')}
            </p>
          </div>
        )}

        {workflows.length > 0 && (
          <div
            role="list"
            aria-label={t('nav.workflows')}
            className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card"
          >
            {workflows.map((workflow) => {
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
              const scheduleSummary = workflow.schedule_expr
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
                            title={`precheck: ${workflow.precheck_cmd}`}
                            className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground"
                          >
                            <Terminal className="size-2.5" />
                            <span>precheck</span>
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span className="font-mono tabular-nums">
                          {scheduleSummary}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span className="font-mono text-foreground/85">
                          @{botHandle}
                        </span>
                        <ArrowRight
                          aria-hidden="true"
                          className="size-3 shrink-0 opacity-70"
                        />
                        <span>{targetLabel}</span>
                      </div>
                    </div>

                    <div className="flex items-center gap-2">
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
    </div>
  );
}
