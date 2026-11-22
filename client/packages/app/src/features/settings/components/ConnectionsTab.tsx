import { Button } from '@/components/ui/button';
import { useConnectionEntries, useConnectionEnv } from '@/features/connection';
import { connectFailureText } from '@/lib/errors';
import { useConnectionView } from '@/store/connections';
import { cn } from '@/utils/cn';

/** 设置的“连接”分区：当前连接的状态与重试；Web 版另有“退出”。 */
export function ConnectionsTab() {
  const { logout } = useConnectionEnv();
  const entries = useConnectionEntries();
  const local = entries.find((entry) => entry.kind === 'local');
  const origin = entries.find((entry) => entry.kind === 'origin');
  return (
    <div className="flex flex-col gap-3 text-sm">
      {local && (
        <ConnectionCard
          id={local.id}
          label={local.label}
          address=""
          onRetry={() => local.client.retry().catch(() => undefined)}
        />
      )}
      {origin && (
        <ConnectionCard
          id={origin.id}
          label={`当前 Server · ${origin.label}`}
          address={location.origin}
          onRetry={() => origin.client.retry().catch(() => undefined)}
        />
      )}
      {logout && (
        <div>
          <Button variant="outline" size="sm" onClick={logout}>
            退出
          </Button>
        </div>
      )}
    </div>
  );
}

function ConnectionCard({
  id,
  label,
  address,
  onRetry,
}: {
  id: string;
  label: string;
  address: string;
  onRetry(): void;
}) {
  const connection = useConnectionView(id, (state) => state?.connection);
  const status = connection?.status;
  const text =
    status === 'connected'
      ? '已连接'
      : status === 'reconnecting'
        ? '正在重连'
        : status === 'unavailable'
          ? connectFailureText(connection!.failure).text
          : status === 'connecting'
            ? '正在连接'
            : '未连接';
  return (
    <div className="flex items-center gap-3 rounded-lg border border-border bg-card px-4 py-3">
      <span
        aria-hidden
        className={cn(
          'size-2 shrink-0 rounded-full',
          status === 'connected'
            ? 'bg-success'
            : status === 'unavailable'
              ? 'bg-destructive'
              : 'bg-warning',
        )}
      />
      <div className="min-w-0 flex-1">
        <div className="font-medium">{label}</div>
        {address && (
          <div className="truncate font-mono text-2xs text-muted-foreground">
            {address}
          </div>
        )}
      </div>
      <span className="shrink-0 text-xs text-muted-foreground">{text}</span>
      {status !== 'connected' &&
        status !== 'connecting' &&
        status !== undefined && (
          <Button size="sm" variant="outline" onClick={onRetry}>
            {text === '本机服务未运行' ? '启动' : '重试'}
          </Button>
        )}
    </div>
  );
}
