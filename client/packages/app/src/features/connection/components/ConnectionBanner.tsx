import { PlugZap } from 'lucide-react';

import { useShell } from '../model/context';
import { useRetryCountdown } from '../model/use-retry-countdown';

import { useI18n } from '@/hooks/use-i18n';
import { useConnectionView } from '@/store/connection';

/** 连通过之后断线：主区顶部一行说明，内容照常显示（可能不是最新的）。恢复后消失。 */
export function ConnectionBanner() {
  const { pick } = useI18n();
  const shell = useShell();
  const connection = useConnectionView();
  const seconds = useRetryCountdown(connection.nextRetryAt, connection.retryIn);

  if (connection.phase !== 'offline' || !connection.everLive) return null;

  const summary =
    connection.reason === 'unavailable'
      ? pick({
          zh: '服务暂时不可用，显示的内容可能不是最新的',
          en: 'Service temporarily unavailable; shown content may be outdated',
        })
      : pick({
          zh: '与服务的连接断开，显示的内容可能不是最新的',
          en: 'Disconnected from service; shown content may be outdated',
        });

  return (
    <div
      role="status"
      className="flex shrink-0 items-center gap-2 border-b border-border bg-muted px-4 py-1.5 text-xs text-muted-foreground"
    >
      <PlugZap aria-hidden className="size-3.5 shrink-0 text-warning" />
      <span className="min-w-0 flex-1 truncate">
        {summary}
        {seconds > 0
          ? pick({
              zh: ` · ${seconds} 秒后重试`,
              en: ` · Retrying in ${seconds}s`,
            })
          : ''}
      </span>
      <button
        type="button"
        onClick={() => shell?.retryNow()}
        className="shrink-0 rounded-sm px-1 whitespace-nowrap text-foreground underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
      >
        {pick({ zh: '立即重试', en: 'Retry now' })}
      </button>
    </div>
  );
}
