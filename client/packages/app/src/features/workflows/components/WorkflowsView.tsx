import { ArrowRight, Check, Loader2, Play, Plus, Workflow } from 'lucide-react';
import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { WorkbenchWorkflow } from '@/lib/api';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const DAY_KEYS: Record<WorkbenchWorkflow['days'], MessageKey> = {
  everyDay: 'wf.everyDay',
  weekdays: 'wf.weekdays',
  monday: 'wf.monday',
  friday: 'wf.friday',
};

/** 工作流页面：列出定时任务、手动立即运行与启用开关。 */
export function WorkflowsView() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: workbench, isLoading, refresh } = useWorkbench();
  const openDialog = useUiStore((state) => state.openDialog);

  const [runningIds, setRunningIds] = useState<Set<string>>(() => new Set());
  const [togglingId, setTogglingId] = useState<string | null>(null);

  const workflows = workbench?.workflows ?? [];

  const connectorNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const connector of workbench?.connectors ?? []) {
      map.set(connector.id, pick(connector.name));
    }
    return map;
  }, [workbench, pick]);

  const handleRunNow = async (workflow: WorkbenchWorkflow) => {
    if (!shell || !workflow.enabled || runningIds.has(workflow.id)) return;
    setRunningIds((prev) => new Set(prev).add(workflow.id));
    try {
      await shell.api.runWorkflow(workflow.id);
      await refresh();
      toast.success(`${pick(workflow.name)} · ${t('wf.justRan')}`);
    } catch {
      toast.error(
        pick({ zh: '运行工作流失败，请重试', en: 'Failed to run workflow' }),
      );
    } finally {
      setRunningIds((prev) => {
        const next = new Set(prev);
        next.delete(workflow.id);
        return next;
      });
    }
  };

  const handleToggleEnabled = async (
    workflow: WorkbenchWorkflow,
    enabled: boolean,
  ) => {
    if (!shell || togglingId === workflow.id) return;
    setTogglingId(workflow.id);
    try {
      await shell.api.updateWorkflow(workflow.id, { enabled });
      await refresh();
    } catch {
      toast.error(
        pick({ zh: '更新工作流状态失败', en: 'Failed to update workflow' }),
      );
    } finally {
      setTogglingId(null);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 px-6 py-8">
        <header className="flex items-center justify-between gap-4">
          <h1 className="text-xl font-semibold tracking-tight text-foreground">
            {t('nav.workflows')}
          </h1>
          <Button
            type="button"
            size="sm"
            onClick={() => {
              openDialog('new-workflow');
            }}
          >
            <Plus className="size-4" />
            <span>{t('wf.new')}</span>
          </Button>
        </header>

        {isLoading && workflows.length === 0 && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            {pick({ zh: '正在加载工作流…', en: 'Loading workflows…' })}
          </div>
        )}

        {!isLoading && workflows.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-border bg-card/40 px-6 py-14 text-center">
            <Workflow className="size-6 text-muted-foreground/70" />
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
              const title = pick(workflow.name);
              const targetLabel =
                connectorNameMap.get(workflow.toConnector) ??
                workflow.toConnector;
              const isRunning =
                runningIds.has(workflow.id) ||
                workflow.lastStatus === 'running';
              const isDone = !isRunning && workflow.lastStatus === 'done';

              return (
                <div
                  key={workflow.id}
                  role="listitem"
                  className={cn(
                    'flex flex-wrap items-center gap-3 px-4 py-3.5 transition-opacity sm:flex-nowrap',
                    !workflow.enabled && 'opacity-60',
                  )}
                >
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium text-foreground">
                      {title}
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                      <span className="tabular-nums">
                        {t(DAY_KEYS[workflow.days])} {workflow.time}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span className="font-mono text-foreground/85">
                        @{workflow.botId}
                      </span>
                      <ArrowRight
                        aria-hidden="true"
                        className="size-3 shrink-0 opacity-70"
                      />
                      <span>{targetLabel}</span>
                    </div>
                  </div>

                  <div className="flex items-center gap-2.5">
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
                      aria-label={title}
                      onCheckedChange={(checked) => {
                        void handleToggleEnabled(workflow, checked);
                      }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
