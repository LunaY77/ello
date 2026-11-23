import { ChevronLeft } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router';

import { NewTopic } from './NewTopic';
import { ReadState } from './ReadState';
import { TopicEditor } from './TopicEditor';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { paths } from '@/config/paths';
import { ConnectionBanner, useShell } from '@/features/connection';
import type { MemoryTopic } from '@/lib/api';
import { shellSelectors, useShellStore } from '@/store/shell';

function Page({ children }: { children: ReactNode }) {
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      <PageHeader>
        <Link
          to={paths.memory.getHref()}
          className="flex items-center gap-1 rounded-sm text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronLeft aria-hidden className="size-4" />
          记忆
        </Link>
      </PageHeader>
      <ConnectionBanner />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-col gap-4 px-6 pt-6 pb-10">
          {children}
        </div>
      </div>
    </div>
  );
}

/** 一条记忆的页：跟着变化通知更新；被删掉时说明。 */
export function MemoryTopicView({ name }: { name: string }) {
  const shell = useShell();
  const state = useShellStore(shellSelectors.topic(name));
  useEffect(() => shell?.watchTopic(name), [shell, name]);
  // 看到过的第一版：之后它被删掉（外壳里变成没有）时编辑器不能跟着消失，主人写的内容要留着。
  const [seen, setSeen] = useState<MemoryTopic | null>(null);
  if (state.topic && !seen) setSeen(state.topic);
  return (
    <Page>
      <ReadState
        status={state.status === 'missing' ? 'ready' : state.status}
        hasContent={seen !== null || state.status === 'missing'}
        what="这条记忆"
        error={state.error}
        onRetry={() => shell?.reloadTopic(name)}
      >
        {seen ? (
          <TopicEditor key={seen.name} initial={seen} latest={state.topic} />
        ) : (
          <div className="flex flex-col items-start gap-2 text-sm">
            <p>没有找到这条记忆（{name}），可能已经被删掉了。</p>
            <Button asChild variant="outline" size="sm">
              <Link to={paths.memory.getHref()}>回到记忆列表</Link>
            </Button>
          </div>
        )}
      </ReadState>
    </Page>
  );
}

export function NewTopicView() {
  return (
    <Page>
      <NewTopic />
    </Page>
  );
}
