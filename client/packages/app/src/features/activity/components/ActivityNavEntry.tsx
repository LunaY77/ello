import { Activity } from 'lucide-react';
import { Link } from 'react-router';

import { Breathing } from '@/components/status';
import { paths } from '@/config/paths';
import { useRoute } from '@/lib/navigation';
import { useShellStore } from '@/store/shell';

/**
 * 侧栏里“进行中的事”的入口。右侧的徽标来自健康信息：有运行在跑时是呼吸点加个数，
 * 有投递不确定或失败时是警告色的数字。
 */
export function ActivityNavEntry({ onNavigate }: { onNavigate?: () => void }) {
  const route = useRoute();
  const counts = useShellStore((state) =>
    state.connection.phase === 'live' ? state.connection.health?.counts : null,
  );
  const running = counts?.running_runs ?? 0;
  const attention =
    (counts?.outbox_dead ?? 0) + (counts?.outbox_uncertain ?? 0);
  return (
    <Link
      to={paths.activity.getHref()}
      aria-current={route?.activity ? 'page' : undefined}
      onClick={() => onNavigate?.()}
      className="mx-2 flex h-8 items-center gap-2 rounded-md px-3 text-sm text-sidebar-foreground transition-colors duration-[120ms] outline-none hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring aria-[current=page]:bg-sidebar-accent"
    >
      <Activity aria-hidden className="size-4 text-muted-foreground" />
      <span className="flex-1 text-left">进行中的事</span>
      {attention > 0 && (
        <span
          title={`${attention} 条消息投递异常`}
          className="min-w-4 rounded-full bg-warning/15 px-1 text-center text-2xs text-warning tabular-nums"
        >
          {attention}
        </span>
      )}
      {running > 0 && (
        <span className="flex items-center gap-1 text-2xs text-muted-foreground tabular-nums">
          <Breathing label="运行中" />
          {running}
        </span>
      )}
    </Link>
  );
}
