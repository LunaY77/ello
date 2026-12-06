import { Check } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';
import { toast } from 'sonner';

import { DispatchComposer } from './DispatchComposer';
import { InboxCard } from './InboxCard';

import { Skeleton } from '@/components/ui/skeleton';
import {
  useBots,
  useInbox,
  useProjects,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxItem, InboxResolveRequest } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

type InboxFilter = 'pending' | 'handled';

/** 工作台首页：居中 @Bot 派单台 + 统一收件箱（基于独立 `useBots` / `useProjects` / `useInbox`）。 */
export function HomeView() {
  const shell = useShell();
  const botsQuery = useBots();
  const projectsQuery = useProjects();
  const inboxQuery = useInbox({ limit: 100 });
  const { t } = useI18n();
  const [filter, setFilter] = useState<InboxFilter>('pending');

  const bots = botsQuery.bots;
  const projects = projectsQuery.projects;
  const inbox = inboxQuery.items;

  const pendingItems = useMemo(
    () => inbox.filter((item) => item.state === 'pending'),
    [inbox],
  );
  const handledItems = useMemo(
    () => inbox.filter((item) => item.state !== 'pending'),
    [inbox],
  );

  const effectiveFilter: InboxFilter =
    handledItems.length === 0 ? 'pending' : filter;
  const visibleItems =
    effectiveFilter === 'pending' ? pendingItems : handledItems;

  const handleResolveInbox = useCallback(
    async (
      item: InboxItem,
      payload: InboxResolveRequest,
      idempotencyKey?: string,
    ) => {
      if (!shell) return;
      await shell.resolveInboxItem(
        item.id,
        {
          ...payload,
          expected_revision: item.revision,
          ...(item.args_hash && !payload.expected_args_hash
            ? { expected_args_hash: item.args_hash }
            : {}),
          decided_via: 'app',
        },
        idempotencyKey,
      );
      await inboxQuery.refetch();

      const verb =
        payload.kind === 'cmd'
          ? payload.decision === 'allow'
            ? t('home.allowed')
            : t('home.rejected')
          : payload.kind === 'choice'
            ? t('home.answered')
            : payload.kind === 'fail'
              ? payload.action === 'ignore'
                ? t('home.ignored')
                : t('home.resent')
              : t('home.allowed');
      toast(`${verb} · ${item.title}`, { duration: 4000 });
    },
    [inboxQuery, shell, t],
  );

  const isLoading =
    shell === null || (inboxQuery.isLoading && inbox.length === 0);
  const error = inboxQuery.error ?? botsQuery.error ?? projectsQuery.error;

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
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <h2
                id="home-inbox-heading"
                className="text-sm font-semibold text-foreground"
              >
                {t('nav.inbox')}
              </h2>
              <span className="rounded-full bg-secondary px-2 py-0.5 font-mono text-2xs font-medium text-muted-foreground tabular-nums">
                {pendingItems.length}
              </span>
            </div>

            {handledItems.length > 0 && (
              <div
                role="tablist"
                aria-label={t('nav.inbox')}
                className="inline-flex items-center rounded-md border border-border bg-muted/40 p-0.5 text-2xs"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={effectiveFilter === 'pending'}
                  onClick={() => {
                    setFilter('pending');
                  }}
                  className={cn(
                    'rounded-sm px-2 py-0.5 font-medium transition-colors',
                    effectiveFilter === 'pending'
                      ? 'bg-background text-foreground shadow-sm'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {t('home.pending')} {pendingItems.length}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={effectiveFilter === 'handled'}
                  onClick={() => {
                    setFilter('handled');
                  }}
                  className={cn(
                    'rounded-sm px-2 py-0.5 font-medium transition-colors',
                    effectiveFilter === 'handled'
                      ? 'bg-background text-foreground shadow-sm'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {t('home.handled')} {handledItems.length}
                </button>
              </div>
            )}
          </div>

          {isLoading ? (
            <div className="flex flex-col gap-3" aria-hidden>
              <Skeleton className="h-28 w-full rounded-xl" />
              <Skeleton className="h-28 w-full rounded-xl" />
            </div>
          ) : error && inbox.length === 0 ? (
            <div
              role="alert"
              className="flex items-center justify-between rounded-xl border border-destructive/30 bg-card px-4 py-3 text-sm text-destructive"
            >
              <span>{describeError(error).text}</span>
              <button
                type="button"
                onClick={() => {
                  void inboxQuery.refetch();
                  void botsQuery.refetch();
                }}
                className="text-xs font-medium underline underline-offset-2"
              >
                {t('home.retry')}
              </button>
            </div>
          ) : (
            <div className="flex flex-col gap-3">
              {visibleItems.map((item) => (
                <InboxCard
                  key={item.id}
                  item={item}
                  bot={bots.find((bot) => bot.id === item.bot_id)}
                  onResolve={handleResolveInbox}
                />
              ))}

              {effectiveFilter === 'pending' && pendingItems.length === 0 && (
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

              {effectiveFilter === 'handled' && handledItems.length === 0 && (
                <div className="rounded-xl border border-dashed border-border py-5 text-center text-sm text-muted-foreground">
                  {t('home.noHandled')}
                </div>
              )}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
