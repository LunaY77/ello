import { useMemo } from 'react';

import { useWatchApprovals } from '../model/use-approvals';

import { ApprovalItem } from './ApprovalItem';

import { AsyncState } from '@/components/async-state';
import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { ConnectionBanner } from '@/features/connection';
import type { Approval } from '@/lib/api';

const COLUMN = 'mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-col';

/** 审批页：等你回答的、已经回答过的历史，以及这些询问从哪来。 */
export function ApprovalsView() {
  const { pending, history, reload, loadMoreHistory } = useWatchApprovals();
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
            <AsyncState
              status={pending.status}
              hasContent={pending.items.length > 0}
              what="待回答的审批"
              error={pending.error}
              empty={
                <p className="text-sm text-muted-foreground">
                  现在没有要你回答的。Ello
                  想做需要你同意的事时，会出现在这里，也会发到飞书。
                </p>
              }
              skeletonCount={2}
              skeletonClassName="h-16"
              className="pt-0"
              onRetry={reload}
            >
              <ul className="flex flex-col gap-3">
                {waiting.map((approval) => (
                  <ApprovalItem key={approval.id} approval={approval} />
                ))}
              </ul>
            </AsyncState>
          </section>
          <section aria-label="已经回答的">
            <SectionTitle>已经回答的</SectionTitle>
            <AsyncState
              status={history.status}
              hasContent={
                history.items.length > 0 || history.nextCursor !== null
              }
              what="审批历史"
              error={history.error}
              empty={
                <p className="text-sm text-muted-foreground">
                  还没有回答过的审批。
                </p>
              }
              skeletonCount={2}
              skeletonClassName="h-16"
              className="pt-0"
              onRetry={reload}
            >
              <ul className="flex flex-col gap-2">
                {history.items.map((approval: Approval) => (
                  <ApprovalItem key={approval.id} approval={approval} />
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
                    onClick={loadMoreHistory}
                  >
                    {history.loadingMore ? '正在加载…' : '加载更多'}
                  </Button>
                </div>
              )}
            </AsyncState>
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
