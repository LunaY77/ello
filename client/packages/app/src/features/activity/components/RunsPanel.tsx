import { useEffect, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { RUN_STATUS_TEXT, runErrorText, triggerText } from '../model/labels';

import { LoadMore, PanelState, SectionTitle } from './PanelState';

import { ConfirmDialog } from '@/components/confirm';
import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Run } from '@/lib/api';
import { isConflict } from '@/lib/errors';
import { shellSelectors, useShellStore } from '@/store/shell';
import { cn } from '@/utils/cn';
import { clock, relativeAgo } from '@/utils/format';

/** 运行：正在跑的在前（可取消），其后是最近结束的；点一行打开它所在的会话。 */
export function RunsPanel() {
  const shell = useShell();
  const list = useShellStore(shellSelectors.activity('runs'));
  const hasRunning = list.items.some((run) => run.status === 'running');
  const now = useNow(hasRunning, 1000);
  useEffect(() => shell?.watchPanel('runs'), [shell]);
  // 子会话的运行要标出属于哪个父会话：会话对象 store 里还没有的读一次。
  const sessionIds = list.items.map((run) => run.session_id).join(' ');
  useEffect(() => {
    if (shell && sessionIds) shell.loadSessions(sessionIds.split(' '));
  }, [shell, sessionIds]);
  const running = list.items.filter((run) => run.status === 'running');
  const recent = list.items.filter((run) => run.status !== 'running');
  return (
    <PanelState
      list={list}
      what="运行"
      empty={
        <>现在没有在做的事。对 Ello 说一句话，它开始工作后会出现在这里。</>
      }
      onRetry={() => shell?.reloadPanel('runs')}
    >
      {running.length > 0 && (
        <section aria-label="正在运行">
          <SectionTitle count={running.length}>正在运行</SectionTitle>
          <ul className="flex flex-col gap-2">
            {running.map((run) => (
              <RunRow key={run.id} run={run} now={now} />
            ))}
          </ul>
        </section>
      )}
      {recent.length > 0 && (
        <section aria-label="最近">
          <SectionTitle>最近</SectionTitle>
          <ul className="flex flex-col gap-2">
            {recent.map((run) => (
              <RunRow key={run.id} run={run} now={now} />
            ))}
          </ul>
          <LoadMore
            list={list}
            onMore={() => void shell?.loadMorePanel('runs')}
          />
        </section>
      )}
    </PanelState>
  );
}

function RunRow({ run, now }: { run: Run; now: number }) {
  const shell = useShell();
  const scheduled = useShellStore(
    (state) => state.sessions[run.session_id]?.timer_id != null,
  );
  const parentId = useShellStore(
    (state) => state.sessions[run.session_id]?.parent_id ?? null,
  );
  const parentTitle = useShellStore((state) =>
    parentId ? state.sessions[parentId]?.title?.trim() || '新会话' : null,
  );
  useEffect(() => {
    if (shell && parentId) shell.loadSessions([parentId]);
  }, [shell, parentId]);
  const delegated = parentId !== null;
  const [confirming, setConfirming] = useState(false);
  const running = run.status === 'running';
  const started = Date.parse(run.started_at);
  const ended = run.ended_at ? Date.parse(run.ended_at) : now;
  const error = runErrorText(run);
  const title = run.session_title?.trim() || '新会话';
  return (
    <li
      className={cn(
        'flex items-start gap-2 rounded-lg border border-border px-3 py-2.5 transition-colors duration-[120ms] hover:bg-accent/40',
        run.status === 'failed' && 'border-destructive/40',
      )}
    >
      <Link
        to={routeHref(run.session_id)}
        className="flex min-w-0 flex-1 flex-col gap-1 rounded-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      >
        <span className="flex items-center gap-2 text-sm">
          {running && <Breathing label="运行中" />}
          {delegated && (
            <span className="shrink-0 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground">
              {run.agent}
            </span>
          )}
          <span className="min-w-0 flex-1 truncate font-medium" title={title}>
            {title}
          </span>
          <span
            className={cn(
              'shrink-0 text-2xs text-muted-foreground',
              run.status === 'failed' && 'text-destructive',
              run.status === 'interrupted' && 'text-warning',
              running && 'text-success',
            )}
          >
            {RUN_STATUS_TEXT[run.status]}
          </span>
        </span>
        <span className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground tabular-nums">
          <span>
            {delegated
              ? `Ello 在「${parentTitle ?? '…'}」里委派`
              : triggerText(run, scheduled)}
          </span>
          <span aria-hidden>·</span>
          <span>
            {running
              ? `${relativeAgo(started, now)}开始`
              : relativeAgo(started, now)}
          </span>
          <span aria-hidden>·</span>
          <span>
            {running
              ? `已运行 ${clock(ended - started)}`
              : `用时 ${clock(ended - started)}`}
          </span>
        </span>
        {error && (
          <span className="text-xs break-words text-destructive">{error}</span>
        )}
      </Link>
      {running && (
        <>
          <Button
            variant="ghost"
            size="xs"
            aria-label={`取消运行：${title}`}
            onClick={() => {
              setConfirming(true);
            }}
          >
            取消
          </Button>
          <ConfirmDialog
            open={confirming}
            onOpenChange={setConfirming}
            title="取消这次运行？"
            description={`Ello 会停下「${title}」正在做的事。已经完成的部分不会撤销。`}
            confirmLabel="取消这次运行"
            destructive
            onConfirm={async () => {
              if (!shell) return;
              try {
                await shell.cancelRun(run.id);
              } catch (error) {
                if (!isConflict(error)) throw error;
                toast.error('这次运行已经结束了，列表已更新。');
                return;
              }
              toast('已取消这次运行');
            }}
          />
        </>
      )}
    </li>
  );
}
