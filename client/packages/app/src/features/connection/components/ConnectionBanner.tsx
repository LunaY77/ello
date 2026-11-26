import { PlugZap } from 'lucide-react';

import { useShell } from '../model/context';
import { useRetryCountdown } from '../model/use-retry-countdown';

import { useShellStore } from '@/store/shell';

/** 连通过之后断线：主区顶部一行说明，内容照常显示（可能不是最新的）。恢复后消失。 */
export function ConnectionBanner() {
  const shell = useShell();
  const connection = useShellStore((state) => state.connection);
  const seconds = useRetryCountdown(connection.nextRetryAt, connection.retryIn);

  if (connection.phase !== 'offline' || !connection.everLive) return null;

  return (
    <div
      role="status"
      className="flex shrink-0 items-center gap-2 border-b border-border bg-muted px-4 py-1.5 text-xs text-muted-foreground"
    >
      <PlugZap aria-hidden className="size-3.5 shrink-0 text-warning" />
      <span className="min-w-0 flex-1 truncate">
        {connection.reason === 'unavailable'
          ? '外壳暂时不可用'
          : '与外壳的连接断开'}
        ，显示的内容可能不是最新的
        {seconds > 0 ? ` · ${seconds} 秒后重试` : ''}
      </span>
      <button
        type="button"
        onClick={() => shell?.retryNow()}
        className="shrink-0 rounded-sm px-1 text-foreground underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
      >
        立即重试
      </button>
    </div>
  );
}
