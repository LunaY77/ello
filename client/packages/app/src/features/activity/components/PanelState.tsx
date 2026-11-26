import type { ReactNode } from 'react';

import { AsyncState } from '@/components/async-state';
import { Button } from '@/components/ui/button';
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
  return (
    <AsyncState
      status={list.status}
      hasContent={list.items.length > 0}
      what={what}
      error={list.error}
      empty={empty}
      onRetry={onRetry}
    >
      {children}
    </AsyncState>
  );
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
