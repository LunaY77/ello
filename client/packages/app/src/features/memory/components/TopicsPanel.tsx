import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, Plus, Search } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';

import { filterTopics, groupByType } from '../model/types';

import { ReadState } from './ReadState';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { paths } from '@/config/paths';
import { queryKeys, useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { MemoryProblem } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { relativeAgo } from '@/utils/format';

/** 记忆列表：按类型分组，可搜索；格式坏掉的文件单独列出来。 */
export function TopicsPanel() {
  const shell = useShell();
  const query_ = useQuery({
    queryKey: queryKeys.memoryList(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.memory(signal);
    },
    enabled: shell !== null,
  });
  const list = {
    status: query_.isError
      ? ('error' as const)
      : query_.data
        ? ('ready' as const)
        : ('loading' as const),
    topics: query_.data?.topics ?? [],
    problems: query_.data?.problems ?? [],
    error: query_.error ? describeError(query_.error) : null,
  };
  const now = useNow(list.topics.length > 0, 30_000);
  const [query, setQuery] = useState('');
  const shown = filterTopics(list.topics, query);
  const groups = groupByType(shown);
  const empty = list.topics.length === 0 && list.problems.length === 0;
  return (
    <ReadState
      status={list.status}
      hasContent={list.status === 'ready' || !empty}
      what="记忆"
      error={list.error}
      onRetry={() => void query_.refetch()}
    >
      <div className="flex items-center gap-2">
        <div className="relative flex-1">
          <Search
            aria-hidden
            className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
          />
          <Input
            type="search"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
            }}
            placeholder="在名字和描述里搜索"
            aria-label="搜索记忆"
            className="pl-9"
          />
        </div>
        <Button asChild>
          <Link to={paths.memory.getNewHref()}>
            <Plus />
            新建记忆
          </Link>
        </Button>
      </div>
      {list.status === 'error' && (
        <p role="alert" className="text-xs text-destructive">
          刷新失败{list.error ? `：${list.error.text}` : ''}，下面是上次读到的。
        </p>
      )}
      {empty && <EmptyState />}
      {!empty && list.topics.length > 0 && shown.length === 0 && (
        <p className="pt-2 text-sm text-muted-foreground">
          没有名字或描述里带「{query.trim()}」的记忆。
        </p>
      )}
      {groups.map((group) => (
        <section key={group.type} aria-label={group.info.label}>
          <h2 className="flex items-baseline gap-1.5 text-xs font-medium text-muted-foreground">
            {group.info.label}
            <span className="font-mono text-2xs font-normal">{group.type}</span>
            <span className="font-normal tabular-nums">
              {group.topics.length}
            </span>
          </h2>
          <p className="pt-0.5 pb-2 text-xs text-muted-foreground">
            {group.info.hint}
          </p>
          <ul className="divide-y divide-border overflow-hidden rounded-lg border border-border">
            {group.topics.map((topic) => (
              <li key={topic.name}>
                <Link
                  to={paths.memory.getTopicHref(topic.name)}
                  className="flex items-baseline gap-3 px-3 py-2.5 outline-none hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
                >
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="truncate font-mono text-sm font-medium">
                      {topic.name}
                    </span>
                    <span className="line-clamp-2 text-xs text-muted-foreground">
                      {topic.description}
                    </span>
                  </span>
                  <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                    {relativeAgo(topic.updated_at, now)}
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </section>
      ))}
      {list.problems.length > 0 && <Problems problems={list.problems} />}
    </ReadState>
  );
}

function EmptyState() {
  return (
    <div className="flex flex-col gap-2 pt-6 text-sm text-muted-foreground">
      <p className="text-base font-medium text-foreground">
        Ello 还没有记住什么
      </p>
      <p>
        聊天中遇到值得长期记住的事，Ello
        会自己记下来，比如你纠正过它的地方、你的习惯、一件事做到哪一步了。每天凌晨它还会自动整理一次，合并重复的、删掉过时的。
      </p>
      <p>你也可以点“新建记忆”，自己写一条。</p>
    </div>
  );
}

/** 读不出来的记忆文件：显示文件名和原因。它们不会被 Ello 读到，直到文件被改好或删掉。 */
function Problems({ problems }: { problems: readonly MemoryProblem[] }) {
  return (
    <section aria-label="读不出来的文件">
      <h2 className="flex items-center gap-1.5 text-xs font-medium text-warning">
        <AlertTriangle aria-hidden className="size-3.5" />有 {problems.length}{' '}
        个文件读不出来
      </h2>
      <p className="pt-0.5 pb-2 text-xs text-muted-foreground">
        这些文件在记忆目录里，但格式不对，Ello
        不会用它们。需要在外壳所在的机器上手动修好或删掉。
      </p>
      <ul className="divide-y divide-border overflow-hidden rounded-lg border border-warning/40">
        {problems.map((problem) => (
          <li key={problem.file} className="flex flex-col gap-0.5 px-3 py-2.5">
            <span className="font-mono text-sm break-all">{problem.file}</span>
            <span className="text-xs break-words text-muted-foreground">
              {problem.message}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
