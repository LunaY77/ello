import { Breathing } from '@/components/status';
import type { Health } from '@/lib/api';
import { useShellStore } from '@/store/shell';
import { cn } from '@/utils/cn';

/**
 * 侧栏底部的外壳状态：连接是否正常、有几个运行、几条事件在排队，以及需要注意的异常
 * （模型来源出错、飞书没连上、有投递失败或不确定的消息、安静时段）。只显示有内容的项。
 */
export function ShellStatus() {
  const connection = useShellStore((state) => state.connection);
  const health = connection.health;
  const live = connection.phase === 'live';
  const items = live && health ? statusItems(health) : [];
  const running = live ? (health?.counts.running_runs ?? 0) : 0;
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-0.5 px-1 text-2xs text-muted-foreground">
      <div className="flex min-w-0 items-center gap-1.5">
        {running > 0 ? (
          <Breathing />
        ) : (
          <span
            aria-hidden
            className={cn(
              'size-1.5 shrink-0 rounded-full',
              live
                ? health?.status === 'degraded'
                  ? 'bg-warning'
                  : 'bg-muted-foreground'
                : 'bg-destructive',
            )}
          />
        )}
        <span className="truncate">
          {live ? (running > 0 ? `${running} 个运行中` : '外壳在线') : '未连接'}
          {live && health?.counts.pending_events
            ? ` · ${health.counts.pending_events} 条事件待处理`
            : ''}
        </span>
      </div>
      {items.map((item) => (
        <div
          key={item.text}
          className={cn(
            'truncate pl-3',
            item.tone === 'warn' && 'text-warning',
          )}
          title={item.title}
        >
          {item.text}
        </div>
      ))}
    </div>
  );
}

interface StatusItem {
  text: string;
  tone: 'warn' | 'info';
  title?: string;
}

/** 健康信息里值得主人注意的部分；某一项还没建成时字段为 null，跳过。 */
function statusItems(health: Health): StatusItem[] {
  const items: StatusItem[] = [];
  if (!health.model_source.ok)
    items.push({
      text: '模型来源出错',
      tone: 'warn',
      title: health.model_source.error ?? undefined,
    });
  const feishu = health.channels.feishu;
  if (feishu?.enabled && !feishu.connected)
    items.push({
      text: '飞书未连接',
      tone: 'warn',
      title: feishu.error ?? undefined,
    });
  const failed = health.counts.outbox_dead + health.counts.outbox_uncertain;
  if (failed > 0)
    items.push({ text: `${failed} 条消息投递异常`, tone: 'warn' });
  if (health.quiet_hours?.active)
    items.push({ text: '安静时段', tone: 'info' });
  return items;
}
