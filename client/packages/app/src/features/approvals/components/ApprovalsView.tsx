import { useMemo } from 'react';

import { useWatchApprovals } from '../model/use-approvals';

import { ApprovalItem } from './ApprovalItem';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { ConnectionBanner, useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Approval } from '@/lib/api';
import type { PagedList } from '@/store/shell';

const COLUMN = 'mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-col';

/** 审批页：等你回答的、已经回答过的历史，以及这些询问从哪来。 */
export function ApprovalsView() {
  const shell = useShell();
  const { pending, history } = useWatchApprovals();
  const now = useNow(true, 30_000);
  // 等回答的从最早的开始：先提出的先处理。
  const waiting = useMemo(
    () => [...pending.items].sort((a, b) => a.id - b.id),
    [pending.items],
  );
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      <PageHeader>
        <h1 className="font-medium">审批</h1>
      </PageHeader>
      <ConnectionBanner />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className={`${COLUMN} gap-6 px-6 pt-5 pb-10`}>
          <RulesNote />
          <section aria-label="等你回答">
            <SectionTitle count={waiting.length}>等你回答</SectionTitle>
            <ListState
              list={pending}
              what="待回答的审批"
              empty="现在没有要你回答的。Ello 想做需要你同意的事时，会出现在这里，也会发到飞书。"
              onRetry={() => shell?.reloadApprovals()}
            >
              <ul className="flex flex-col gap-3">
                {waiting.map((approval) => (
                  <ApprovalItem
                    key={approval.id}
                    approval={approval}
                    now={now}
                  />
                ))}
              </ul>
            </ListState>
          </section>
          <section aria-label="已经回答的">
            <SectionTitle>已经回答的</SectionTitle>
            <ListState
              list={history}
              what="审批历史"
              empty="还没有回答过的审批。"
              more={history.nextCursor !== null}
              onRetry={() => shell?.reloadApprovals()}
            >
              <ul className="flex flex-col gap-2">
                {history.items.map((approval: Approval) => (
                  <ApprovalItem
                    key={approval.id}
                    approval={approval}
                    now={now}
                  />
                ))}
              </ul>
              {history.nextCursor && (
                <div className="flex flex-col items-start gap-1 pt-3">
                  {!history.items.length && (
                    <p className="text-sm text-muted-foreground">
                      最近的审批都还在等你回答，回答过的在更早的记录里。
                    </p>
                  )}
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={history.loadingMore}
                    onClick={() => void shell?.loadMoreApprovalHistory()}
                  >
                    {history.loadingMore ? '正在加载…' : '加载更多'}
                  </Button>
                </div>
              )}
            </ListState>
          </section>
        </div>
      </div>
    </div>
  );
}

/** 这些询问从哪来、怎么改。App 不编辑规则。 */
function RulesNote() {
  return (
    <p className="text-xs leading-relaxed text-muted-foreground">
      这些询问来自你在 <span className="font-mono">config.toml</span> 的{' '}
      <span className="font-mono">[permissions]</span>{' '}
      里写的规则：命中规则的操作 Ello 不会直接做，先停在这里等你回答。
      要增减规则，改配置文件后重启 Ello；App 里不能改。
      你也可以在飞书里回复「同意 编号」或「拒绝 编号」。
    </p>
  );
}

function SectionTitle({
  children,
  count,
}: {
  children: string;
  count?: number;
}) {
  return (
    <h2 className="flex items-baseline gap-1.5 pb-2 text-xs font-medium text-muted-foreground">
      {children}
      {count !== undefined && count > 0 && (
        <span className="font-normal tabular-nums">{count}</span>
      )}
    </h2>
  );
}

function ListState({
  list,
  what,
  empty,
  onRetry,
  more = false,
  children,
}: {
  list: PagedList<Approval>;
  what: string;
  empty: string;
  onRetry: () => void;
  /** 已读到的一行都没有、但后面还有页：显示 children（里面有加载更多），不显示空状态。 */
  more?: boolean;
  children: React.ReactNode;
}) {
  if (!list.items.length && list.status === 'loading')
    return (
      <div className="flex flex-col gap-3" aria-hidden>
        {[0, 1].map((index) => (
          <Skeleton
            key={index}
            className="h-16 animate-shimmer rounded-lg bg-muted"
          />
        ))}
      </div>
    );
  if (!list.items.length && list.status === 'error')
    return (
      <div className="flex flex-col items-start gap-2 text-sm">
        <p role="alert" className="text-destructive">
          读取{what}失败{list.error ? `：${list.error.text}` : ''}
        </p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          重试
        </Button>
      </div>
    );
  if (!list.items.length && !more)
    return <p className="text-sm text-muted-foreground">{empty}</p>;
  return <>{children}</>;
}
