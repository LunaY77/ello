import { Link } from 'react-router';

import { DreamPanel } from './DreamPanel';
import { InstructionsPanel } from './InstructionsPanel';
import { TopicsPanel } from './TopicsPanel';

import { PageHeader } from '@/components/layouts';
import { MEMORY_TABS, paths, type MemoryTab } from '@/config/paths';
import { ConnectionBanner } from '@/features/connection';
import { cn } from '@/utils/cn';

const TAB_TEXT: Record<MemoryTab, string> = {
  topics: '记忆',
  instructions: '指令',
  dream: '整理的记录',
};

/** 记忆：Ello 记住了什么、你手写的指令、每次自动整理改了什么。 */
export function MemoryView({ tab }: { tab: MemoryTab }) {
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      <PageHeader>
        <h1 className="font-medium">记忆</h1>
      </PageHeader>
      <ConnectionBanner />
      <nav
        aria-label="记忆"
        className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] gap-1 px-6 pt-4"
      >
        {MEMORY_TABS.map((value) => (
          <Link
            key={value}
            to={paths.memory.getHref(value)}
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
        <div className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-col gap-4 px-6 pt-4 pb-10">
          {tab === 'topics' && <TopicsPanel />}
          {tab === 'instructions' && <InstructionsPanel />}
          {tab === 'dream' && <DreamPanel />}
        </div>
      </div>
    </div>
  );
}
