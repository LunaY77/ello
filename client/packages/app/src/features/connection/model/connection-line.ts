import type { ClientState } from '@ello/client';

import { connectFailureText, isDaemonNotRunning } from '@/lib/errors';

type Tone = 'ok' | 'warn' | 'error' | 'idle';

/** 连接状态的一行文字与色调。 */
export function connectionLine(
  label: string,
  connection: ClientState['connection'] | undefined,
): { text: string; tone: Tone; startable: boolean } {
  if (
    !connection ||
    connection.status === 'idle' ||
    connection.status === 'connecting'
  ) {
    return { text: `${label} · 正在连接`, tone: 'idle', startable: false };
  }
  if (connection.status === 'connected')
    return { text: `${label} · 已连接`, tone: 'ok', startable: false };
  if (connection.status === 'reconnecting') {
    const startable = isDaemonNotRunning(connection.failure);
    return {
      text: `${label} · ${startable ? '本机服务未运行' : '正在重连'}`,
      tone: 'warn',
      startable,
    };
  }
  if (connection.status === 'unavailable') {
    const startable = isDaemonNotRunning(connection.failure);
    return {
      text: `${label} · ${connectFailureText(connection.failure).text}`,
      tone: startable ? 'warn' : 'error',
      startable,
    };
  }
  return { text: `${label} · 已断开`, tone: 'error', startable: false };
}
