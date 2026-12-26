import { create } from 'zustand';

import type { ReasoningEffort } from '@/lib/api';
import { subscribeConnection } from '@/store/connection';

export type SideChatStatus =
  | 'active'
  | 'streaming'
  | 'awaiting_approval'
  | 'merged'
  | 'promoted'
  | 'error';

export type SideChatMergeMode = 'summary' | 'verbatim_tail';

/** 首轮 `/btw <question>` 自动发起状态机，确保 React StrictMode 双挂载不丢消息。 */
export type SideChatLaunchStatus = 'pending' | 'launching' | 'sent' | 'failed';

/** 旁问独立模型配置覆写（不影响父会话）。 */
export interface SideChatModelOverride {
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
}

export interface SideChatApproval {
  id: string;
  tool: string;
  command: string;
  summary: string;
  status: 'pending' | 'allowed' | 'denied';
  argsHash?: string | null;
  revision?: number;
}

export interface SideChatTurn {
  id: string;
  role: 'user' | 'assistant';
  text: string;
  createdAt: string;
  streaming?: boolean;
  approval?: SideChatApproval;
  error?: string;
}

export interface SideChatThread {
  id: string;
  sourceSessionId: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  originSnippet?: string;
  sideSessionId?: string;
  botId: string | null;
  title: string;
  excerpt?: string;
  status: SideChatStatus;
  turns: SideChatTurn[];
  updatedAt: string;
  mergedAt?: string;
  mergeMode?: SideChatMergeMode;
  promotedSessionId?: string;
  errorMessage?: string;
  /** 旁问独立选择的模型/思考强度配置（未创建后端会话前暂存于此，首轮 fork 时直接生效）。 */
  modelOverride?: SideChatModelOverride;
  /** 仅内存中暂存的初始旁问问题，由受控状态机 `pending -> launching -> sent | failed` 驱动。 */
  pendingPrompt?: string;
  pendingPromptStatus?: SideChatLaunchStatus;
}

export interface MergedSideChatReceipt {
  id: string;
  sideChatId: string;
  sourceSessionId: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  originSnippet?: string;
  title: string;
  mode: SideChatMergeMode;
  summary: string;
  turnCount: number;
  mergedAt: string;
  kvCachePreserved: true;
}

export interface EnsureSideChatInput {
  id: string;
  sourceSessionId: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  originSnippet?: string;
  sideSessionId?: string;
  botId: string | null;
  title: string;
  excerpt?: string;
  modelOverride?: SideChatModelOverride;
  pendingPrompt?: string;
}

/** 模块级受控在途请求句柄：跨 React StrictMode 模拟卸载/重挂保活，避免建链中断。 */
export interface SideChatActiveFlight {
  tabId: string;
  controller: AbortController;
  stage: 'launching' | 'streaming';
  sideSessionId: string | null;
  turnId: string;
  prompt: string;
}

const activeFlightsByTabId = new Map<string, SideChatActiveFlight>();
const mountCountByTabId = new Map<string, number>();
const deferredCloseTimersByTabId = new Map<
  string,
  ReturnType<typeof setTimeout>
>();
let boundHostSignal: AbortSignal | null = null;
let boundHostAbortListener: (() => void) | null = null;

/** 判断指定旁问标签当前是否存在存活挂载实例。 */
export function isSideChatMounted(tabId: string): boolean {
  return (mountCountByTabId.get(tabId) ?? 0) > 0;
}

/**
 * 绑定当前宿主连接的生命周期信号：切主机、断开连接或 401 停机导致 `shell.stop()` 中止该信号时，
 * 立即中止全部在途旁问 SSE/建链请求并清空模块级缓存，杜绝跨主机串台与连接泄漏。
 */
export function bindSideChatHostSignal(signal: AbortSignal): void {
  if (signal.aborted || signal === boundHostSignal) {
    return;
  }
  if (boundHostSignal && boundHostAbortListener) {
    boundHostSignal.removeEventListener('abort', boundHostAbortListener);
  }
  const onAbort = () => {
    if (boundHostSignal === signal) {
      boundHostSignal = null;
      boundHostAbortListener = null;
    }
    getSideChatState().reset();
  };
  boundHostSignal = signal;
  boundHostAbortListener = onAbort;
  signal.addEventListener('abort', onAbort, { once: true });
}

/** 读取指定旁问标签当前在途请求句柄。 */
export function getActiveSideChatFlight(
  tabId: string,
): SideChatActiveFlight | undefined {
  return activeFlightsByTabId.get(tabId);
}

/** 注册或更新指定旁问标签的在途请求句柄。 */
export function setActiveSideChatFlight(
  tabId: string,
  flight: SideChatActiveFlight,
): void {
  const prevTimer = deferredCloseTimersByTabId.get(tabId);
  if (prevTimer !== undefined) {
    clearTimeout(prevTimer);
    deferredCloseTimersByTabId.delete(tabId);
  }
  activeFlightsByTabId.set(tabId, flight);
}

export type SideChatFlightTransition = 'streaming' | 'unmounted' | 'aborted';

/**
 * 将在途请求从 `launching` 推进到 `streaming` 并复核中止态与存活挂载计数：
 * - `aborted`：已被停止、关闭或切主机中止；
 * - `unmounted`：建链期间标签已永久卸载（当前存活挂载数为 0），立即中止前端 SSE 并释放句柄，
 *   防止无主连接泄漏（此时 `sendMessage` 已送达服务端，后台运行不受影响）；
 * - `streaming`：面板仍挂载，继续接收流式增量。
 */
export function promoteSideChatFlightToStreaming(
  tabId: string,
  controller: AbortController,
): SideChatFlightTransition {
  const current = activeFlightsByTabId.get(tabId);
  if (
    !current ||
    current.controller !== controller ||
    controller.signal.aborted
  ) {
    return 'aborted';
  }
  current.stage = 'streaming';
  if ((mountCountByTabId.get(tabId) ?? 0) === 0) {
    const timer = deferredCloseTimersByTabId.get(tabId);
    if (timer !== undefined) {
      clearTimeout(timer);
      deferredCloseTimersByTabId.delete(tabId);
    }
    activeFlightsByTabId.delete(tabId);
    controller.abort();
    return 'unmounted';
  }
  return 'streaming';
}

/** 仅当句柄仍匹配给定 controller 时释放登记，避免误删新发起的请求。 */
export function clearActiveSideChatFlight(
  tabId: string,
  controller: AbortController,
): void {
  const current = activeFlightsByTabId.get(tabId);
  if (current && current.controller === controller) {
    activeFlightsByTabId.delete(tabId);
  }
}

/** 显式中止并清理指定旁问标签的在途请求（用户点击停止、关闭标签或重置状态时调用）。 */
export function abortActiveSideChatFlight(tabId: string): void {
  const timer = deferredCloseTimersByTabId.get(tabId);
  if (timer !== undefined) {
    clearTimeout(timer);
    deferredCloseTimersByTabId.delete(tabId);
  }
  const flight = activeFlightsByTabId.get(tabId);
  if (!flight) return;
  activeFlightsByTabId.delete(tabId);
  if (!flight.controller.signal.aborted) {
    flight.controller.abort();
  }
}

/**
 * 登记旁问面板实例挂载并返回对应的卸载清理函数：
 * - StrictMode 同步模拟卸载后会在同一事件循环内立刻重挂，`mountCount` 回升并取消延迟收尾，
 *   正在进行的 `fork -> attachStream -> sendMessage` 建链与流式接收不受任何干扰；
 * - 真正关闭标签（非 `launching` 建链阶段且卸载后不再重挂）时才延迟释放前端 SSE 连接，防止连接泄漏。
 */
export function registerSideChatMount(tabId: string): () => void {
  const pendingTimer = deferredCloseTimersByTabId.get(tabId);
  if (pendingTimer !== undefined) {
    clearTimeout(pendingTimer);
    deferredCloseTimersByTabId.delete(tabId);
  }
  mountCountByTabId.set(tabId, (mountCountByTabId.get(tabId) ?? 0) + 1);

  return () => {
    const nextCount = Math.max(0, (mountCountByTabId.get(tabId) ?? 1) - 1);
    if (nextCount > 0) {
      mountCountByTabId.set(tabId, nextCount);
      return;
    }
    mountCountByTabId.delete(tabId);

    const timer = setTimeout(() => {
      deferredCloseTimersByTabId.delete(tabId);
      if ((mountCountByTabId.get(tabId) ?? 0) > 0) return;
      const flight = activeFlightsByTabId.get(tabId);
      // 建链中（fork -> sendMessage）绝不因瞬时卸载中断；流式订阅在真实关标签后断开前端连接。
      if (flight && flight.stage === 'streaming') {
        activeFlightsByTabId.delete(tabId);
        if (!flight.controller.signal.aborted) {
          flight.controller.abort();
        }
      }
    }, 0);
    deferredCloseTimersByTabId.set(tabId, timer);
  };
}

function abortAllActiveSideChatFlights(): void {
  for (const timer of deferredCloseTimersByTabId.values()) {
    clearTimeout(timer);
  }
  deferredCloseTimersByTabId.clear();
  for (const flight of activeFlightsByTabId.values()) {
    if (!flight.controller.signal.aborted) {
      flight.controller.abort();
    }
  }
  activeFlightsByTabId.clear();
  mountCountByTabId.clear();
}

interface SideChatStoreState {
  threads: Record<string, SideChatThread>;
  mergedBySession: Record<string, MergedSideChatReceipt[]>;
  promotedTurnsBySession: Record<string, SideChatTurn[]>;
  ensureThread: (input: EnsureSideChatInput) => SideChatThread;
  upsertThread: (thread: SideChatThread) => void;
  appendTurn: (sideChatId: string, turn: SideChatTurn) => void;
  updateTurn: (
    sideChatId: string,
    turnId: string,
    updater: (turn: SideChatTurn) => SideChatTurn,
  ) => void;
  setStatus: (
    sideChatId: string,
    status: SideChatStatus,
    patch?: Partial<
      Pick<
        SideChatThread,
        | 'errorMessage'
        | 'mergedAt'
        | 'mergeMode'
        | 'originSnippet'
        | 'promotedSessionId'
        | 'sideSessionId'
        | 'sourceNodeId'
        | 'sourceSeq'
      >
    >,
  ) => void;
  setModelOverride: (
    sideChatId: string,
    override: SideChatModelOverride | undefined,
  ) => void;
  mergeToMain: (
    sideChatId: string,
    mode?: SideChatMergeMode,
  ) => MergedSideChatReceipt | null;
  markPromoted: (sideChatId: string, promotedSessionId: string) => void;
  claimPendingPrompt: (sideChatId: string) => string | null;
  markPendingPromptSent: (sideChatId: string) => void;
  markPendingPromptFailed: (sideChatId: string) => void;
  consumePendingPrompt: (sideChatId: string) => string | null;
  removeThread: (sideChatId: string) => void;
  reset: () => void;
}

/** 构造合并回主线程的结构化旁路结论摘要（保留主会话前缀 KV Cache）。 */
export function buildSideChatMergeSummary(
  thread: SideChatThread,
  mode: SideChatMergeMode,
): string {
  const completedTurns = thread.turns.filter(
    (turn) => !turn.streaming && turn.text.trim().length > 0,
  );
  if (completedTurns.length === 0) {
    return thread.excerpt?.trim() || thread.title;
  }
  if (mode === 'verbatim_tail') {
    return completedTurns
      .slice(-4)
      .map((turn) => `${turn.role === 'user' ? 'Q' : 'A'}: ${turn.text.trim()}`)
      .join('\n\n');
  }
  const lastAssistant = [...completedTurns]
    .reverse()
    .find((turn) => turn.role === 'assistant');
  const firstUser = completedTurns.find((turn) => turn.role === 'user');
  if (firstUser && lastAssistant) {
    const question = firstUser.text.replace(/\s+/g, ' ').trim();
    const answer = lastAssistant.text.trim();
    const snippet =
      answer.length > 360 ? `${answer.slice(0, 357).trimEnd()}…` : answer;
    return `> ${question}\n\n${snippet}`;
  }
  return (
    (lastAssistant ?? completedTurns[completedTurns.length - 1])?.text ?? ''
  );
}

export const useSideChatStore = create<SideChatStoreState>((set, get) => ({
  threads: {},
  mergedBySession: {},
  promotedTurnsBySession: {},

  ensureThread: (input) => {
    const existing = get().threads[input.id];
    if (existing) {
      const nextSideId = existing.sideSessionId ?? input.sideSessionId;
      const nextSourceNodeId = existing.sourceNodeId ?? input.sourceNodeId;
      const nextSourceSeq = existing.sourceSeq ?? input.sourceSeq;
      const nextOriginSnippet = existing.originSnippet ?? input.originSnippet;
      if (
        nextSideId !== existing.sideSessionId ||
        nextSourceNodeId !== existing.sourceNodeId ||
        nextSourceSeq !== existing.sourceSeq ||
        nextOriginSnippet !== existing.originSnippet
      ) {
        const patched: SideChatThread = {
          ...existing,
          sideSessionId: nextSideId,
          sourceNodeId: nextSourceNodeId,
          sourceSeq: nextSourceSeq,
          originSnippet: nextOriginSnippet,
        };
        set((state) => ({
          threads: { ...state.threads, [input.id]: patched },
        }));
        return patched;
      }
      return existing;
    }
    const trimmedPending = input.pendingPrompt?.trim();
    const created: SideChatThread = {
      id: input.id,
      sourceSessionId: input.sourceSessionId,
      sourceSeq: input.sourceSeq,
      sourceNodeId:
        input.sourceNodeId ??
        (input.sourceSeq !== undefined
          ? `nd_seq_${input.sourceSeq}`
          : undefined),
      originSnippet: input.originSnippet,
      sideSessionId: input.sideSessionId,
      botId: input.botId,
      title: input.title,
      excerpt: input.excerpt,
      ...(input.modelOverride ? { modelOverride: input.modelOverride } : {}),
      ...(trimmedPending
        ? { pendingPrompt: trimmedPending, pendingPromptStatus: 'pending' }
        : {}),
      status: 'active',
      turns: [],
      updatedAt: new Date().toISOString(),
    };
    set((state) => ({
      threads: { ...state.threads, [input.id]: created },
    }));
    return created;
  },

  upsertThread: (thread) => {
    set((state) => ({
      threads: { ...state.threads, [thread.id]: thread },
    }));
  },

  appendTurn: (sideChatId, turn) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            turns: [...current.turns, turn],
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  updateTurn: (sideChatId, turnId, updater) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            turns: current.turns.map((turn) =>
              turn.id === turnId ? updater(turn) : turn,
            ),
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  setStatus: (sideChatId, status, patch) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            status,
            ...patch,
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  setModelOverride: (sideChatId, override) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      const { modelOverride: _previous, ...rest } = current;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...rest,
            ...(override ? { modelOverride: override } : {}),
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  mergeToMain: (sideChatId, mode = 'summary') => {
    const thread = get().threads[sideChatId];
    if (!thread || !thread.sourceSessionId) return null;
    const now = new Date().toISOString();
    const receipt: MergedSideChatReceipt = {
      id: `merge_${sideChatId}_${Date.now().toString(36)}`,
      sideChatId: thread.sideSessionId ?? sideChatId,
      sourceSessionId: thread.sourceSessionId,
      sourceSeq: thread.sourceSeq,
      sourceNodeId: thread.sourceNodeId,
      originSnippet: thread.originSnippet ?? thread.excerpt,
      title: thread.title,
      mode,
      summary: buildSideChatMergeSummary(thread, mode),
      turnCount: Math.max(1, Math.ceil(thread.turns.length / 2)),
      mergedAt: now,
      kvCachePreserved: true,
    };
    set((state) => {
      const prev = state.mergedBySession[thread.sourceSessionId] ?? [];
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...thread,
            status: 'merged',
            mergedAt: now,
            mergeMode: mode,
            updatedAt: now,
          },
        },
        mergedBySession: {
          ...state.mergedBySession,
          [thread.sourceSessionId]: [...prev, receipt],
        },
      };
    });
    return receipt;
  },

  markPromoted: (sideChatId, promotedSessionId) => {
    const thread = get().threads[sideChatId];
    if (!thread) return;
    const now = new Date().toISOString();
    const preserved = thread.turns.map((turn) => ({
      ...turn,
      streaming: false,
    }));
    set((state) => ({
      threads: {
        ...state.threads,
        [sideChatId]: {
          ...thread,
          status: 'promoted',
          promotedSessionId,
          updatedAt: now,
        },
      },
      promotedTurnsBySession: {
        ...state.promotedTurnsBySession,
        [promotedSessionId]: preserved,
      },
    }));
  },

  claimPendingPrompt: (sideChatId) => {
    const current = get().threads[sideChatId];
    const prompt = current?.pendingPrompt?.trim() || null;
    if (!current || !prompt) return null;
    if (
      current.pendingPromptStatus &&
      current.pendingPromptStatus !== 'pending'
    ) {
      return null;
    }
    set((state) => {
      const target = state.threads[sideChatId];
      if (!target) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...target,
            pendingPrompt: prompt,
            pendingPromptStatus: 'launching',
          },
        },
      };
    });
    return prompt;
  },

  markPendingPromptSent: (sideChatId) => {
    set((state) => {
      const target = state.threads[sideChatId];
      if (!target) return state;
      const { pendingPrompt: _consumed, ...rest } = target;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...rest,
            pendingPromptStatus: 'sent',
          },
        },
      };
    });
  },

  markPendingPromptFailed: (sideChatId) => {
    set((state) => {
      const target = state.threads[sideChatId];
      if (!target) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...target,
            pendingPromptStatus: 'failed',
          },
        },
      };
    });
  },

  consumePendingPrompt: (sideChatId) => {
    const claimed = get().claimPendingPrompt(sideChatId);
    if (!claimed) return null;
    get().markPendingPromptSent(sideChatId);
    return claimed;
  },

  removeThread: (sideChatId) => {
    abortActiveSideChatFlight(sideChatId);
    set((state) => {
      const next: Record<string, SideChatThread> = {};
      for (const [id, thread] of Object.entries(state.threads)) {
        if (id !== sideChatId) next[id] = thread;
      }
      return { threads: next };
    });
  },

  reset: () => {
    abortAllActiveSideChatFlights();
    set({
      threads: {},
      mergedBySession: {},
      promotedTurnsBySession: {},
    });
  },
}));

export function getSideChatState(): SideChatStoreState {
  return useSideChatStore.getState();
}

// 连接切主机（everLive 由 true 重置为 false）或 401 失效时同步重置旁问模块级状态与在途请求。
subscribeConnection((next, prev) => {
  const switchedFromLive =
    prev.connection.everLive && !next.connection.everLive;
  const becameUnauthorized =
    prev.connection.phase !== 'unauthorized' &&
    next.connection.phase === 'unauthorized';
  if (switchedFromLive || becameUnauthorized) {
    getSideChatState().reset();
  }
});
