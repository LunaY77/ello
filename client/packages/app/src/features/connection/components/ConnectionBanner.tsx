import type { ClientState } from '@ello/client';

import type { ConnectionEntry } from '../api/registry';
import { useConnectionEnv } from '../hooks/use-connections';

import { Button } from '@/components/ui/button';
import { connectFailureText, isAuthFailure } from '@/lib/errors';
import { useConnectionView } from '@/store/connections';
import { cn } from '@/utils/cn';

/** SessionHeader 下方的连接横幅：重连中、本机服务未运行、不可用；恢复后消失。 */
export function ConnectionBanner({ entry }: { entry: ConnectionEntry }) {
  const { logout } = useConnectionEnv();
  const connection = useConnectionView(entry.id, (state) => state?.connection);
  const view = banner(connection);
  if (!view) return null;
  return (
    <div
      role="status"
      className={cn(
        'flex shrink-0 items-center gap-3 border-b border-l-2 border-border bg-card px-4 py-2 text-sm',
        view.tone === 'warning' ? 'border-l-warning' : 'border-l-destructive',
      )}
    >
      <span className="min-w-0 flex-1">
        {view.text}
        {view.code && (
          <span className="ml-2 font-mono text-2xs text-muted-foreground">
            {view.code}
          </span>
        )}
      </span>
      {view.action === 'token' && logout ? (
        <Button size="sm" variant="outline" onClick={logout}>
          更新 token
        </Button>
      ) : (
        <Button
          size="sm"
          variant="outline"
          onClick={() => entry.client.retry().catch(() => undefined)}
        >
          {view.action === 'start' ? '启动' : '立即重试'}
        </Button>
      )}
    </div>
  );
}

function banner(connection: ClientState['connection'] | undefined): {
  text: string;
  code: string | null;
  tone: 'warning' | 'error';
  action: 'retry' | 'start' | 'token';
} | null {
  if (!connection) return null;
  if (connection.status === 'reconnecting') {
    const failure = connection.failure;
    if (failure.kind === 'transport' && failure.code === 'daemon_not_running') {
      return {
        text: '本机服务未运行',
        code: null,
        tone: 'warning',
        action: 'start',
      };
    }
    return {
      text: `连接已断开，正在重连（第 ${connection.attempt} 次）…`,
      code: null,
      tone: 'warning',
      action: 'retry',
    };
  }
  if (connection.status === 'unavailable') {
    const failure = connection.failure;
    const { text, code } = connectFailureText(failure);
    if (failure.kind === 'transport' && failure.code === 'daemon_not_running') {
      return { text, code: null, tone: 'warning', action: 'start' };
    }
    return {
      text,
      code,
      tone: 'error',
      action: isAuthFailure(failure) ? 'token' : 'retry',
    };
  }
  if (connection.status === 'closed' && connection.failure) {
    return {
      text: connectFailureText(connection.failure).text,
      code: null,
      tone: 'error',
      action: 'retry',
    };
  }
  return null;
}
