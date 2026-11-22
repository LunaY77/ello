import { KeyRound, Loader2, PlugZap, ServerCrash } from 'lucide-react';
import type { ReactNode } from 'react';

import { useConnection } from '../model/context';

import { ConnectScreen } from './ConnectScreen';

import { Button } from '@/components/ui/button';
import { useDelayed } from '@/hooks/use-delayed';
import type { ErrorView } from '@/lib/errors';
import { useShellStore, type ConnectionView } from '@/store/shell';

/**
 * 连上之前的每一种情况都有一个明确的页面，不留白屏：没有连接 -> 连接页；取 token、第一次请求 ->
 * “正在连接”；连不上、外壳停机（503）-> 带重试的说明页；token 被拒（401）-> 重新连接。
 * 连通过一次之后再断线，只在主界面显示横幅（`ConnectionBanner`），不换掉已有的内容。
 */
export function ConnectionGate({ children }: { children: ReactNode }) {
  const { boot } = useConnection();
  const connection = useShellStore((state) => state.connection);
  const slow = useDelayed(
    boot.kind === 'loading' ||
      (boot.kind === 'ready' && connection.phase === 'connecting'),
  );
  if (boot.kind === 'setup')
    return <ConnectScreen error={boot.error} previous={boot.previous} />;
  if (boot.kind === 'loading')
    return <StateScreen busy={slow} title={slow ? '正在连接…' : ''} />;
  if (connection.phase === 'unauthorized')
    return <Unauthorized error={connection.error} />;
  if (connection.everLive) return <>{children}</>;
  if (connection.phase === 'offline')
    return (
      <Offline connection={connection} address={boot.connection.baseUrl} />
    );
  return (
    <StateScreen
      busy={slow}
      title={slow ? '正在连接…' : ''}
      detail={slow ? boot.connection.baseUrl : undefined}
    />
  );
}

function StateScreen({
  icon,
  busy,
  title,
  detail,
  error,
  actions,
}: {
  icon?: ReactNode;
  busy?: boolean;
  title: string;
  detail?: ReactNode;
  error?: ErrorView | null;
  actions?: ReactNode;
}) {
  return (
    <div
      role={error ? 'alert' : 'status'}
      className="flex h-dvh flex-col items-center justify-center gap-3 bg-background p-6 text-center"
      data-tauri-drag-region
    >
      {busy ? (
        <Loader2
          aria-hidden
          className="size-6 animate-spin text-muted-foreground"
        />
      ) : (
        icon && (
          <span className="text-muted-foreground [&_svg]:size-6">{icon}</span>
        )
      )}
      {title && <h1 className="text-lg font-medium">{title}</h1>}
      {detail && (
        <p className="max-w-md text-sm break-words text-muted-foreground">
          {detail}
        </p>
      )}
      {error?.detail && error.detail !== error.text && (
        <p className="max-w-md font-mono text-2xs break-words text-muted-foreground">
          {error.code ? `${error.code} · ` : ''}
          {error.detail}
        </p>
      )}
      {actions && <div className="mt-2 flex gap-2">{actions}</div>}
    </div>
  );
}

function Offline({
  connection,
  address,
}: {
  connection: ConnectionView;
  address: string;
}) {
  const { boot, disconnect } = useConnection();
  const retry = () => boot.kind === 'ready' && boot.shell.retryNow();
  const seconds = Math.round((connection.retryIn ?? 0) / 1000);
  const unavailable = connection.reason === 'unavailable';
  return (
    <StateScreen
      icon={unavailable ? <ServerCrash /> : <PlugZap />}
      title={unavailable ? '外壳暂时不可用' : '连不上外壳'}
      detail={
        <>
          {unavailable
            ? '外壳正在停止或重启。'
            : `${address} 没有响应：外壳可能没在运行，或者地址不对。`}
          {seconds > 0 &&
            ` 第 ${connection.attempt} 次重试，${seconds} 秒后再试。`}
        </>
      }
      error={connection.error}
      actions={
        <>
          <Button onClick={retry}>立即重试</Button>
          <Button variant="outline" onClick={() => void disconnect()}>
            更改连接
          </Button>
        </>
      }
    />
  );
}

function Unauthorized({ error }: { error: ErrorView | null }) {
  const { boot, connect, disconnect } = useConnection();
  const local = boot.kind === 'ready' && boot.connection.source === 'local';
  return (
    <StateScreen
      icon={<KeyRound />}
      title="token 被拒绝"
      detail={
        local
          ? '本机外壳的 token 和 App 读到的不一致，外壳可能换了 token。'
          : 'token 不对或已经失效。请在外壳所在的机器上运行 ello token 获取新的。'
      }
      error={error}
      actions={
        <>
          {local && boot.kind === 'ready' && (
            <Button onClick={() => void connect(boot.connection, null)}>
              重新读取本机 token
            </Button>
          )}
          <Button
            variant={local ? 'outline' : 'default'}
            onClick={() => void disconnect(true)}
          >
            重新连接
          </Button>
        </>
      }
    />
  );
}
