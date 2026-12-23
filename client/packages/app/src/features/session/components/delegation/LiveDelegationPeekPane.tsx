/**
 * 右侧分屏实时围观容器（`LiveDelegationPeekPane`）：
 * - 按需为被围观队友建立单条 `GET /v1/sessions/{child_sid}/stream`（绝不为未打开的后台队友并发建流），
 *   切台或关闭分屏时自动释放旧流；
 * - 实时消费 `useTranscript(childSessionId)`、`useStreamBuffers(childSessionId)` 与
 *   `useSessionDelegations(parentSessionId)` 驱动 `DelegatedSessionPeekPane`；
 * - 底部独立输入框直连 `POST /v1/sessions/{child_sid}/messages`（运行中插队纠偏）与
 *   `POST /v1/sessions/{child_sid}/stop`；待决卡直连 `POST /v1/inbox/{id}/resolve`；
 *   右上角「完整会话 ↗」跳转 `/s/{child_sid}`。
 */

import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo } from 'react';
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
import { createIdempotencyKey, type SessionDelegationView } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { useStreamBuffers } from '@/store/stream-buffer';

export interface LiveDelegationPeekPaneProps {
  /** 父控会话 ID（用于读取全部队友列表以支持顶栏快速切台）。 */
  parentSessionId: string;
  /** 当前正在分屏围观的子会话 ID。 */
  childSessionId: string;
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

/**
 * 生产接线版右侧分屏实时围观面板。
 */
export function LiveDelegationPeekPane({
  parentSessionId,
  childSessionId,
  fallbackMeta,
  onSelectPeer,
  onClose,
  className,
}: LiveDelegationPeekPaneProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, pick } = useI18n();

  // 按需订阅单条被围观队友的 Session SSE，卸载或切换队友时自动关闭流
  useEffect(() => shell?.openStream(childSessionId), [shell, childSessionId]);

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
      if (!shell) return;
      const deliveryMode = item.status === 'running' ? 'steer' : 'auto';
      void shell
        .send(item.sessionId, text, [], { deliveryMode })
        .then(() => {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(item.sessionId),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.sessionDelegations(parentSessionId),
          });
        })
        .catch((err: unknown) => {
          toast.error(describeError(err, locale).text);
        });
    },
    [locale, parentSessionId, queryClient, shell],
  );

  const handleStopDelegation = useCallback(
    (item: LiveDelegationItem) => {
      if (!shell) return;
      void shell.api
        .stopSession(item.sessionId)
        .then(() => {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(item.sessionId),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.sessionDelegations(parentSessionId),
          });
        })
        .catch((err: unknown) => {
          toast.error(describeError(err, locale).text);
        });
    },
    [locale, parentSessionId, queryClient, shell],
  );

  const handleResolveDecision = useCallback(
    (item: LiveDelegationItem, option: DelegationDecisionOption) => {
      if (!shell) return;
      const raw = rawBySessionId.get(item.sessionId);
      const pending = raw?.pending_decision;
      if (!pending?.inbox_item_id) return;

      const idempotencyKey = createIdempotencyKey();
      void shell.api
        .resolveInboxItem(
          pending.inbox_item_id,
          {
            kind: 'choice',
            decision: option.label,
            decided_via: 'app',
            ...(pending.args_hash
              ? { expected_args_hash: pending.args_hash }
              : {}),
            expected_revision: pending.revision,
          },
          undefined,
          idempotencyKey,
        )
        .then(() =>
          Promise.all([
            queryClient.invalidateQueries({ queryKey: ['inbox'] }),
            queryClient.invalidateQueries({
              queryKey: queryKeys.session(item.sessionId),
            }),
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionDelegations(parentSessionId),
            }),
          ]),
        )
        .catch((err: unknown) => {
          toast.error(describeError(err, locale).text);
        });
    },
    [locale, parentSessionId, queryClient, rawBySessionId, shell],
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
      className={className}
    />
  );
}
