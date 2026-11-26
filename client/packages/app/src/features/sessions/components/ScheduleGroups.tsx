import { BellRing, ChevronRight } from 'lucide-react';
import { useState } from 'react';

import type { ScheduleGroup } from '../model/groups';

import { SessionTree } from './SessionTree';

import { RelativeTime } from '@/components/time';
import { cn } from '@/utils/cn';

interface Props {
  groups: readonly ScheduleGroup[];
  current: string | null;
  now?: number;
  onRename: (id: string, title: string) => Promise<void>;
  onNavigate?: () => void;
}

/** 日程产生的会话：每个日程一组，默认折起，只显示日程名、会话数和最近一次的时间。 */
export function ScheduleGroups({
  groups,
  current,
  now,
  onRename,
  onNavigate,
}: Props) {
  if (!groups.length) return null;
  return (
    <section aria-label="日程" className="pt-1">
      <div className="px-5 pt-1 pb-0.5 text-2xs text-muted-foreground">
        日程
      </div>
      {groups.map((group) => (
        <Group
          key={group.timerId}
          group={group}
          current={current}
          now={now}
          onRename={onRename}
          onNavigate={onNavigate}
        />
      ))}
    </section>
  );
}

function Group({
  group,
  current,
  now,
  onRename,
  onNavigate,
}: Omit<Props, 'groups'> & { group: ScheduleGroup }) {
  const hasCurrent = group.sessions.some((session) => session.id === current);
  const [override, setOverride] = useState<{
    current: string | null;
    open: boolean;
  } | null>(null);
  // 正在看的会话在这一组里时默认展开，但允许主人手动收起（三态切换）。
  const open =
    override !== null && override.current === current
      ? override.open
      : hasCurrent;
  return (
    <div role="group" aria-label={group.name}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => {
          setOverride({ current, open: !open });
        }}
        className="mx-2 flex h-8 w-[calc(100%-1rem)] items-center gap-1.5 rounded-md pr-3 pl-2 text-sm transition-colors duration-[120ms] outline-none hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
            open && 'rotate-90',
          )}
        />
        <BellRing
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
        <span className="min-w-0 flex-1 truncate text-left" title={group.name}>
          {group.name}
        </span>
        <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
          {group.sessions.length} ·{' '}
          <RelativeTime value={group.latest} now={now} />
        </span>
      </button>
      {open && (
        <div className="pl-3">
          {group.sessions.map((session) => (
            <SessionTree
              key={session.id}
              session={session}
              current={current}
              now={now}
              onRename={onRename}
              onNavigate={onNavigate}
            />
          ))}
        </div>
      )}
    </div>
  );
}
