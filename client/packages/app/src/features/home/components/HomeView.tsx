import { Check } from 'lucide-react';
import { useCallback, useMemo } from 'react';

import { DispatchComposer } from './DispatchComposer';
import { InboxCard } from './InboxCard';

import { Skeleton } from '@/components/ui/skeleton';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchInboxItem } from '@/lib/api';

/** 工作台首页：居中 @Bot 派单台 + 聚合待办队列（cmd / choice / fail）。 */
export function HomeView() {
  const shell = useShell();
  const workbench = useWorkbench();
  const { t } = useI18n();

  const bots = useMemo(
    () => workbench.data?.bots ?? [],
    [workbench.data?.bots],
  );
  const projects = useMemo(
    () => workbench.data?.projects ?? [],
    [workbench.data?.projects],
  );
  const inbox = useMemo(
    () => workbench.data?.inbox ?? [],
    [workbench.data?.inbox],
  );
  const pendingCount = useMemo(
    () => inbox.filter((item) => item.state === 'pending').length,
    [inbox],
  );

  const handleUpdateInbox = useCallback(
    async (id: string, patch: Partial<WorkbenchInboxItem>) => {
      if (!shell) return;
      await shell.api.updateInboxItem(id, patch);
      await workbench.refresh();
    },
    [shell, workbench],
  );

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-[720px] flex-col gap-8 px-6 py-10">
        <header className="flex flex-col items-center gap-2 pt-2 text-center">
          <h1 className="text-xl font-semibold tracking-tight text-foreground">
            {t('home.title')}
          </h1>
        </header>

        <DispatchComposer bots={bots} projects={projects} />

        <section
          aria-labelledby="home-inbox-heading"
          className="flex flex-col gap-3"
        >
          <div className="flex items-center gap-2">
            <h2
              id="home-inbox-heading"
              className="text-sm font-semibold text-foreground"
            >
              {t('nav.inbox')}
            </h2>
            <span className="rounded-full bg-secondary px-2 py-0.5 font-mono text-2xs font-medium text-muted-foreground tabular-nums">
              {pendingCount}
            </span>
          </div>

          {(shell === null || workbench.isLoading) && !workbench.data ? (
            <div className="flex flex-col gap-3" aria-hidden>
              <Skeleton className="h-28 w-full rounded-xl" />
              <Skeleton className="h-28 w-full rounded-xl" />
            </div>
          ) : workbench.error && !workbench.data ? (
            <div
              role="alert"
              className="flex items-center justify-between rounded-xl border border-destructive/30 bg-card px-4 py-3 text-sm text-destructive"
            >
              <span>{workbench.error.message}</span>
              <button
                type="button"
                onClick={() => {
                  void workbench.refetch();
                }}
                className="text-xs font-medium underline underline-offset-2"
              >
                {t('home.retry')}
              </button>
            </div>
          ) : (
            <div className="flex flex-col gap-3">
              {inbox.map((item) => (
                <InboxCard
                  key={item.id}
                  item={item}
                  bot={bots.find((bot) => bot.id === item.botId)}
                  onUpdate={handleUpdateInbox}
                />
              ))}

              {pendingCount === 0 && (
                <div className="flex items-center justify-center gap-2 rounded-xl border border-dashed border-border py-5 text-sm text-muted-foreground">
                  <span
                    aria-hidden
                    className="inline-grid size-5 place-items-center rounded-full bg-success/15 text-success"
                  >
                    <Check className="size-3" />
                  </span>
                  <span>{t('nav.inboxClear')}</span>
                </div>
              )}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
