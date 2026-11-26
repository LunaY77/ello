import { ChevronRight } from 'lucide-react';
import { useState } from 'react';

import {
  useTimerHistoryQuery,
  useTimersQuery,
} from '../model/use-activity-queries';

import { LoadMore, PanelState, SectionTitle } from './PanelState';
import { TimerRow } from './TimerRow';

import { AsyncState } from '@/components/async-state';
import type { Timer } from '@/lib/api';
import { cn } from '@/utils/cn';

const EXAMPLE = '“明天早上 9 点提醒我开会”或“每个工作日早上整理邮件”';

/** 定时器：跟进（一次性）与日程（重复）分开显示，完成和取消的默认折起。App 不建定时器，只看、暂停、恢复、删除。 */
export function TimersPanel() {
  const { list, reload, loadMore } = useTimersQuery();
  const followups = list.items.filter((timer) => timer.kind === 'followup');
  const schedules = list.items.filter((timer) => timer.kind === 'schedule');
  return (
    <PanelState
      list={list}
      what="定时器"
      empty={
        <>
          <NoLiveTimers />
          <TimerHistory />
        </>
      }
      onRetry={reload}
    >
      {followups.length > 0 && (
        <TimerSection
          title="跟进"
          hint="一次性，到点提醒一次"
          timers={followups}
        />
      )}
      {schedules.length > 0 && (
        <TimerSection title="日程" hint="按时间重复" timers={schedules} />
      )}
      <LoadMore list={list} onMore={loadMore} />
      <TimerHistory />
    </PanelState>
  );
}

function NoLiveTimers() {
  return (
    <p className="pt-2 pb-4 text-sm text-muted-foreground">
      现在没有等着触发的定时器。对 Ello 说一句就行，比如{EXAMPLE}。
    </p>
  );
}

/** 已完成和已取消的历史：展开时才读，分页。 */
function TimerHistory() {
  const [open, setOpen] = useState(false);
  const { list, reload, loadMore } = useTimerHistoryQuery(open);
  const items = [...list.items].sort((a, b) => b.id - a.id);
  return (
    <section aria-label="已结束">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => {
          setOpen((value) => !value);
        }}
        className="flex items-center gap-1 rounded-sm text-xs font-medium text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3.5 transition-transform duration-[120ms]',
            open && 'rotate-90',
          )}
        />
        已完成和已取消
        {open && list.status === 'ready' && (
          <span className="font-normal tabular-nums">
            {items.length}
            {list.nextCursor ? '+' : ''}
          </span>
        )}
      </button>
      {open && (
        <div className="pt-2">
          <AsyncState
            status={list.status}
            hasContent={items.length > 0}
            what="已结束的定时器"
            error={list.error}
            empty={
              <p className="text-2xs text-muted-foreground">
                还没有已结束的定时器。
              </p>
            }
            skeletonCount={2}
            skeletonClassName="h-10"
            className="pt-0"
            onRetry={reload}
          >
            <ul className="flex flex-col gap-2">
              {items.map((timer) => (
                <TimerRow key={timer.id} timer={timer} />
              ))}
            </ul>
            <LoadMore list={list} onMore={loadMore} />
          </AsyncState>
        </div>
      )}
    </section>
  );
}

function TimerSection({
  title,
  hint,
  timers,
}: {
  title: string;
  hint: string;
  timers: Timer[];
}) {
  return (
    <section aria-label={title}>
      <SectionTitle count={timers.length} hint={hint}>
        {title}
      </SectionTitle>
      <ul className="flex flex-col gap-2">
        {timers.map((timer) => (
          <TimerRow key={timer.id} timer={timer} />
        ))}
      </ul>
    </section>
  );
}
