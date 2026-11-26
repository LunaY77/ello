import { useQuery } from '@tanstack/react-query';
import { ChevronLeft } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router';

import { NewTopic } from './NewTopic';
import { ReadState } from './ReadState';
import { TopicEditor } from './TopicEditor';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { paths } from '@/config/paths';
import { ConnectionBanner, queryKeys, useShell } from '@/features/connection';
import { ApiError, type MemoryTopic } from '@/lib/api';
import { describeError } from '@/lib/errors';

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
  const query = useQuery({
    queryKey: queryKeys.memoryTopic(name),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.memoryTopic(name, signal);
    },
    enabled: shell !== null,
  });
  const missing = query.error instanceof ApiError && query.error.status === 404;
  const topic = missing ? null : (query.data ?? null);
  const status = missing
    ? ('ready' as const)
    : query.isError
      ? ('error' as const)
      : topic
        ? ('ready' as const)
        : ('loading' as const);
  const error = !missing && query.error ? describeError(query.error) : null;
  // 看到过的第一版：之后它被删掉（外壳里变成没有）时编辑器不能跟着消失，主人写的内容要留着。
  const [seen, setSeen] = useState<MemoryTopic | null>(null);
  if (topic && !seen) setSeen(topic);
  return (
    <Page>
      <ReadState
        status={status}
        hasContent={seen !== null || missing}
        what="这条记忆"
        error={error}
        onRetry={() => void query.refetch()}
      >
        {seen ? (
          <TopicEditor key={seen.name} initial={seen} latest={topic} />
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
