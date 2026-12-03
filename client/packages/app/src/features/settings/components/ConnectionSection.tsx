import { Button } from '@/components/ui/button';
import { useConnection } from '@/features/connection';
import { shellSelectors, useShellStore } from '@/store/shell';

/** 设置里的“连接”：现在连的是哪个服务、Token 从哪来；可以换一个连接或断开并清除 Token。 */
export function ConnectionSection() {
  const { boot, disconnect } = useConnection();
  const health = useShellStore(shellSelectors.health);
  if (boot.kind !== 'ready') return null;
  const { connection } = boot;
  const local = connection.source === 'local';
  return (
    <div className="flex flex-col gap-6 text-sm">
      <section className="flex flex-col gap-2">
        <h3 className="font-medium">服务</h3>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
          <dt className="text-muted-foreground">地址</dt>
          <dd className="font-mono text-xs break-all">{connection.baseUrl}</dd>
          <dt className="text-muted-foreground">Token</dt>
          <dd>
            {local
              ? '每次启动从这台 Mac 上的 Ello 读取'
              : '手工填写，保存在本机'}
          </dd>
          {health && (
            <>
              <dt className="text-muted-foreground">服务版本</dt>
              <dd className="font-mono text-xs">
                {health.version} (API v{health.api_schema_version})
              </dd>
              <dt className="text-muted-foreground">状态</dt>
              <dd>
                {health.status} · 活跃运行 {health.active_runs}
              </dd>
            </>
          )}
        </dl>
      </section>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" onClick={() => void disconnect()}>
          更改连接
        </Button>
        {!local && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void disconnect(true)}
          >
            断开并清除 Token
          </Button>
        )}
      </div>
    </div>
  );
}
