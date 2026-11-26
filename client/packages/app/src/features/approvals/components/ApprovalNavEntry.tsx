import { ShieldQuestion } from 'lucide-react';
import { Link } from 'react-router';

import { paths } from '@/config/paths';
import { useRoute } from '@/lib/navigation';
import { useShellStore } from '@/store/shell';

/**
 * 侧栏里“审批”的入口。有待审批的请求时，右侧是警告色的数量；数量来自健康信息的
 * `approvals_pending`，不用打开审批页就能看到。
 */
export function ApprovalNavEntry({ onNavigate }: { onNavigate?: () => void }) {
  const route = useRoute();
  const pending = useShellStore((state) =>
    state.connection.phase === 'live'
      ? (state.connection.health?.counts.approvals_pending ?? 0)
      : 0,
  );
  return (
    <Link
      to={paths.approvals.getHref()}
      aria-current={route?.approvals ? 'page' : undefined}
      onClick={() => onNavigate?.()}
      className="mx-2 flex h-8 items-center gap-2 rounded-md px-3 text-sm text-sidebar-foreground transition-colors duration-[120ms] outline-none hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring aria-[current=page]:bg-sidebar-accent"
    >
      <ShieldQuestion aria-hidden className="size-4 text-muted-foreground" />
      <span className="flex-1 text-left">审批</span>
      {pending > 0 && (
        <span
          title={`有 ${pending} 条待审批请求`}
          aria-label={`有 ${pending} 条待审批请求`}
          className="min-w-4 rounded-full bg-warning/15 px-1 text-center text-2xs text-warning tabular-nums"
        >
          {pending}
        </span>
      )}
    </Link>
  );
}
