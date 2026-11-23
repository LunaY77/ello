import { Link } from 'react-router';

import { MessagesPanel } from './MessagesPanel';
import { RunsPanel } from './RunsPanel';
import { TimersPanel } from './TimersPanel';

import { PageHeader } from '@/components/layouts';
import { ACTIVITY_TABS, paths, type ActivityTab } from '@/config/paths';
import { ConnectionBanner } from '@/features/connection';
import { cn } from '@/utils/cn';

const TAB_TEXT: Record<ActivityTab, string> = {
  runs: '运行',
  timers: '定时器',
  messages: '主动消息',
};

/** “进行中的事”：正在跑和刚跑完的运行、定时器（跟进与日程）、Ello 主动发给主人的消息。 */
export function ActivityView({ tab }: { tab: ActivityTab }) {
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      <PageHeader>
        <h1 className="font-medium">进行中的事</h1>
      </PageHeader>
      <ConnectionBanner />
      <nav
        aria-label="进行中的事"
        className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] gap-1 px-6 pt-4"
      >
        {ACTIVITY_TABS.map((value) => (
          <Link
            key={value}
            to={paths.activity.getHref(value)}
            aria-current={value === tab ? 'page' : undefined}
            className={cn(
              'rounded-md px-3 py-1 text-sm text-muted-foreground transition-colors duration-[120ms] outline-none hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring',
              value === tab && 'bg-accent font-medium text-foreground',
            )}
          >
            {TAB_TEXT[value]}
          </Link>
        ))}
      </nav>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-col gap-6 px-6 pt-4 pb-10">
          {tab === 'runs' && <RunsPanel />}
          {tab === 'timers' && <TimersPanel />}
          {tab === 'messages' && <MessagesPanel />}
        </div>
      </div>
    </div>
  );
}
