import { create } from 'zustand';

import type { Attachment } from './composer-drafts';
import { getStreamBufferActions } from './stream-buffer';

import type { Health, RecordLine } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/**
 * 与服务端的连接生命周期状态：
 * - `connecting`：首次探测 `/v1/health`；
 * - `live`：长连接/增量通道正常往返；
 * - `offline`：退避重试中（`reason` 区分断网或 503）；
 * - `unauthorized`：Token 失效（401），停止重试等待重连。
 */
export type ConnectionPhase =
  'connecting' | 'live' | 'offline' | 'unauthorized';
export type OfflineReason = 'network' | 'unavailable' | 'other';

export interface ConnectionView {
  phase: ConnectionPhase;
  reason: OfflineReason | null;
  error: ErrorView | null;
  attempt: number;
  retryIn: number | null;
  nextRetryAt: number | null;
  everLive: boolean;
  health: Health | null;
}

/** App 已发出、尚未在会话记录里落盘的一条乐观待发消息。 */
export interface Outgoing {
  clientId: string;
  sessionId: string | null;
  text: string;
  attachments: readonly Attachment[];
  status: 'sending' | 'queued' | 'failed' | 'rejected' | 'dropped';
  inputId: string | null;
  error: ErrorView | null;
  createdAt: number;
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

export interface ConnectionState {
  connection: ConnectionView;
  outgoing: Record<string, Outgoing>;
  /** 最近已受理发送的 `inputId -> clientId` 有界映射（上限 32 条）。 */
  deliveredClientByInputId: Record<string, string>;
}

export interface ConnectionActions {
  beginConnection: () => void;
  markLive: () => void;
  markOffline: (
    reason: OfflineReason,
    error: ErrorView,
    attempt: number,
    retryIn: number,
    nextRetryAt?: number,
  ) => void;
  markUnauthorized: (error: ErrorView) => void;
  setHealth: (health: Health) => void;
  putOutgoing: (item: Outgoing) => void;
  outgoingAccepted: (
    clientId: string,
    inputId: string,
    sessionId?: string,
    records?: readonly RecordLine[],
  ) => void;
  outgoingFailed: (
    clientId: string,
    error: ErrorView,
    rejected: boolean,
  ) => void;
  outgoingDropped: (clientId: string, error: ErrorView) => void;
  discardOutgoing: (clientId: string) => void;
  confirmDelivered: (records: readonly RecordLine[]) => void;
}

type ConnectionStore = ConnectionState & { actions: ConnectionActions };

const MAX_DELIVERED_CLIENT_ENTRIES = 32;

function rememberDeliveredClient(
  existing: Record<string, string>,
  inputId: string,
  clientId: string,
): Record<string, string> {
  if (!inputId) return existing;
  const next: Record<string, string> = { ...existing, [inputId]: clientId };
  const keys = Object.keys(next);
  if (keys.length <= MAX_DELIVERED_CLIENT_ENTRIES) return next;
  const trimmed: Record<string, string> = {};
  for (const key of keys.slice(-MAX_DELIVERED_CLIENT_ENTRIES)) {
    const value = next[key];
    if (value !== undefined) trimmed[key] = value;
  }
  return trimmed;
}

export function filterDeliveredOutgoing(
  outgoing: Record<string, Outgoing>,
  records: readonly RecordLine[],
): Record<string, Outgoing> {
  const delivered = new Set<string>();
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const inputId = line.data.meta.input_id;
    if (inputId) delivered.add(inputId);
  }
  if (!delivered.size) return outgoing;
  let changed = false;
  const next: Record<string, Outgoing> = {};
  for (const [key, item] of Object.entries(outgoing)) {
    if (item.inputId !== null && delivered.has(item.inputId)) {
      changed = true;
      continue;
    }
    next[key] = item;
  }
  return changed ? next : outgoing;
}

const initialConnectionState: ConnectionState = {
  connection: initialConnection,
  outgoing: {},
  deliveredClientByInputId: {},
};

/** 连接态、健康快照与乐观待发队列 Store（私有不裸导出）。 */
const useConnectionStore = create<ConnectionStore>()((set) => {
  const patchConnection = (update: Partial<ConnectionView>) => {
    set((state) => ({ connection: { ...state.connection, ...update } }));
  };
  const patchOutgoing = (clientId: string, update: Partial<Outgoing>) => {
    set((state) => {
      const item = state.outgoing[clientId];
      if (!item) return {};
      return {
        outgoing: { ...state.outgoing, [clientId]: { ...item, ...update } },
      };
    });
  };

  return {
    ...initialConnectionState,
    actions: {
      beginConnection: () => {
        getStreamBufferActions().clearBuffers();
        set(initialConnectionState);
      },
      markLive: () => {
        patchConnection({
          phase: 'live',
          reason: null,
          error: null,
          attempt: 0,
          retryIn: null,
          nextRetryAt: null,
          everLive: true,
        });
      },
      markOffline: (reason, error, attempt, retryIn, nextRetryAt) => {
        patchConnection({
          phase: 'offline',
          reason,
          error,
          attempt,
          retryIn,
          nextRetryAt: nextRetryAt ?? Date.now() + retryIn,
        });
      },
      markUnauthorized: (error) => {
        patchConnection({
          phase: 'unauthorized',
          reason: null,
          error,
          retryIn: null,
          nextRetryAt: null,
        });
      },
      setHealth: (health) => {
        patchConnection({ health });
      },
      putOutgoing: (item) => {
        set((state) => {
          const existing = state.outgoing[item.clientId];
          return {
            outgoing: {
              ...state.outgoing,
              [item.clientId]: existing
                ? { ...existing, status: 'sending', error: null }
                : item,
            },
          };
        });
      },
      outgoingAccepted: (clientId, inputId, sessionId, records) => {
        set((state) => {
          const item = state.outgoing[clientId];
          if (!item) return {};
          const accepted: Outgoing = {
            ...item,
            status: 'queued',
            inputId,
            error: null,
            sessionId: sessionId ?? item.sessionId,
          };
          const outgoing = { ...state.outgoing, [clientId]: accepted };
          return {
            outgoing: records
              ? filterDeliveredOutgoing(outgoing, records)
              : outgoing,
            deliveredClientByInputId: rememberDeliveredClient(
              state.deliveredClientByInputId,
              inputId,
              clientId,
            ),
          };
        });
      },
      outgoingFailed: (clientId, error, rejected) => {
        patchOutgoing(clientId, {
          status: rejected ? 'rejected' : 'failed',
          error,
        });
      },
      outgoingDropped: (clientId, error) => {
        patchOutgoing(clientId, { status: 'dropped', error });
      },
      discardOutgoing: (clientId) => {
        set((state) => {
          const { [clientId]: _removed, ...outgoing } = state.outgoing;
          return { outgoing };
        });
      },
      confirmDelivered: (records) => {
        set((state) => {
          const next = filterDeliveredOutgoing(state.outgoing, records);
          return next === state.outgoing ? {} : { outgoing: next };
        });
      },
    },
  };
});

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useConnectionView = () => useConnectionStore((s) => s.connection);
export const useConnectionPhase = () =>
  useConnectionStore((s) => s.connection.phase);
export const useHealth = () => useConnectionStore((s) => s.connection.health);
export const useOutgoingMap = () => useConnectionStore((s) => s.outgoing);
export const useDeliveredClientMap = () =>
  useConnectionStore((s) => s.deliveredClientByInputId);
export const useConnectionActions = () => useConnectionStore((s) => s.actions);

export const getConnectionState = (): ConnectionStore =>
  useConnectionStore.getState();
export const getConnectionActions = (): ConnectionActions =>
  useConnectionStore.getState().actions;
export const subscribeConnection = (
  listener: (state: ConnectionState, prevState: ConnectionState) => void,
) => useConnectionStore.subscribe(listener);
export const patchConnectionState = (patch: Partial<ConnectionState>) => {
  useConnectionStore.setState(patch);
};
export const resetConnectionState = () => {
  useConnectionStore.setState(initialConnectionState);
};
