import type { ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import type { PagedList } from '@/lib/query-list';

/**
 * 一个面板的三种状态：还没读到（骨架）、读取失败（原因加重试）、空（说明）。读到内容时显示 children。
 * 已有内容时重读失败不遮住内容。
 */
export function PanelState<T>({
  list,
  what,
  empty,
  onRetry,
  children,
}: {
  list: PagedList<T>;
  /** 读取失败时的主语，例如“运行”。 */
  what: string;
  empty: ReactNode;
  onRetry: () => void;
  children: ReactNode;
}) {
  if (!list.items.length && list.status === 'loading')
    return (
      <div className="flex flex-col gap-3 pt-2" aria-hidden>
        {[0, 1, 2].map((index) => (
          <Skeleton
            key={index}
            className="h-12 animate-shimmer rounded-lg bg-muted"
          />
        ))}
      </div>
    );
  if (!list.items.length && list.status === 'error')
    return (
      <div className="flex flex-col items-start gap-2 pt-2 text-sm">
        <p role="alert" className="text-destructive">
          读取{what}失败{list.error ? `：${list.error.text}` : ''}
          {list.error?.code && (
            <span className="ml-2 font-mono text-2xs text-muted-foreground">
              {list.error.code}
            </span>
          )}
        </p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          重试
        </Button>
      </div>
    );
  if (!list.items.length)
    return <div className="pt-6 text-sm text-muted-foreground">{empty}</div>;
  return <>{children}</>;
}

export function SectionTitle({
  children,
  count,
  hint,
}: {
  children: ReactNode;
  count?: number;
  /** 标题后面淡一点的一句说明。 */
  hint?: string;
}) {
  return (
    <h2 className="flex items-baseline gap-1.5 pb-2 text-xs font-medium text-muted-foreground">
      {children}
      {count !== undefined && (
        <span className="font-normal tabular-nums">{count}</span>
      )}
      {hint && <span className="font-normal">· {hint}</span>}
    </h2>
  );
}

/** 列表末尾：还有下一页时的“加载更多”。 */
export function LoadMore({
  list,
  onMore,
}: {
  list: Pick<PagedList<unknown>, 'nextCursor' | 'loadingMore'>;
  onMore: () => void;
}) {
  if (!list.nextCursor) return null;
  return (
    <div className="pt-3">
      <Button
        variant="ghost"
        size="sm"
        disabled={list.loadingMore}
        onClick={onMore}
      >
        {list.loadingMore ? '正在加载…' : '加载更多'}
      </Button>
    </div>
  );
}
