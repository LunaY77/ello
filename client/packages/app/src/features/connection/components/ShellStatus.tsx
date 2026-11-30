import { Breathing } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import type { Health } from '@/lib/api';
import { healthReasons, openReason } from '@/lib/health';
import { useShellStore } from '@/store/shell';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

/**
 * 侧栏底部的服务状态：连接是否正常、有几个任务、几条事件在排队，以及异常项
 * （模型配置出错、飞书没连上、有投递失败或不确定的消息、免打扰时段）。只显示有内容的项。
 */
export function ShellStatus() {
  const { pick } = useI18n();
  const connection = useShellStore((state) => state.connection);
  const health = connection.health;
  const live = connection.phase === 'live';
  const items = live && health ? statusItems(health) : [];
  const running = live ? (health?.counts.running_runs ?? 0) : 0;
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-0.5 px-1 text-2xs text-muted-foreground">
      <button
        type="button"
        title={pick({ zh: '服务状态', en: 'Service status' })}
        onClick={() => {
          getUiState().openSettings('status');
        }}
        className="flex min-w-0 items-center gap-1.5 rounded-sm text-left underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
      >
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
          {live
            ? running > 0
              ? pick({
                  zh: `${running} 个任务运行中`,
                  en: `${running} running`,
                })
              : pick({ zh: '服务在线', en: 'Online' })
            : pick({ zh: '未连接', en: 'Disconnected' })}
          {live && health?.counts.pending_events
            ? pick({
                zh: ` · ${health.counts.pending_events} 条事件待处理`,
                en: ` · ${health.counts.pending_events} pending`,
              })
            : ''}
        </span>
      </button>
      {items.map((item) => {
        const className = cn(
          'truncate pl-3 text-left',
          item.tone === 'warn' && 'text-warning',
        );
        return item.onOpen ? (
          <button
            key={item.text}
            type="button"
            title={item.title}
            onClick={item.onOpen}
            className={cn(
              className,
              'rounded-sm underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring',
            )}
          >
            {item.text}
          </button>
        ) : (
          <div key={item.text} className={className} title={item.title}>
            {item.text}
          </div>
        );
      })}
    </div>
  );
}

interface StatusItem {
  text: string;
  tone: 'warn' | 'info';
  title?: string;
  /** 有的话这一项是个入口，点了去对应的列表。 */
  onOpen?: () => void;
}

/** 健康信息里值得你注意的部分：`degraded` 的原因（说法与设置里的状态页一致），加免打扰时段。 */
function statusItems(health: Health): StatusItem[] {
  const items: StatusItem[] = healthReasons(health).map((reason) => ({
    text: reason.short,
    tone: 'warn',
    title: reason.raw ?? reason.todo,
    onOpen: () => {
      const ui = getUiState();
      openReason(reason.target, {
        openSettings: ui.openSettings,
        closeDialogs: () => {
          ui.openDialog(null);
        },
      });
    },
  }));
  if (health.quiet_hours?.active) {
    const until = health.quiet_hours.until
      ? timeOfDay(health.quiet_hours.until)
      : '';
    items.push({
      text: until ? `免打扰时段，到 ${until}` : '免打扰时段',
      tone: 'info',
    });
  }
  return items;
}
