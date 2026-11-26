import { useEffect } from 'react';
import { Link } from 'react-router';

import { LoadMore, PanelState, SectionTitle } from './PanelState';

import { DeliveryMark, ResolveActions } from '@/components/delivery';
import { routeHref } from '@/config/paths';
import { useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { OutboxRow } from '@/lib/api';
import { shellSelectors, useShellStore } from '@/store/shell';
import { cn } from '@/utils/cn';
import { relativeAgo } from '@/utils/format';

/** 主动消息：先是需要你看一眼的投递（不确定、已放弃），再是 Ello 主动发给你的全部消息，新的在前。 */
export function MessagesPanel() {
  const shell = useShell();
  const proactive = useShellStore(shellSelectors.activity('proactive'));
  const attention = useShellStore(shellSelectors.activity('attention'));
  const now = useNow(true, 30_000);
  useEffect(() => {
    if (!shell) return;
    const stops = [
      shell.watchPanel('proactive'),
      shell.watchPanel('attention'),
    ];
    return () => {
      stops.forEach((stop) => {
        stop();
      });
    };
  }, [shell]);
  const sessionIds = [...attention.items, ...proactive.items]
    .map((row) => row.session_id)
    .filter((id): id is string => Boolean(id))
    .join(',');
  useEffect(() => {
    if (sessionIds) shell?.loadSessions(sessionIds.split(','));
  }, [shell, sessionIds]);
  return (
    <>
      {attention.items.length > 0 && (
        <section aria-label="需要你看一眼">
          <SectionTitle count={attention.items.length}>
            需要你看一眼
          </SectionTitle>
          <ul className="flex flex-col gap-2">
            {attention.items.map((row) => (
              <MessageRow key={row.id} row={row} now={now} resolvable />
            ))}
          </ul>
        </section>
      )}
      <section aria-label="Ello 主动发给你的">
        <SectionTitle>Ello 主动发给你的</SectionTitle>
        <PanelState
          list={proactive}
          what="主动消息"
          empty={
            <>
              Ello
              还没有主动找过你。到点提醒、做完一件事后告诉你，都会出现在这里。
            </>
          }
          onRetry={() => shell?.reloadPanel('proactive')}
        >
          <ul className="flex flex-col gap-2">
            {proactive.items.map((row) => (
              <MessageRow key={row.id} row={row} now={now} />
            ))}
          </ul>
          <LoadMore
            list={proactive}
            onMore={() => void shell?.loadMorePanel('proactive')}
          />
        </PanelState>
      </section>
    </>
  );
}

function MessageRow({
  row,
  now,
  resolvable = false,
}: {
  row: OutboxRow;
  now: number;
  resolvable?: boolean;
}) {
  const shell = useShell();
  const title = useShellStore((state) =>
    row.session_id ? state.sessions[row.session_id]?.title : null,
  );
  return (
    <li
      className={cn(
        'flex flex-col gap-2 rounded-lg border border-border px-3 py-2.5',
        row.status === 'dead' && 'border-destructive/40',
        row.status === 'uncertain' && 'border-warning/50',
      )}
    >
      <div className="flex items-center gap-2 text-2xs text-muted-foreground">
        <DeliveryMark row={row} now={now} />
        <span aria-hidden>·</span>
        <span className="tabular-nums">{relativeAgo(row.created_at, now)}</span>
        <span className="flex-1" />
        {row.session_id && (
          <Link
            to={routeHref(row.session_id)}
            className="max-w-[40%] truncate rounded-sm underline-offset-2 outline-none hover:text-foreground hover:underline focus-visible:outline-2 focus-visible:outline-ring"
          >
            {title?.trim() || '打开会话'}
          </Link>
        )}
      </div>
      <p className="line-clamp-4 text-sm whitespace-pre-wrap">{row.text}</p>
      {row.status === 'dead' && row.error && (
        <p className="text-xs text-destructive">{row.error}</p>
      )}
      {resolvable && row.status === 'uncertain' && (
        <ResolveActions
          row={row}
          onResolve={async (action) => {
            await shell?.resolveOutbox(row.id, action);
          }}
        />
      )}
    </li>
  );
}
