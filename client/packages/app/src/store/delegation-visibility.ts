import { create } from 'zustand';

/** 独立持久化存储键，按 `hostId` 命名空间隔离，避免膨胀核心 `ello.prefs`。 */
export const DELEGATION_VISIBILITY_STORAGE_KEY =
  'ello.session.delegationVisibility';

/** 每个主机命名空间最多保留的父会话可见性记录数（超出后按 `touchedAt` 执行 LRU 淘汰）。 */
export const MAX_DELEGATION_VISIBILITY_SESSIONS = 120;

/** 全部委派均为 `completed` 且最新一条完结超过 24 小时后自动收敛为空态。 */
export const STALE_COMPLETED_TTL_MS = 24 * 60 * 60 * 1000;

/** 默认主机命名空间（无多机配置文件或本机单节点模式）。 */
export const DEFAULT_DELEGATION_HOST_ID = 'local';

const FORBIDDEN_OBJECT_KEYS: ReadonlySet<string> = new Set([
  '__proto__',
  'constructor',
  'prototype',
]);

/** 可参与委派列表可见性过滤与指纹派生的最小实体投影。 */
export interface DelegationVisibilityTarget {
  id: string;
  status: 'needs_you' | 'running' | 'failed' | 'completed';
  startedAt?: string | null;
  completedAt?: string | null;
  elapsedSeconds: number;
}

/** 单个父会话的委派列表前端视图过滤状态。 */
export interface SessionDelegationVisibilityRecord {
  /** 新轮次翻篇水位线（ISO 8601）：完结时刻 `<= retiredBeforeAt` 的 `completed` 条目自动收起。 */
  retiredBeforeAt: string | null;
  /** 单条手动收起指纹表：`delegationId -> settledFingerprint`（防复用会话永久隐身）。 */
  dismissedById: Record<string, string>;
  /** 最近读写时间戳（ms），用于 120 条有界 LRU 淘汰。 */
  touchedAt: number;
}

/** 批量「清除已完成」返回的可恢复撤销快照。 */
export interface ClearCompletedUndoSnapshot {
  hostId: string;
  sessionId: string;
  clearedIds: string[];
  /** 本次批量清除写入的精确指纹表（撤销时仅当当前指纹仍匹配本次写入值才回滚，防覆盖后续新操作）。 */
  clearedFingerprints: Record<string, string>;
  previousDismissedById: Record<string, string | undefined>;
  previousRetiredBeforeAt: string | null;
  hadRecordBefore: boolean;
  clearedCount: number;
}

/** 委派可见性纯函数求值结果（含过期 `dismissedById` 清理列表与 24h 自动收敛信号）。 */
export interface DelegationVisibilityEvaluation<
  T extends DelegationVisibilityTarget,
> {
  visibleItems: T[];
  staleDismissedIds: string[];
  expiredBy24h: boolean;
}

interface PersistedDelegationVisibilityPayload {
  version: 1;
  hosts: Record<string, Record<string, SessionDelegationVisibilityRecord>>;
}

interface DelegationVisibilityState {
  /** 按 `hostId -> sessionId` 两级隔离的父会话可见性记录表。 */
  byHost: Record<string, Record<string, SessionDelegationVisibilityRecord>>;
}

export interface DelegationVisibilityActions {
  /** 手动收起单条终态委派（仅绑定当前完结指纹，绝不删除会话，复用重跑自动重现）。 */
  dismissDelegation: (
    hostId: string | null | undefined,
    sessionId: string,
    item: DelegationVisibilityTarget,
    nowMs?: number,
  ) => void;
  /** 批量收起当前会话所有 `completed` 委派（绝不误清 `failed`/`running`/`needs_you`），返回可撤销快照。 */
  clearCompletedDelegations: (
    hostId: string | null | undefined,
    sessionId: string,
    items: readonly DelegationVisibilityTarget[],
    nowMs?: number,
  ) => ClearCompletedUndoSnapshot;
  /** 原样撤销最近一次「清除已完成」批量收起操作。 */
  undoClearCompletedDelegations: (
    snapshot: ClearCompletedUndoSnapshot,
    nowMs?: number,
  ) => void;
  /**
   * 父会话空闲态发送新一轮用户消息时推进翻篇水位线：
   * 仅影响 `completed` 条目，`running` / `needs_you` / `failed` 绝不受影响。
   */
  retireCompletedOnNewTurn: (
    hostId: string | null | undefined,
    sessionId: string,
    options?: {
      nowIso?: string;
      nowMs?: number;
      currentItems?: readonly DelegationVisibilityTarget[];
    },
  ) => void;
  /** 清理因委派回到活跃态或指纹变更而失效的过期 `dismissedById` 键。 */
  pruneStaleDismissed: (
    hostId: string | null | undefined,
    sessionId: string,
    staleIds: readonly string[],
    nowMs?: number,
  ) => void;
  /** 清除指定父会话的视图过滤记录。 */
  clearSessionVisibility: (
    hostId: string | null | undefined,
    sessionId: string,
  ) => void;
}

type DelegationVisibilityStore = DelegationVisibilityState & {
  actions: DelegationVisibilityActions;
};

function isSafeKey(key: string): boolean {
  return key.length > 0 && !FORBIDDEN_OBJECT_KEYS.has(key);
}

function hasOwn(obj: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function setOwn<T>(target: Record<string, T>, key: string, value: T): void {
  Object.defineProperty(target, key, {
    value,
    writable: true,
    enumerable: true,
    configurable: true,
  });
}

/** 归一化主机命名空间键（空白或原型链保留名安全回落至 `'local'`）。 */
export function normalizeDelegationHostId(
  hostId: string | null | undefined,
): string {
  const trimmed = hostId?.trim() ?? '';
  return isSafeKey(trimmed) ? trimmed : DEFAULT_DELEGATION_HOST_ID;
}

/**
 * 确定性派生委派条目的完结时刻（ISO 8601）：
 * 1. 优先读取 `completedAt`（若后端已透出有效时间戳）；
 * 2. 否则按 `Date.parse(startedAt) + elapsedSeconds * 1000` 确定性推导；
 * 3. 无有效时间字段时返回 `null`。
 */
export function deriveSettledAt(
  item: Pick<
    DelegationVisibilityTarget,
    'startedAt' | 'completedAt' | 'elapsedSeconds'
  >,
): string | null {
  const rawCompleted = item.completedAt?.trim();
  if (rawCompleted) {
    const completedMs = Date.parse(rawCompleted);
    if (Number.isFinite(completedMs)) {
      return new Date(completedMs).toISOString();
    }
  }

  const rawStarted = item.startedAt?.trim();
  if (rawStarted) {
    const startedMs = Date.parse(rawStarted);
    if (Number.isFinite(startedMs)) {
      const elapsedSec =
        Number.isFinite(item.elapsedSeconds) && item.elapsedSeconds > 0
          ? item.elapsedSeconds
          : 0;
      return new Date(startedMs + elapsedSec * 1000).toISOString();
    }
  }

  return null;
}

/**
 * 确定性计算委派完结指纹（绑定状态与完结时间，避免复用同一委派会话开启新一轮任务后永久隐身）：
 * - 存在有效 `completedAt` 时返回 `${status}:${completedAt}`；
 * - 否则返回 `${status}:${startedAt}:${elapsedSeconds}`。
 */
export function deriveDelegationFingerprint(
  item: Pick<
    DelegationVisibilityTarget,
    'status' | 'startedAt' | 'completedAt' | 'elapsedSeconds'
  >,
): string {
  const rawCompleted = item.completedAt?.trim();
  if (rawCompleted && Number.isFinite(Date.parse(rawCompleted))) {
    return `${item.status}:${rawCompleted}`;
  }
  const safeStarted = item.startedAt?.trim() ?? '';
  const safeElapsed =
    Number.isFinite(item.elapsedSeconds) && item.elapsedSeconds >= 0
      ? item.elapsedSeconds
      : 0;
  return `${item.status}:${safeStarted}:${safeElapsed}`;
}

/**
 * 执行 4 条委派生命周期可见性规则，同时输出过期 `dismissedById` 清单与 24h 自动收敛信号：
 * 1. `running` / `needs_you` 永远可见，并标记过期 `dismissedById` 待清理；
 * 2. `failed` 永不受 `retiredBeforeAt` 与 24h 规则影响，仅当 `dismissedById[id] === fingerprint` 时收起；
 * 3. `completed` 命中单条指纹匹配、`settledAt <= retiredBeforeAt` 或「全员均为 `completed` 且最新完结 > 24h」时收起；
 * 4. 复用同一委派会话开启新一轮任务时，状态或指纹变化使其自动重现。
 */
export function evaluateDelegationVisibility<
  T extends DelegationVisibilityTarget,
>(
  items: readonly T[],
  record: SessionDelegationVisibilityRecord | null | undefined,
  nowMs: number = Date.now(),
): DelegationVisibilityEvaluation<T> {
  if (items.length === 0) {
    return { visibleItems: [], staleDismissedIds: [], expiredBy24h: false };
  }

  const dismissedMap = record?.dismissedById;
  const retiredMs =
    record?.retiredBeforeAt && record.retiredBeforeAt.trim()
      ? Date.parse(record.retiredBeforeAt)
      : Number.NaN;
  const hasValidWaterline = Number.isFinite(retiredMs);

  const candidates: T[] = [];
  const staleDismissedIds: string[] = [];

  for (const item of items) {
    const dismissedFp =
      dismissedMap && isSafeKey(item.id) && hasOwn(dismissedMap, item.id)
        ? dismissedMap[item.id]
        : undefined;

    // 规则 1：running / needs_you 永远保留，并清理过期手动收起指纹
    if (item.status === 'running' || item.status === 'needs_you') {
      candidates.push(item);
      if (dismissedFp !== undefined) {
        staleDismissedIds.push(item.id);
      }
      continue;
    }

    const fingerprint = deriveDelegationFingerprint(item);

    // 规则 2：failed 永不受水位线与 24h 规则影响，仅指纹精确匹配时收起
    if (item.status === 'failed') {
      if (dismissedFp === fingerprint) {
        continue;
      }
      if (dismissedFp !== undefined) {
        staleDismissedIds.push(item.id);
      }
      candidates.push(item);
      continue;
    }

    // 规则 3：completed 单条指纹匹配则收起；指纹变化则清理旧记录并继续评估
    if (dismissedFp === fingerprint) {
      continue;
    }
    if (dismissedFp !== undefined) {
      staleDismissedIds.push(item.id);
    }

    // 规则 3：新轮次翻篇水位线比对（数值毫秒比较，免疫 ISO 小数秒字典序差异）
    if (hasValidWaterline) {
      const settledAt = deriveSettledAt(item);
      const settledMs = settledAt ? Date.parse(settledAt) : Number.NaN;
      if (Number.isFinite(settledMs) && settledMs <= retiredMs) {
        continue;
      }
    }

    candidates.push(item);
  }

  // 规则 3（24h 跨天兜底）：仅当所有剩余可见项均为 completed，且最新完结距今 > 24h 时整体收敛
  if (
    candidates.length > 0 &&
    candidates.every((item) => item.status === 'completed')
  ) {
    let latestSettledMs = Number.NEGATIVE_INFINITY;
    let allHaveSettledTime = true;
    for (const item of candidates) {
      const settledAt = deriveSettledAt(item);
      const settledMs = settledAt ? Date.parse(settledAt) : Number.NaN;
      if (!Number.isFinite(settledMs)) {
        allHaveSettledTime = false;
        break;
      }
      if (settledMs > latestSettledMs) {
        latestSettledMs = settledMs;
      }
    }
    if (
      allHaveSettledTime &&
      Number.isFinite(nowMs) &&
      nowMs - latestSettledMs > STALE_COMPLETED_TTL_MS
    ) {
      return {
        visibleItems: [],
        staleDismissedIds,
        expiredBy24h: true,
      };
    }
  }

  return {
    visibleItems: candidates,
    staleDismissedIds,
    expiredBy24h: false,
  };
}

/** 依据父会话可见性记录过滤当前应展示的委派条目列表（纯函数）。 */
export function filterVisibleDelegations<T extends DelegationVisibilityTarget>(
  items: readonly T[],
  record: SessionDelegationVisibilityRecord | null | undefined,
  nowMs: number = Date.now(),
): T[] {
  return evaluateDelegationVisibility(items, record, nowMs).visibleItems;
}

/** 按 `touchedAt` 维持单主机最多 `MAX_DELEGATION_VISIBILITY_SESSIONS`（120）条记录的有界 LRU。 */
function enforceHostSessionLru(
  hostMap: Record<string, SessionDelegationVisibilityRecord>,
): Record<string, SessionDelegationVisibilityRecord> {
  const entries = Object.entries(hostMap);
  if (entries.length <= MAX_DELEGATION_VISIBILITY_SESSIONS) {
    return hostMap;
  }
  entries.sort((a, b) => a[1].touchedAt - b[1].touchedAt);
  const kept = entries.slice(
    entries.length - MAX_DELEGATION_VISIBILITY_SESSIONS,
  );
  const trimmed: Record<string, SessionDelegationVisibilityRecord> = {};
  for (const [sid, rec] of kept) {
    setOwn(trimmed, sid, rec);
  }
  return trimmed;
}

function sanitizeSessionRecord(
  raw: unknown,
): SessionDelegationVisibilityRecord | null {
  if (!isRecord(raw)) return null;
  const rawRetired =
    typeof raw.retiredBeforeAt === 'string' && raw.retiredBeforeAt.trim()
      ? raw.retiredBeforeAt.trim()
      : null;
  const retiredBeforeAt =
    rawRetired && Number.isFinite(Date.parse(rawRetired)) ? rawRetired : null;

  const dismissedById: Record<string, string> = {};
  if (isRecord(raw.dismissedById)) {
    for (const [id, fp] of Object.entries(raw.dismissedById)) {
      if (isSafeKey(id) && typeof fp === 'string' && fp.trim()) {
        setOwn(dismissedById, id, fp);
      }
    }
  }

  const touchedAt =
    typeof raw.touchedAt === 'number' &&
    Number.isFinite(raw.touchedAt) &&
    raw.touchedAt >= 0
      ? raw.touchedAt
      : 0;

  if (retiredBeforeAt === null && Object.keys(dismissedById).length === 0) {
    return null;
  }

  return {
    retiredBeforeAt,
    dismissedById,
    touchedAt,
  };
}

function sanitizePersistedPayload(
  raw: unknown,
): Record<string, Record<string, SessionDelegationVisibilityRecord>> {
  if (!isRecord(raw) || raw.version !== 1 || !isRecord(raw.hosts)) {
    return {};
  }
  const byHost: Record<
    string,
    Record<string, SessionDelegationVisibilityRecord>
  > = {};
  for (const [rawHostId, rawHostMap] of Object.entries(raw.hosts)) {
    if (!isSafeKey(rawHostId) || !isRecord(rawHostMap)) continue;
    const cleanHostMap: Record<string, SessionDelegationVisibilityRecord> = {};
    for (const [sid, rawRec] of Object.entries(rawHostMap)) {
      if (!isSafeKey(sid)) continue;
      const cleanRec = sanitizeSessionRecord(rawRec);
      if (cleanRec) {
        setOwn(cleanHostMap, sid, cleanRec);
      }
    }
    const bounded = enforceHostSessionLru(cleanHostMap);
    if (Object.keys(bounded).length > 0) {
      setOwn(byHost, rawHostId, bounded);
    }
  }
  return byHost;
}

function readPersistedVisibility(
  storage: Pick<Storage, 'getItem'> | null = typeof window !== 'undefined'
    ? window.localStorage
    : null,
): Record<string, Record<string, SessionDelegationVisibilityRecord>> {
  if (!storage) return {};
  try {
    const raw = storage.getItem(DELEGATION_VISIBILITY_STORAGE_KEY);
    if (!raw) return {};
    return sanitizePersistedPayload(JSON.parse(raw) as unknown);
  } catch {
    return {};
  }
}

function writePersistedVisibility(
  byHost: Record<string, Record<string, SessionDelegationVisibilityRecord>>,
  storage: Pick<Storage, 'setItem' | 'removeItem'> | null = typeof window !==
  'undefined'
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    if (Object.keys(byHost).length === 0) {
      storage.removeItem(DELEGATION_VISIBILITY_STORAGE_KEY);
      return;
    }
    const payload: PersistedDelegationVisibilityPayload = {
      version: 1,
      hosts: byHost,
    };
    storage.setItem(DELEGATION_VISIBILITY_STORAGE_KEY, JSON.stringify(payload));
  } catch {
    // 隐私模式或存储配额不足时静默降级为纯内存态
  }
}

function omitKey<T>(
  record: Record<string, T>,
  keyToOmit: string,
): Record<string, T> {
  if (!hasOwn(record, keyToOmit)) return record;
  const out: Record<string, T> = {};
  for (const [k, v] of Object.entries(record)) {
    if (k !== keyToOmit) {
      setOwn(out, k, v);
    }
  }
  return out;
}

/** 委派列表前端可见性 Store（按主机命名空间持久化，私有不裸导出）。 */
const useDelegationVisibilityStore = create<DelegationVisibilityStore>()((
  set,
  get,
) => {
  const commitByHost = (
    nextByHost: Record<
      string,
      Record<string, SessionDelegationVisibilityRecord>
    >,
  ) => {
    set({ byHost: nextByHost });
    writePersistedVisibility(nextByHost);
  };

  const updateSessionRecord = (
    rawHostId: string | null | undefined,
    sessionId: string,
    updater: (
      prev: SessionDelegationVisibilityRecord | undefined,
    ) => SessionDelegationVisibilityRecord | null,
  ) => {
    const cleanSid = sessionId.trim();
    if (!isSafeKey(cleanSid)) return;
    const hostKey = normalizeDelegationHostId(rawHostId);
    const state = get();
    const prevHostMap = hasOwn(state.byHost, hostKey)
      ? state.byHost[hostKey]
      : undefined;
    const prevRec =
      prevHostMap && hasOwn(prevHostMap, cleanSid)
        ? prevHostMap[cleanSid]
        : undefined;
    const nextRec = updater(prevRec);
    if (nextRec === prevRec) return;

    let nextHostMap: Record<string, SessionDelegationVisibilityRecord>;
    if (
      nextRec === null ||
      (nextRec.retiredBeforeAt === null &&
        Object.keys(nextRec.dismissedById).length === 0)
    ) {
      if (!prevHostMap || !hasOwn(prevHostMap, cleanSid)) return;
      nextHostMap = omitKey(prevHostMap, cleanSid);
    } else {
      const merged: Record<string, SessionDelegationVisibilityRecord> = {
        ...(prevHostMap ?? {}),
      };
      setOwn(merged, cleanSid, nextRec);
      nextHostMap = enforceHostSessionLru(merged);
    }

    const nextByHost: Record<
      string,
      Record<string, SessionDelegationVisibilityRecord>
    > = { ...state.byHost };
    if (Object.keys(nextHostMap).length === 0) {
      commitByHost(omitKey(nextByHost, hostKey));
    } else {
      setOwn(nextByHost, hostKey, nextHostMap);
      commitByHost(nextByHost);
    }
  };

  return {
    byHost: readPersistedVisibility(),
    actions: {
      dismissDelegation: (hostId, sessionId, item, nowMs = Date.now()) => {
        if (
          !isSafeKey(item.id) ||
          item.status === 'running' ||
          item.status === 'needs_you'
        ) {
          return;
        }
        const fingerprint = deriveDelegationFingerprint(item);
        updateSessionRecord(hostId, sessionId, (prev) => {
          const nextDismissed: Record<string, string> = {
            ...(prev?.dismissedById ?? {}),
          };
          setOwn(nextDismissed, item.id, fingerprint);
          return {
            retiredBeforeAt: prev?.retiredBeforeAt ?? null,
            dismissedById: nextDismissed,
            touchedAt: nowMs,
          };
        });
      },

      clearCompletedDelegations: (
        hostId,
        sessionId,
        items,
        nowMs = Date.now(),
      ) => {
        const normalizedHost = normalizeDelegationHostId(hostId);
        const cleanSid = sessionId.trim();
        const state = get();
        const prevHostMap = hasOwn(state.byHost, normalizedHost)
          ? state.byHost[normalizedHost]
          : undefined;
        const prevRec =
          prevHostMap && isSafeKey(cleanSid) && hasOwn(prevHostMap, cleanSid)
            ? prevHostMap[cleanSid]
            : undefined;

        const visibleBefore = filterVisibleDelegations(items, prevRec, nowMs);
        const visibleCompleted = visibleBefore.filter(
          (item) => item.status === 'completed' && isSafeKey(item.id),
        );

        const clearedIds: string[] = [];
        const clearedFingerprints: Record<string, string> = {};
        const previousDismissedById: Record<string, string | undefined> = {};

        for (const item of visibleCompleted) {
          clearedIds.push(item.id);
          setOwn(
            clearedFingerprints,
            item.id,
            deriveDelegationFingerprint(item),
          );
          const prevFp =
            prevRec && hasOwn(prevRec.dismissedById, item.id)
              ? prevRec.dismissedById[item.id]
              : undefined;
          setOwn(previousDismissedById, item.id, prevFp);
        }

        const snapshot: ClearCompletedUndoSnapshot = {
          hostId: normalizedHost,
          sessionId: cleanSid,
          clearedIds,
          clearedFingerprints,
          previousDismissedById,
          previousRetiredBeforeAt: prevRec?.retiredBeforeAt ?? null,
          hadRecordBefore: prevRec !== undefined,
          clearedCount: clearedIds.length,
        };

        if (clearedIds.length === 0 || !isSafeKey(cleanSid)) {
          return snapshot;
        }

        updateSessionRecord(normalizedHost, cleanSid, (prev) => {
          const nextDismissed: Record<string, string> = {
            ...(prev?.dismissedById ?? {}),
          };
          for (const id of clearedIds) {
            const fp = hasOwn(clearedFingerprints, id)
              ? clearedFingerprints[id]
              : undefined;
            if (fp !== undefined) {
              setOwn(nextDismissed, id, fp);
            }
          }
          return {
            retiredBeforeAt: prev?.retiredBeforeAt ?? null,
            dismissedById: nextDismissed,
            touchedAt: nowMs,
          };
        });

        return snapshot;
      },

      undoClearCompletedDelegations: (snapshot, nowMs = Date.now()) => {
        if (
          snapshot.clearedIds.length === 0 ||
          !isSafeKey(snapshot.sessionId)
        ) {
          return;
        }
        updateSessionRecord(snapshot.hostId, snapshot.sessionId, (prev) => {
          // 若记录已被清空或淘汰，绝不复活已清理会话
          if (!prev) return null;
          let nextDismissed: Record<string, string> = {
            ...prev.dismissedById,
          };
          let mutated = false;
          for (const id of snapshot.clearedIds) {
            if (!isSafeKey(id)) continue;
            const writtenFp = hasOwn(snapshot.clearedFingerprints, id)
              ? snapshot.clearedFingerprints[id]
              : undefined;
            const currentFp = hasOwn(nextDismissed, id)
              ? nextDismissed[id]
              : undefined;
            // 仅当当前指纹仍等于本次清除写入的指纹时才回滚，避免误撤后续新一轮的手动收起
            if (writtenFp === undefined || currentFp !== writtenFp) {
              continue;
            }
            const prevValue = hasOwn(snapshot.previousDismissedById, id)
              ? snapshot.previousDismissedById[id]
              : undefined;
            if (prevValue === undefined) {
              nextDismissed = omitKey(nextDismissed, id);
            } else {
              setOwn(nextDismissed, id, prevValue);
            }
            mutated = true;
          }
          if (!mutated) return prev;
          if (
            prev.retiredBeforeAt === null &&
            Object.keys(nextDismissed).length === 0
          ) {
            return null;
          }
          return {
            retiredBeforeAt: prev.retiredBeforeAt,
            dismissedById: nextDismissed,
            touchedAt: nowMs,
          };
        });
      },

      retireCompletedOnNewTurn: (hostId, sessionId, options) => {
        const nowMs = options?.nowMs ?? Date.now();
        let waterlineMs = options?.nowIso ? Date.parse(options.nowIso) : nowMs;
        if (!Number.isFinite(waterlineMs)) {
          waterlineMs = nowMs;
        }
        if (options?.currentItems) {
          for (const item of options.currentItems) {
            if (item.status !== 'completed') continue;
            const settledAt = deriveSettledAt(item);
            const settledMs = settledAt ? Date.parse(settledAt) : Number.NaN;
            if (Number.isFinite(settledMs) && settledMs > waterlineMs) {
              waterlineMs = settledMs;
            }
          }
        }

        updateSessionRecord(hostId, sessionId, (prev) => {
          const prevMs = prev?.retiredBeforeAt
            ? Date.parse(prev.retiredBeforeAt)
            : Number.NaN;
          const effectiveMs =
            Number.isFinite(prevMs) && prevMs > waterlineMs
              ? prevMs
              : waterlineMs;
          const nextIso = new Date(effectiveMs).toISOString();
          if (prev && prev.retiredBeforeAt === nextIso) {
            return prev;
          }
          return {
            retiredBeforeAt: nextIso,
            dismissedById: prev?.dismissedById ?? {},
            touchedAt: nowMs,
          };
        });
      },

      pruneStaleDismissed: (
        hostId,
        sessionId,
        staleIds,
        nowMs = Date.now(),
      ) => {
        if (staleIds.length === 0) return;
        updateSessionRecord(hostId, sessionId, (prev) => {
          if (!prev) return null;
          let mutated = false;
          const nextDismissed: Record<string, string> = {};
          const staleSet = new Set(staleIds);
          for (const [id, fp] of Object.entries(prev.dismissedById)) {
            if (staleSet.has(id)) {
              mutated = true;
              continue;
            }
            setOwn(nextDismissed, id, fp);
          }
          if (!mutated) return prev;
          if (
            prev.retiredBeforeAt === null &&
            Object.keys(nextDismissed).length === 0
          ) {
            return null;
          }
          return {
            retiredBeforeAt: prev.retiredBeforeAt,
            dismissedById: nextDismissed,
            touchedAt: nowMs,
          };
        });
      },

      clearSessionVisibility: (hostId, sessionId) => {
        updateSessionRecord(hostId, sessionId, () => null);
      },
    },
  };
});

/** 订阅指定主机与父会话的委派列表可见性记录。 */
export function useSessionDelegationVisibility(
  hostId: string | null | undefined,
  sessionId: string,
): SessionDelegationVisibilityRecord | null {
  const hostKey = normalizeDelegationHostId(hostId);
  return useDelegationVisibilityStore((state) => {
    const hostMap = hasOwn(state.byHost, hostKey)
      ? state.byHost[hostKey]
      : undefined;
    if (!hostMap || !isSafeKey(sessionId) || !hasOwn(hostMap, sessionId)) {
      return null;
    }
    return hostMap[sessionId] ?? null;
  });
}

export const useDelegationVisibilityActions = (): DelegationVisibilityActions =>
  useDelegationVisibilityStore((state) => state.actions);

export const getDelegationVisibilityState = (): DelegationVisibilityState =>
  useDelegationVisibilityStore.getState();

export const getDelegationVisibilityActions = (): DelegationVisibilityActions =>
  useDelegationVisibilityStore.getState().actions;

export const rehydrateDelegationVisibility = (): void => {
  useDelegationVisibilityStore.setState({ byHost: readPersistedVisibility() });
};

export const resetDelegationVisibilityState = (): void => {
  useDelegationVisibilityStore.setState({ byHost: {} });
};
