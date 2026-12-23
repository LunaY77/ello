/**
 * 右侧分屏实时围观容器（`LiveDelegationPeekPane`）：
 * - 仅在标签处于激活可见态（`isActive === true`）时按需建立单条 `GET /v1/sessions/{child_sid}/stream`，
 *   失活、切队友或关闭分屏时立刻释放旧流，杜绝后台保活 N 路并发 SSE 泄漏；
 * - 实时消费 `useTranscript(childSessionId)`、`useStreamBuffers(childSessionId)` 与
 *   `useSessionDelegations(parentSessionId)` 驱动 `DelegatedSessionPeekPane`；
 * - 内联决策严格对照真实 `InboxItem.kind`（`choice`、`cmd`、`browser_write`、`computer_foreground`、
 *   `soul_edit`、`browser_handoff`）构造精确协议载荷，附带同步互斥锁、稳定 `Idempotency-Key` 复用与
 *   `expected_revision` / `expected_args_hash` 校验；复杂或缺失哈希的高危项自动引导跳转至完整会话处理。
 */

import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { buildSteps } from '../../model/steps';
import { useTranscript } from '../../model/use-transcript';

import { DelegatedSessionPeekPane } from './DelegatedSessionPeekPane';
import {
  enrichDelegationItemWithLiveStream,
  mapApiDelegationToLiveItem,
} from './live-delegation-adapter';
import type {
  DelegationDecisionOption,
  LiveDelegationItem,
} from './live-delegation-types';

import {
  queryKeys,
  useSession,
  useSessionDelegations,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  createIdempotencyKey,
  type InboxItem,
  type InboxResolveRequest,
  type SessionDelegationView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { useStreamBuffers } from '@/store/stream-buffer';

export interface LiveDelegationPeekPaneProps {
  /** 父控会话 ID（用于读取全部队友列表以支持顶栏快速切台）。 */
  parentSessionId: string;
  /** 当前正在分屏围观的子会话 ID。 */
  childSessionId: string;
  /** 标签当前是否处于激活可见态；失活时必须释放子会话 SSE。 */
  isActive?: boolean;
  /** 可选初始展示兜底元数据（首帧请求未返前占位）。 */
  fallbackMeta?: {
    delegationId?: string;
    botId?: string;
    botName?: string;
    botAvatar?: string | null;
    title?: string;
  };
  /** 顶栏快速切换到另一路队友时的回调。 */
  onSelectPeer?: (item: LiveDelegationItem) => void;
  /** 关闭围观分屏回调。 */
  onClose?: () => void;
  className?: string;
}

const HIGH_RISK_INBOX_KINDS = new Set([
  'cmd',
  'browser_write',
  'computer_foreground',
  'soul_edit',
]);

function normalizeAllowDeny(label: string): 'allow' | 'deny' | null {
  const lower = label.trim().toLowerCase();
  if (lower === 'allow' || lower === 'approve' || lower === '允许') {
    return 'allow';
  }
  if (lower === 'deny' || lower === 'reject' || lower === '拒绝') {
    return 'deny';
  }
  return null;
}

function normalizeBrowserHandoffAction(
  label: string,
): 'completed' | 'cancel' | null {
  const lower = label.trim().toLowerCase();
  if (
    lower === 'completed' ||
    lower === 'complete' ||
    lower === 'done' ||
    lower === '继续执行'
  ) {
    return 'completed';
  }
  if (
    lower === 'cancel' ||
    lower === 'dismiss' ||
    lower === 'deny' ||
    lower === '取消'
  ) {
    return 'cancel';
  }
  return null;
}

function findMatchingChoiceOptionId(
  payload: unknown,
  label: string,
): string | null {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return null;
  }
  const rawOptions = (payload as Record<string, unknown>).options;
  if (!Array.isArray(rawOptions)) return null;
  const trimmed = label.trim();
  for (const entry of rawOptions) {
    if (!entry || typeof entry !== 'object') continue;
    const obj = entry as Record<string, unknown>;
    const optLabel = typeof obj.label === 'string' ? obj.label.trim() : '';
    const optId = typeof obj.id === 'string' ? obj.id.trim() : '';
    if (optId && (optLabel === trimmed || optId === trimmed)) {
      return optId;
    }
  }
  return null;
}

/**
 * 根据后端 `InboxItem.kind` 与审批协议构造严格的 `ResolveInboxItemRequest` 载荷；
 * 无法安全内联提交的类型或缺失必填哈希时返回 `null`，由调用方引导跳转完整会话处理。
 */
function buildInlineInboxResolvePayload(params: {
  inboxItem: InboxItem;
  optionLabel: string;
  fallbackArgsHash?: string | null;
  fallbackRevision?: number;
}): { body: InboxResolveRequest; fingerprint: string } | null {
  const { inboxItem, optionLabel, fallbackArgsHash, fallbackRevision } = params;
  const kind: string = inboxItem.kind;
  const expectedRevision = inboxItem.revision || fallbackRevision;
  const expectedArgsHash =
    inboxItem.args_hash?.trim() || fallbackArgsHash?.trim() || null;

  if (HIGH_RISK_INBOX_KINDS.has(kind) && !expectedArgsHash) {
    return null;
  }

  const base = {
    decided_via: 'app' as const,
    ...(expectedRevision !== undefined && expectedRevision >= 1
      ? { expected_revision: expectedRevision }
      : {}),
    ...(expectedArgsHash ? { expected_args_hash: expectedArgsHash } : {}),
  };

  if (kind === 'choice') {
    const selectedId = findMatchingChoiceOptionId(
      inboxItem.payload,
      optionLabel,
    );
    return {
      body: {
        kind: 'choice',
        decision: optionLabel,
        ...(selectedId ? { selected_option_ids: [selectedId] } : {}),
        ...base,
      },
      fingerprint: `${inboxItem.id}:${String(expectedRevision ?? 0)}:choice:${selectedId ?? optionLabel}`,
    };
  }

  if (
    kind === 'cmd' ||
    kind === 'browser_write' ||
    kind === 'computer_foreground'
  ) {
    const decision = normalizeAllowDeny(optionLabel);
    if (!decision) return null;
    return {
      body: {
        kind,
        decision,
        remember_scope: 'once',
        ...base,
      },
      fingerprint: `${inboxItem.id}:${String(expectedRevision ?? 0)}:${kind}:${decision}`,
    };
  }

  if (kind === 'soul_edit') {
    const decision = normalizeAllowDeny(optionLabel);
    if (!decision) return null;
    return {
      body: {
        kind: 'soul_edit',
        decision,
        ...base,
      },
      fingerprint: `${inboxItem.id}:${String(expectedRevision ?? 0)}:soul_edit:${decision}`,
    };
  }

  if (kind === 'browser_handoff') {
    const action = normalizeBrowserHandoffAction(optionLabel);
    if (!action) return null;
    return {
      body: {
        kind: 'browser_handoff',
        action,
        decided_via: 'app',
        ...(expectedRevision !== undefined && expectedRevision >= 1
          ? { expected_revision: expectedRevision }
          : {}),
      },
      fingerprint: `${inboxItem.id}:${String(expectedRevision ?? 0)}:browser_handoff:${action}`,
    };
  }

  return null;
}

/**
 * 右侧分屏实时围观面板（按需单流围观 + 强类型内联决策与并发保护）。
 */
export function LiveDelegationPeekPane({
  parentSessionId,
  childSessionId,
  isActive = true,
  fallbackMeta,
  onSelectPeer,
  onClose,
  className,
}: LiveDelegationPeekPaneProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, pick } = useI18n();

  const mountedRef = useRef(true);
  const activeChildSessionRef = useRef(childSessionId);
  activeChildSessionRef.current = childSessionId;

  const resolvingRef = useRef(false);
  const steeringRef = useRef(false);
  const stoppingRef = useRef(false);
  const [resolvingDecision, setResolvingDecision] = useState(false);
  const [sendingSteer, setSendingSteer] = useState(false);
  const [stopping, setStopping] = useState(false);
  const decisionIdempotencyKeysRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 切换围观队友时立即复位按钮忙碌态与同步互斥锁，避免旧队友请求阻断新队友操作
  useEffect(() => {
    resolvingRef.current = false;
    steeringRef.current = false;
    stoppingRef.current = false;
    setResolvingDecision(false);
    setSendingSteer(false);
    setStopping(false);
  }, [childSessionId]);

  // 仅在标签处于激活可见态时订阅单条子会话 Session SSE；失活、切队友或卸载立即释放流
  useEffect(() => {
    if (!isActive || !shell || !childSessionId) return;
    return shell.openStream(childSessionId);
  }, [isActive, shell, childSessionId]);

  const delegationsQuery = useSessionDelegations(parentSessionId);
  const { data: childSession } = useSession(childSessionId);
  const transcript = useTranscript(childSessionId);
  const drafts = useStreamBuffers(childSessionId);
  const stepsResult = useMemo(
    () => buildSteps(transcript.records),
    [transcript.records],
  );

  const rawBySessionId = useMemo(() => {
    const map = new Map<string, SessionDelegationView>();
    for (const item of delegationsQuery.items) {
      map.set(item.session_id, item);
    }
    return map;
  }, [delegationsQuery.items]);

  const pendingInboxItemId =
    rawBySessionId.get(childSessionId)?.pending_decision?.inbox_item_id ?? null;

  // 预拉取待决 InboxItem 的权威 kind / args_hash / revision，避免内联拍板猜错类型
  const pendingInboxQuery = useQuery<InboxItem | null>({
    queryKey: ['inbox-item', pendingInboxItemId ?? ''],
    queryFn: ({ signal }) => {
      if (!shell || !pendingInboxItemId) return Promise.resolve(null);
      return shell.api.getInboxItem(pendingInboxItemId, signal);
    },
    enabled: Boolean(shell && isActive && pendingInboxItemId),
    staleTime: 10_000,
    retry: false,
  });

  const peers = useMemo(
    () => delegationsQuery.items.map(mapApiDelegationToLiveItem),
    [delegationsQuery.items],
  );

  const baseDelegation = useMemo<LiveDelegationItem>(() => {
    const matched = peers.find((p) => p.sessionId === childSessionId);
    if (matched) return matched;
    const runStatus = childSession?.active_run?.status;
    const derivedStatus: LiveDelegationItem['status'] =
      runStatus === 'waiting_for_user'
        ? 'needs_you'
        : runStatus === 'running' ||
            runStatus === 'queued' ||
            runStatus === 'waiting_for_peer'
          ? 'running'
          : runStatus === 'failed'
            ? 'failed'
            : 'completed';
    return {
      id: fallbackMeta?.delegationId ?? `dlg:${childSessionId}`,
      sessionId: childSessionId,
      botId: childSession?.bot_id ?? fallbackMeta?.botId ?? '',
      botName:
        childSession?.bot_name ||
        fallbackMeta?.botName ||
        pick({ zh: '协作者', en: 'Teammate' }),
      botAvatar: fallbackMeta?.botAvatar ?? null,
      title:
        childSession?.title ||
        fallbackMeta?.title ||
        pick({ zh: '委派任务', en: 'Delegated task' }),
      status: derivedStatus,
      currentActivity: childSession?.active_run?.current_activity ?? '',
      elapsedSeconds: 0,
    };
  }, [childSession, childSessionId, fallbackMeta, peers, pick]);

  const enrichedDelegation = useMemo(
    () =>
      enrichDelegationItemWithLiveStream(
        baseDelegation,
        stepsResult.steps,
        drafts,
      ),
    [baseDelegation, drafts, stepsResult.steps],
  );

  const handleSendSteer = useCallback(
    (item: LiveDelegationItem, text: string) => {
      if (!shell || steeringRef.current) return;
      const targetSessionId = item.sessionId;
      if (targetSessionId !== activeChildSessionRef.current) return;
      steeringRef.current = true;
      setSendingSteer(true);
      const deliveryMode = item.status === 'running' ? 'steer' : 'auto';
      void shell
        .send(targetSessionId, text, [], { deliveryMode })
        .then(() => {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(targetSessionId),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.sessionDelegations(parentSessionId),
          });
        })
        .catch((err: unknown) => {
          if (
            mountedRef.current &&
            activeChildSessionRef.current === targetSessionId
          ) {
            toast.error(describeError(err, locale).text);
          }
        })
        .finally(() => {
          if (activeChildSessionRef.current === targetSessionId) {
            steeringRef.current = false;
            if (mountedRef.current) setSendingSteer(false);
          }
        });
    },
    [locale, parentSessionId, queryClient, shell],
  );

  const handleStopDelegation = useCallback(
    (item: LiveDelegationItem) => {
      if (!shell || stoppingRef.current) return;
      const targetSessionId = item.sessionId;
      if (targetSessionId !== activeChildSessionRef.current) return;
      stoppingRef.current = true;
      setStopping(true);
      void shell.api
        .stopSession(targetSessionId)
        .then(() => {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(targetSessionId),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.sessionDelegations(parentSessionId),
          });
        })
        .catch((err: unknown) => {
          if (
            mountedRef.current &&
            activeChildSessionRef.current === targetSessionId
          ) {
            toast.error(describeError(err, locale).text);
          }
        })
        .finally(() => {
          if (activeChildSessionRef.current === targetSessionId) {
            stoppingRef.current = false;
            if (mountedRef.current) setStopping(false);
          }
        });
    },
    [locale, parentSessionId, queryClient, shell],
  );

  const handleResolveDecision = useCallback(
    (item: LiveDelegationItem, option: DelegationDecisionOption) => {
      if (!shell || resolvingRef.current) return;
      const targetSessionId = item.sessionId;
      if (targetSessionId !== activeChildSessionRef.current) return;
      const raw = rawBySessionId.get(targetSessionId);
      const pending = raw?.pending_decision;
      if (!pending?.inbox_item_id) return;

      resolvingRef.current = true;
      setResolvingDecision(true);

      void (async () => {
        try {
          const inboxItem =
            pendingInboxQuery.data?.id === pending.inbox_item_id
              ? pendingInboxQuery.data
              : await shell.api.getInboxItem(pending.inbox_item_id);

          if (
            !mountedRef.current ||
            activeChildSessionRef.current !== targetSessionId
          ) {
            return;
          }

          const built = buildInlineInboxResolvePayload({
            inboxItem,
            optionLabel: option.label,
            fallbackArgsHash: pending.args_hash,
            fallbackRevision: pending.revision,
          });
          if (!built) {
            navigate(targetSessionId);
            return;
          }

          let idempotencyKey = decisionIdempotencyKeysRef.current.get(
            built.fingerprint,
          );
          if (!idempotencyKey) {
            idempotencyKey = createIdempotencyKey();
            decisionIdempotencyKeysRef.current.set(
              built.fingerprint,
              idempotencyKey,
            );
          }

          await shell.api.resolveInboxItem(
            inboxItem.id,
            built.body,
            undefined,
            idempotencyKey,
          );
          decisionIdempotencyKeysRef.current.delete(built.fingerprint);

          await Promise.all([
            queryClient.invalidateQueries({ queryKey: ['inbox'] }),
            queryClient.invalidateQueries({
              queryKey: ['inbox-item', inboxItem.id],
            }),
            queryClient.invalidateQueries({
              queryKey: queryKeys.session(targetSessionId),
            }),
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionDelegations(parentSessionId),
            }),
          ]);
        } catch (err: unknown) {
          if (
            mountedRef.current &&
            activeChildSessionRef.current === targetSessionId
          ) {
            toast.error(describeError(err, locale).text);
          }
        } finally {
          if (activeChildSessionRef.current === targetSessionId) {
            resolvingRef.current = false;
            if (mountedRef.current) setResolvingDecision(false);
          }
        }
      })();
    },
    [
      locale,
      parentSessionId,
      pendingInboxQuery.data,
      queryClient,
      rawBySessionId,
      shell,
    ],
  );

  const handleOpenFullSession = useCallback((item: LiveDelegationItem) => {
    navigate(item.sessionId);
  }, []);

  return (
    <DelegatedSessionPeekPane
      delegation={enrichedDelegation}
      peers={peers.length > 1 ? peers : undefined}
      onSelectPeer={onSelectPeer}
      onOpenFullSession={handleOpenFullSession}
      onClose={onClose}
      onSendSteer={handleSendSteer}
      onStopDelegation={handleStopDelegation}
      onResolveDecision={handleResolveDecision}
      onReviewDecision={handleOpenFullSession}
      resolvingDecision={resolvingDecision}
      sendingSteer={sendingSteer}
      stopping={stopping}
      className={className}
    />
  );
}
