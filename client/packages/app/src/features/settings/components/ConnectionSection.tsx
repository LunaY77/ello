import { Button } from '@/components/ui/button';
import { useConnection } from '@/features/connection';
import { shellSelectors, useShellStore } from '@/store/shell';

/** 设置里的“连接”：现在连的是哪个外壳、token 从哪来；可以换一个连接或断开并忘掉 token。 */
export function ConnectionSection() {
  const { boot, disconnect } = useConnection();
  const health = useShellStore(shellSelectors.health);
  if (boot.kind !== 'ready') return null;
  const { connection } = boot;
  const local = connection.source === 'local';
  return (
    <div className="flex flex-col gap-6 text-sm">
      <section className="flex flex-col gap-2">
        <h3 className="font-medium">外壳</h3>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
          <dt className="text-muted-foreground">地址</dt>
          <dd className="font-mono text-xs break-all">{connection.baseUrl}</dd>
          <dt className="text-muted-foreground">token</dt>
          <dd>
            {local
              ? '每次启动从这台 Mac 上的 Ello 读取'
              : '手工填写，保存在本机'}
          </dd>
          {health && (
            <>
              <dt className="text-muted-foreground">时区</dt>
              <dd>{health.timezone}</dd>
              <dt className="text-muted-foreground">模型来源</dt>
              <dd>
                {health.model_source.source}
                {health.model_source.primary &&
                  ` · ${health.model_source.primary}`}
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
            断开并忘掉 token
          </Button>
        )}
      </div>
    </div>
  );
}
