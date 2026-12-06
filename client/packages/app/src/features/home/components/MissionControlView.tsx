import { Check } from 'lucide-react';
import { useCallback, useMemo } from 'react';
import { toast } from 'sonner';

import { InboxCard } from './InboxCard';

import { PageHeader } from '@/components/layouts';
import { Skeleton } from '@/components/ui/skeleton';
import { useBots, useInbox, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxItem, InboxResolveRequest } from '@/lib/api';
import { describeError } from '@/lib/errors';

/** Batch 2 极简无边框 Needs you 待处理清单（Batch 8 替换为完整 C27 Mission Control）。 */
export function MissionControlView() {
  const shell = useShell();
  const { t, pick } = useI18n();
  const botsQuery = useBots();
  const inboxQuery = useInbox({ limit: 100 });

  const bots = botsQuery.bots;
  const inbox = inboxQuery.items;

  const pendingItems = useMemo(
    () => inbox.filter((item) => item.state === 'pending'),
    [inbox],
  );

  const handleResolve = useCallback(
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
  const error = inboxQuery.error ?? botsQuery.error;

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <PageHeader>
        <h1 className="text-[13px] font-medium text-foreground">
          {pick({ zh: '待处理任务', en: 'Tasks · Needs you' })}
        </h1>
        {pendingItems.length > 0 && (
          <span className="rounded-full bg-secondary px-1.5 py-0.5 font-mono text-[11px] font-medium text-muted-foreground tabular-nums">
            {pendingItems.length > 99 ? '99+' : pendingItems.length}
          </span>
        )}
      </PageHeader>

      <div className="mx-auto flex w-full max-w-[720px] flex-col gap-3 px-5 py-6">
        {isLoading ? (
          <div className="flex flex-col gap-3" aria-hidden>
            <Skeleton className="h-24 w-full rounded-lg" />
            <Skeleton className="h-24 w-full rounded-lg" />
          </div>
        ) : error && inbox.length === 0 ? (
          <div
            role="alert"
            className="flex items-center justify-between rounded-lg border border-destructive/30 bg-card px-4 py-3 text-sm text-destructive"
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
        ) : pendingItems.length === 0 ? (
          <div className="flex items-center justify-center gap-2 py-14 text-sm text-muted-foreground">
            <span
              aria-hidden
              className="inline-grid size-5 place-items-center rounded-full bg-success/15 text-success"
            >
              <Check className="size-3" />
            </span>
            <span>{t('nav.inboxClear')}</span>
          </div>
        ) : (
          <div className="flex flex-col gap-2.5">
            {pendingItems.map((item) => (
              <InboxCard
                key={item.id}
                item={item}
                bot={bots.find((bot) => bot.id === item.bot_id)}
                onResolve={handleResolve}
              />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
