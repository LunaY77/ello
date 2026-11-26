import type { Health } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/**
 * 和外壳的连接：
 * - `connecting`：正在第一次请求 `/v1/health`；
 * - `live`：长轮询在正常往返；
 * - `offline`：请求失败，正在退避重试（`reason` 区分连不上和外壳返回 503）；
 * - `unauthorized`：token 被拒（401），停止重试，等主人改连接。
 */
export type ConnectionPhase =
  'connecting' | 'live' | 'offline' | 'unauthorized';

export type OfflineReason = 'network' | 'unavailable' | 'other';

export interface ConnectionView {
  phase: ConnectionPhase;
  reason: OfflineReason | null;
  error: ErrorView | null;
  /** 连续失败的次数；`live` 时为 0。 */
  attempt: number;
  /** 下一次重试前等待的毫秒数。 */
  retryIn: number | null;
  /** 下一次重试的绝对时间戳（毫秒），驱动真实 1s 倒计时。 */
  nextRetryAt: number | null;
  /** 这次连接里是否已经连通过：连通过之后断线只显示横幅，不换掉整个界面。 */
  everLive: boolean;
  health: Health | null;
}

export interface ShellConnectionState {
  connection: ConnectionView;
}

export const initialConnection: ConnectionView = {
  phase: 'connecting',
  reason: null,
  error: null,
  attempt: 0,
  retryIn: null,
  nextRetryAt: null,
  everLive: false,
  health: null,
};

export const initialConnectionState: ShellConnectionState = {
  connection: initialConnection,
};
