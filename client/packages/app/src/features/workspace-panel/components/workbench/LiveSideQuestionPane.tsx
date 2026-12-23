/**
 * 生产接线版 `/btw` 旁问面板（`LiveSideQuestionPane`）：
 * - 在线时完整对接 `POST /v1/sessions/{sid}/fork`（`mode: 'btw'`）、`GET /v1/sessions/{side_id}/stream`、
 *   `POST /v1/sessions/{sid}/side-chats/{side_id}/merge` 与 `POST /v1/sessions/{side_id}/promote`；
 * - 命令授权事件严格消费后端 `approval.requested` 携带的真实 `inbox_item_id` / `args_hash` / `revision`，
 *   并立即 invalidate `['inbox']`，绝不伪造 `apr-*` 假 ID；
 * - 当后端返回 `409` / `SESSION_BUSY` 时切换为自然中文/英文温和阻断提示，绝不暴露原始错误码。
 */

import { useQueryClient } from '@tanstack/react-query';
import { Check, ShieldAlert, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { SideQuestionPane } from './SideQuestionPane';
import type {
  SideQuestionMergeBlockReason,
  SideQuestionMessage,
  SideQuestionStatus,
} from './split-workbench-types';

import { Button } from '@/components/ui/button';
import { queryKeys, useSession, useShell } from '@/features/connection';
import {
  buildSideChatReply,
  detectSideChatApprovalCommand,
  getSideChatState,
  streamTextIntoSideChat,
  useSideChatStore,
  type SideChatApproval,
  type SideChatThread,
  type SideChatTurn,
} from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import { ApiError, createIdempotencyKey, type RecordLine } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import type { PanelTab } from '@/store/workbench';

function extractTurnsFromRecords(
  records: readonly RecordLine[],
): SideChatTurn[] {
  const turns: SideChatTurn[] = [];
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    if (item.type !== 'message') continue;
    if (item.role === 'user') {
      const text =
        typeof item.content === 'string'
          ? item.content
          : item.content
              .filter(
                (
                  part,
                ): part is Extract<
                  (typeof item.content)[number],
                  { type: 'input_text' }
                > => part.type === 'input_text',
              )
              .map((part) => part.text)
              .join('\n')
              .trim();
      if (text) {
        turns.push({
          id: `u-rec-${line.seq}`,
          role: 'user',
          text,
          createdAt: meta.at,
        });
      }
    } else {
      const text = item.content
        .map((part) => (part.type === 'output_text' ? part.text : part.refusal))
        .filter(Boolean)
        .join('\n\n')
        .trim();
      if (text) {
        turns.push({
          id: `a-rec-${line.seq}`,
          role: 'assistant',
          text,
          createdAt: meta.at,
        });
      }
    }
  }
  return turns;
}

function isBusyConflictError(err: unknown): boolean {
  if (err instanceof ApiError) {
    return err.status === 409 || err.code === 'SESSION_BUSY';
  }
  return false;
}

function formatHHMM(iso: string): string | undefined {
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return undefined;
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

export interface LiveSideQuestionPaneProps {
  tab: PanelTab;
  fallbackBotId: string | null;
  /** 可选关闭旁问回调（未隐藏关闭钮时使用）。 */
  onClose?: () => void;
  /** 隐藏内部顶栏关闭钮（分屏标签格自带关闭按钮时开启）。 */
  hideCloseButton?: boolean;
  /** 可选自动发送的初始旁问问题（例如主会话输入 `/btw <问题>` 后立即发起）。 */
  initialPrompt?: string | null;
  className?: string;
}

/**
 * 生产接线版 `/btw` 旁问面板：复用纯展示组件 `SideQuestionPane`，完整打通后端 fork/stream/approval/merge/promote。
 */
export function LiveSideQuestionPane({
  tab,
  fallbackBotId,
  onClose,
  hideCloseButton = true,
  initialPrompt = null,
  className,
}: LiveSideQuestionPaneProps) {
  const { t, locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const sourceSessionId = tab.sourceSessionId ?? 's-local';
  const botId = tab.botId ?? fallbackBotId;
  const isLiveBackend = Boolean(
    shell && tab.sourceSessionId && tab.sourceSessionId !== 's-local',
  );
  const { data: sourceSession } = useSession(
    isLiveBackend ? sourceSessionId : null,
  );

  const storeThread = useSideChatStore((state) => state.threads[tab.id]);
  const [merging, setMerging] = useState(false);
  const [promoting, setPromoting] = useState(false);
  const [resolvingApprovalId, setResolvingApprovalId] = useState<string | null>(
    null,
  );
  const [mergeBlockedReason, setMergeBlockedReason] =
    useState<SideQuestionMergeBlockReason | null>(null);
  const [lastPrompt, setLastPrompt] = useState('');
  const [liveSideSessionId, setLiveSideSessionId] = useState<string | null>(
    tab.sideSessionId ?? storeThread?.sideSessionId ?? null,
  );

  const sideSessionIdRef = useRef<string | null>(
    tab.sideSessionId ?? storeThread?.sideSessionId ?? null,
  );
  const hydratedSideIdRef = useRef<string | null>(null);
  const autoSentPromptRef = useRef<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const approvalIdempotencyKeysRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    mountedRef.current = true;
    if (tab.sideSessionId) {
      sideSessionIdRef.current = tab.sideSessionId;
      setLiveSideSessionId(tab.sideSessionId);
    }
    getSideChatState().ensureThread({
      id: tab.id,
      sourceSessionId,
      sourceSeq: tab.sourceSeq,
      sourceNodeId: tab.sourceNodeId,
      sideSessionId: tab.sideSessionId,
      botId,
      title: tab.title || t('panel.tabFork'),
      excerpt: tab.excerpt,
    });
    return () => {
      mountedRef.current = false;
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, [
    botId,
    sourceSessionId,
    t,
    tab.excerpt,
    tab.id,
    tab.sideSessionId,
    tab.sourceNodeId,
    tab.sourceSeq,
    tab.title,
  ]);

  // 复开已有旁问会话时，从后端拉取真实记录水合历史轮次，并按 SideChatSummaryView.status 对齐终态
  useEffect(() => {
    if (
      !isLiveBackend ||
      !shell ||
      !liveSideSessionId ||
      hydratedSideIdRef.current === liveSideSessionId ||
      (storeThread && storeThread.turns.length > 0)
    ) {
      return;
    }
    hydratedSideIdRef.current = liveSideSessionId;
    const controller = new AbortController();
    void shell.api
      .records(liveSideSessionId, { limit: 200 }, controller.signal)
      .then((res) => {
        if (!mountedRef.current || controller.signal.aborted) return;
        const current = getSideChatState().threads[tab.id];
        if (!current || current.turns.length > 0) return;
        const hydrated = extractTurnsFromRecords(res.records);
        const serverSummary = sourceSession?.side_chats.find(
          (item) => item.id === liveSideSessionId,
        );
        const nextStatus =
          serverSummary?.status === 'merged'
            ? 'merged'
            : serverSummary?.status === 'promoted'
              ? 'promoted'
              : serverSummary?.has_active_run
                ? 'streaming'
                : current.status;
        getSideChatState().upsertThread({
          ...current,
          sideSessionId: liveSideSessionId,
          status: nextStatus,
          ...(hydrated.length > 0 ? { turns: hydrated } : {}),
        });
      })
      .catch(() => undefined);
    return () => {
      controller.abort();
    };
  }, [
    isLiveBackend,
    liveSideSessionId,
    shell,
    sourceSession?.side_chats,
    storeThread,
    tab.id,
  ]);

  const thread: SideChatThread = useMemo(
    () =>
      storeThread ?? {
        id: tab.id,
        sourceSessionId,
        sourceSeq: tab.sourceSeq,
        sourceNodeId: tab.sourceNodeId,
        sideSessionId: liveSideSessionId ?? tab.sideSessionId,
        botId,
        title: tab.title || t('panel.tabFork'),
        excerpt: tab.excerpt,
        status: 'active',
        turns: [],
        updatedAt: new Date().toISOString(),
      },
    [
      botId,
      liveSideSessionId,
      sourceSessionId,
      storeThread,
      t,
      tab.excerpt,
      tab.id,
      tab.sideSessionId,
      tab.sourceNodeId,
      tab.sourceSeq,
      tab.title,
    ],
  );

  const isStreaming = thread.status === 'streaming';
  const isAwaitingApproval = thread.status === 'awaiting_approval';
  const isMerged = thread.status === 'merged';
  const isPromoted = thread.status === 'promoted';

  const ensureLiveSideSession = useCallback(
    async (questionTitle?: string): Promise<string | null> => {
      if (!shell || !tab.sourceSessionId) return null;
      if (sideSessionIdRef.current) return sideSessionIdRef.current;
      const rawTitle = questionTitle?.trim() || tab.title?.trim() || '';
      const forked = await shell.api.forkSession(tab.sourceSessionId, {
        mode: 'btw',
        up_to_node_id: tab.sourceNodeId ?? null,
        title: rawTitle ? rawTitle.slice(0, 80) : null,
      });
      const sideId = forked.session.id;
      hydratedSideIdRef.current = sideId;
      sideSessionIdRef.current = sideId;
      setLiveSideSessionId(sideId);
      const currentStatus =
        getSideChatState().threads[tab.id]?.status ?? 'active';
      getSideChatState().setStatus(tab.id, currentStatus, {
        sideSessionId: sideId,
      });
      await queryClient.invalidateQueries({
        queryKey: queryKeys.session(tab.sourceSessionId),
      });
      return sideId;
    },
    [
      queryClient,
      shell,
      tab.id,
      tab.sourceNodeId,
      tab.sourceSessionId,
      tab.title,
    ],
  );

  const streamOfflineReply = useCallback(
    async (
      prompt: string,
      turnId: string,
      approvalOutcome?: 'allowed' | 'denied',
    ) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      setMergeBlockedReason(null);
      getSideChatState().setStatus(tab.id, 'streaming', {
        errorMessage: undefined,
      });
      const fullText = buildSideChatReply(
        prompt,
        thread.title,
        locale,
        approvalOutcome,
      );
      const finished = await streamTextIntoSideChat({
        sideChatId: tab.id,
        turnId,
        fullText,
        signal: controller.signal,
        chunkDelayMs: 12,
      });
      if (!mountedRef.current) return;
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
      getSideChatState().setStatus(tab.id, 'active');
      if (!finished) {
        toast.message(t('fork.stopped'));
      }
    },
    [locale, t, tab.id, thread.title],
  );

  const streamLiveReply = useCallback(
    async (prompt: string, turnId: string) => {
      if (!shell) return;
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      setMergeBlockedReason(null);
      getSideChatState().setStatus(tab.id, 'streaming', {
        errorMessage: undefined,
      });

      try {
        const sideId = await ensureLiveSideSession(prompt);
        if (!sideId) throw new Error('Side chat session could not be created');

        let accumulated = '';
        const streamPromise = shell.api
          .streamSession(
            sideId,
            {
              onFrame: (frame) => {
                if (!mountedRef.current || frame.kind !== 'event') return;
                const evt = frame.data;
                const data = evt.payload;
                if (evt.event === 'text.delta') {
                  const chunk =
                    typeof data.delta === 'string'
                      ? data.delta
                      : typeof data.text === 'string'
                        ? data.text
                        : '';
                  if (chunk) {
                    accumulated += chunk;
                    getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                      ...turn,
                      text: accumulated,
                      streaming: true,
                    }));
                  }
                } else if (evt.event === 'approval.requested') {
                  // 与主会话一致：收到审批事件立即 invalidate ['inbox']，严格消费真实 inb_* ID
                  void queryClient.invalidateQueries({ queryKey: ['inbox'] });
                  const realInboxId =
                    typeof data.inbox_item_id === 'string' &&
                    data.inbox_item_id.trim().length > 0
                      ? data.inbox_item_id.trim()
                      : '';
                  const toolName =
                    typeof data.tool_name === 'string' && data.tool_name.trim()
                      ? data.tool_name.trim()
                      : typeof data.tool === 'string' && data.tool.trim()
                        ? data.tool.trim()
                        : 'bash';
                  const commandText =
                    typeof data.command === 'string' && data.command.trim()
                      ? data.command.trim()
                      : typeof data.summary === 'string' && data.summary.trim()
                        ? data.summary.trim()
                        : toolName;
                  const summaryText =
                    typeof data.summary === 'string' && data.summary.trim()
                      ? data.summary.trim()
                      : prompt;
                  const argsHash =
                    typeof data.args_hash === 'string' ? data.args_hash : null;
                  const revision =
                    typeof data.revision === 'number'
                      ? data.revision
                      : undefined;

                  const applyApproval = (
                    resolvedId: string,
                    meta?: {
                      argsHash?: string | null;
                      revision?: number;
                      summary?: string;
                    },
                  ) => {
                    if (!mountedRef.current || !resolvedId) return;
                    getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                      ...turn,
                      streaming: false,
                      approval: {
                        id: resolvedId,
                        tool: toolName,
                        command: commandText,
                        summary: meta?.summary ?? summaryText,
                        status: 'pending',
                        argsHash: meta?.argsHash ?? argsHash,
                        revision: meta?.revision ?? revision,
                      },
                    }));
                    getSideChatState().setStatus(tab.id, 'awaiting_approval');
                  };

                  if (realInboxId) {
                    applyApproval(realInboxId);
                  } else {
                    void shell.api
                      .listInbox({
                        state: 'pending',
                        session_id: sideId,
                        limit: 10,
                      })
                      .then((res) => {
                        const pending = res.items.find(
                          (item) =>
                            item.kind === 'cmd' && item.state === 'pending',
                        );
                        if (pending) {
                          applyApproval(pending.id, {
                            argsHash: pending.args_hash ?? null,
                            revision: pending.revision,
                            summary: pending.summary || summaryText,
                          });
                        }
                      })
                      .catch(() => undefined);
                  }
                } else if (evt.event === 'approval.resolved') {
                  void queryClient.invalidateQueries({ queryKey: ['inbox'] });
                  const approved = data.approved === true;
                  getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                    ...turn,
                    streaming: true,
                    approval: turn.approval
                      ? {
                          ...turn.approval,
                          status: approved ? 'allowed' : 'denied',
                        }
                      : undefined,
                  }));
                  getSideChatState().setStatus(tab.id, 'streaming');
                } else if (
                  evt.event === 'run.state' &&
                  (data.status === 'completed' || data.status === 'cancelled')
                ) {
                  getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                    ...turn,
                    text:
                      accumulated ||
                      (typeof data.text === 'string' ? data.text : turn.text),
                    streaming: false,
                  }));
                  getSideChatState().setStatus(tab.id, 'active');
                  setMergeBlockedReason(null);
                  if (tab.sourceSessionId) {
                    void queryClient.invalidateQueries({
                      queryKey: queryKeys.session(tab.sourceSessionId),
                    });
                  }
                  controller.abort();
                } else if (
                  evt.event === 'error' ||
                  (evt.event === 'run.state' && data.status === 'failed')
                ) {
                  const msg =
                    typeof data.error === 'string'
                      ? data.error
                      : typeof data.message === 'string'
                        ? data.message
                        : pick({
                            zh: '旁问执行失败',
                            en: 'Side question failed',
                          });
                  getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                    ...turn,
                    streaming: false,
                  }));
                  getSideChatState().setStatus(tab.id, 'error', {
                    errorMessage: msg,
                  });
                  controller.abort();
                }
              },
            },
            controller.signal,
          )
          .catch(() => {
            // Aborted on completion or stop
          });

        await shell.api.sendMessage(sideId, {
          segments: [{ type: 'text', text: prompt }],
          delivery_mode: 'auto',
        });

        await streamPromise;
        if (!mountedRef.current) return;
        getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
          ...turn,
          streaming: false,
        }));
        if (getSideChatState().threads[tab.id]?.status === 'streaming') {
          getSideChatState().setStatus(tab.id, 'active');
        }
        if (tab.sourceSessionId) {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(tab.sourceSessionId),
          });
        }
      } catch (err) {
        if (!mountedRef.current) return;
        if (controller.signal.aborted) {
          getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
            ...turn,
            streaming: false,
          }));
          getSideChatState().setStatus(tab.id, 'active');
          toast.message(t('fork.stopped'));
          return;
        }
        getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
          ...turn,
          streaming: false,
        }));
        getSideChatState().setStatus(tab.id, 'error', {
          errorMessage: describeError(err, locale).text,
        });
      } finally {
        if (abortRef.current === controller) {
          abortRef.current = null;
        }
      }
    },
    [
      ensureLiveSideSession,
      locale,
      pick,
      queryClient,
      shell,
      t,
      tab.id,
      tab.sourceSessionId,
    ],
  );

  const handleSendMessage = useCallback(
    (rawText: string) => {
      const trimmed = rawText.trim();
      if (!trimmed || isStreaming || isAwaitingApproval || isPromoted) return;

      const nowId = `${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`;
      setLastPrompt(trimmed);
      setMergeBlockedReason(null);
      getSideChatState().appendTurn(tab.id, {
        id: `u-${nowId}`,
        role: 'user',
        text: trimmed,
        createdAt: new Date().toISOString(),
      });

      const assistantTurnId = `a-${nowId}`;
      if (isLiveBackend) {
        getSideChatState().appendTurn(tab.id, {
          id: assistantTurnId,
          role: 'assistant',
          text: '',
          createdAt: new Date().toISOString(),
          streaming: true,
        });
        void streamLiveReply(trimmed, assistantTurnId);
        return;
      }

      const approvalCmd = detectSideChatApprovalCommand(trimmed);
      if (approvalCmd) {
        getSideChatState().appendTurn(tab.id, {
          id: assistantTurnId,
          role: 'assistant',
          text: '',
          createdAt: new Date().toISOString(),
          approval: {
            id: `local-cmd-${nowId}`,
            tool: 'bash',
            command: approvalCmd,
            summary: trimmed,
            status: 'pending',
          },
        });
        getSideChatState().setStatus(tab.id, 'awaiting_approval', {
          errorMessage: undefined,
        });
        return;
      }

      getSideChatState().appendTurn(tab.id, {
        id: assistantTurnId,
        role: 'assistant',
        text: '',
        createdAt: new Date().toISOString(),
        streaming: true,
      });
      void streamOfflineReply(trimmed, assistantTurnId);
    },
    [
      isAwaitingApproval,
      isLiveBackend,
      isPromoted,
      isStreaming,
      streamLiveReply,
      streamOfflineReply,
      tab.id,
    ],
  );

  // 主会话运行中或空闲时提交 `/btw <问题>` 后，面板挂载时自动发起首轮旁问
  // 若已绑定真实后端会话，则等 `shell` 就绪后再消费 `pendingPrompt`，绝不在连接首帧回退到离线模拟回复。
  useEffect(() => {
    if (thread.turns.length > 0) return;
    if (tab.sourceSessionId && tab.sourceSessionId !== 's-local' && !shell) {
      return;
    }
    const queuedPrompt =
      initialPrompt?.trim() ||
      getSideChatState().consumePendingPrompt(tab.id) ||
      '';
    if (!queuedPrompt || autoSentPromptRef.current === queuedPrompt) {
      return;
    }
    autoSentPromptRef.current = queuedPrompt;
    handleSendMessage(queuedPrompt);
  }, [
    handleSendMessage,
    initialPrompt,
    shell,
    tab.id,
    tab.sourceSessionId,
    thread.turns.length,
  ]);

  const handleApprovalDecision = useCallback(
    async (
      turnId: string,
      approval: SideChatApproval,
      decision: 'allowed' | 'denied',
    ) => {
      if (resolvingApprovalId) return;
      setResolvingApprovalId(approval.id);
      getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
        ...turn,
        streaming: true,
        approval: turn.approval
          ? { ...turn.approval, status: decision }
          : undefined,
      }));
      try {
        if (isLiveBackend && shell) {
          const cacheKey = `${approval.id}:${decision}`;
          let idempotencyKey = approvalIdempotencyKeysRef.current.get(cacheKey);
          if (!idempotencyKey) {
            idempotencyKey = createIdempotencyKey();
            approvalIdempotencyKeysRef.current.set(cacheKey, idempotencyKey);
          }
          let expectedArgsHash = approval.argsHash ?? null;
          let expectedRevision = approval.revision;
          if (!expectedArgsHash || expectedRevision === undefined) {
            try {
              const inboxItem = await shell.api.getInboxItem(approval.id);
              expectedArgsHash =
                expectedArgsHash ?? inboxItem.args_hash ?? null;
              expectedRevision ??= inboxItem.revision;
            } catch {
              // 若查询失败仍以已有参数尝试提交
            }
          }
          await shell.api.resolveInboxItem(
            approval.id,
            {
              kind: 'cmd',
              decision: decision === 'allowed' ? 'allow' : 'deny',
              remember_scope: 'once',
              decided_via: 'app',
              ...(expectedArgsHash
                ? { expected_args_hash: expectedArgsHash }
                : {}),
              ...(expectedRevision !== undefined
                ? { expected_revision: expectedRevision }
                : {}),
            },
            undefined,
            idempotencyKey,
          );
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
          // 若 SSE 已先一步推送终态（如极快命令执行完毕），绝不把已完成的 `active` 倒回 `streaming`。
          if (
            getSideChatState().threads[tab.id]?.status === 'awaiting_approval'
          ) {
            getSideChatState().setStatus(tab.id, 'streaming');
          }
        } else {
          void streamOfflineReply(approval.summary, turnId, decision);
        }
      } catch (err) {
        getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
          ...turn,
          streaming: false,
          approval: turn.approval
            ? { ...turn.approval, status: 'pending' }
            : undefined,
        }));
        getSideChatState().setStatus(tab.id, 'awaiting_approval');
        toast.error(describeError(err, locale).text);
      } finally {
        if (mountedRef.current) setResolvingApprovalId(null);
      }
    },
    [
      isLiveBackend,
      locale,
      queryClient,
      resolvingApprovalId,
      shell,
      streamOfflineReply,
      tab.id,
    ],
  );

  const handleStop = useCallback(() => {
    abortRef.current?.abort();
    if (isLiveBackend && shell && sideSessionIdRef.current) {
      void shell.api.stopSession(sideSessionIdRef.current).catch(() => {});
    }
  }, [isLiveBackend, shell]);

  const handleRetry = useCallback(() => {
    const retryPrompt =
      lastPrompt ||
      [...thread.turns].reverse().find((turn) => turn.role === 'user')?.text ||
      '';
    if (!retryPrompt) {
      getSideChatState().setStatus(tab.id, 'active', {
        errorMessage: undefined,
      });
      return;
    }
    const turnId = `a-retry-${Date.now().toString(36)}`;
    getSideChatState().appendTurn(tab.id, {
      id: turnId,
      role: 'assistant',
      text: '',
      createdAt: new Date().toISOString(),
      streaming: true,
    });
    if (isLiveBackend) {
      void streamLiveReply(retryPrompt, turnId);
    } else {
      void streamOfflineReply(retryPrompt, turnId);
    }
  }, [
    isLiveBackend,
    lastPrompt,
    streamLiveReply,
    streamOfflineReply,
    tab.id,
    thread.turns,
  ]);

  const handleMergeConclusion = useCallback(async () => {
    if (
      isStreaming ||
      isAwaitingApproval ||
      isMerged ||
      isPromoted ||
      merging
    ) {
      return;
    }
    setMerging(true);
    setMergeBlockedReason(null);
    try {
      if (
        isLiveBackend &&
        shell &&
        tab.sourceSessionId &&
        sideSessionIdRef.current
      ) {
        await shell.api.mergeSideChat(
          tab.sourceSessionId,
          sideSessionIdRef.current,
          { mode: 'summary' },
        );
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.session(tab.sourceSessionId),
          }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.transcript(tab.sourceSessionId),
          }),
        ]);
      }
      const receipt = getSideChatState().mergeToMain(tab.id, 'summary');
      if (receipt) {
        toast.success(t('fork.addedToChat'));
      }
    } catch (err) {
      if (isBusyConflictError(err)) {
        setMergeBlockedReason('conflict_409');
      } else {
        toast.error(describeError(err, locale).text);
      }
    } finally {
      if (mountedRef.current) setMerging(false);
    }
  }, [
    isAwaitingApproval,
    isLiveBackend,
    isMerged,
    isPromoted,
    isStreaming,
    locale,
    merging,
    queryClient,
    shell,
    t,
    tab.id,
    tab.sourceSessionId,
  ]);

  const handlePromote = useCallback(async () => {
    if (isStreaming || isAwaitingApproval || promoting) return;
    if (thread.promotedSessionId) {
      navigate(thread.promotedSessionId);
      return;
    }
    setPromoting(true);
    setMergeBlockedReason(null);
    try {
      let targetSessionId: string;
      if (isLiveBackend && shell && tab.sourceSessionId) {
        if (sideSessionIdRef.current) {
          const promoted = await shell.api.promoteSession(
            sideSessionIdRef.current,
          );
          targetSessionId = promoted.id;
        } else {
          const forked = await shell.api.forkSession(tab.sourceSessionId, {
            mode: 'standalone',
            up_to_node_id: tab.sourceNodeId ?? null,
            title: tab.title ? `${tab.title} (btw)` : null,
          });
          targetSessionId = forked.session.id;
        }
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
          queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.session(tab.sourceSessionId),
          }),
        ]);
      } else {
        targetSessionId = `sess_promoted_${Date.now().toString(36)}`;
      }
      getSideChatState().markPromoted(tab.id, targetSessionId);
      if (isLiveBackend) {
        navigate(targetSessionId);
      }
      toast.success(t('fork.promoted'));
    } catch (err) {
      if (isBusyConflictError(err)) {
        setMergeBlockedReason('conflict_409');
      } else {
        toast.error(describeError(err, locale).text);
      }
    } finally {
      if (mountedRef.current) setPromoting(false);
    }
  }, [
    isAwaitingApproval,
    isLiveBackend,
    isStreaming,
    locale,
    promoting,
    queryClient,
    shell,
    t,
    tab.id,
    tab.sourceNodeId,
    tab.sourceSessionId,
    tab.title,
    thread.promotedSessionId,
  ]);

  const paneStatus: SideQuestionStatus = isPromoted
    ? 'promoted'
    : isMerged
      ? 'merged'
      : isStreaming || isAwaitingApproval
        ? 'streaming'
        : 'ready';

  const paneMessages: SideQuestionMessage[] = useMemo(
    () =>
      thread.turns
        .filter((turn) => turn.text.trim().length > 0)
        .map((turn) => ({
          id: turn.id,
          role: turn.role,
          content: turn.text,
          timestamp: formatHHMM(turn.createdAt),
        })),
    [thread.turns],
  );

  const pendingApprovalEntry = useMemo(() => {
    for (let i = thread.turns.length - 1; i >= 0; i -= 1) {
      const turn = thread.turns[i];
      if (turn?.approval && turn.approval.status === 'pending') {
        return { turnId: turn.id, approval: turn.approval };
      }
    }
    return null;
  }, [thread.turns]);

  const inlineSlot = pendingApprovalEntry ? (
    <div
      data-testid="side-chat-approval"
      data-approval-id={pendingApprovalEntry.approval.id}
      className="rounded-lg border border-border bg-paper p-3 text-xs shadow-sm"
    >
      <div className="flex items-center gap-2 font-medium text-foreground">
        <ShieldAlert
          aria-hidden="true"
          className="size-3.5 shrink-0 text-warning"
        />
        <span>{pick({ zh: '需要确认执行命令', en: 'Approve command' })}</span>
      </div>
      <div className="mt-1.5 rounded-sm bg-paper-inset px-2.5 py-1.5 font-mono text-2xs break-all text-foreground">
        {pendingApprovalEntry.approval.command}
      </div>
      <div className="mt-2.5 flex items-center justify-end gap-1.5">
        <Button
          type="button"
          size="xs"
          variant="outline"
          disabled={resolvingApprovalId === pendingApprovalEntry.approval.id}
          onClick={() => {
            void handleApprovalDecision(
              pendingApprovalEntry.turnId,
              pendingApprovalEntry.approval,
              'denied',
            );
          }}
        >
          <X aria-hidden="true" className="size-3" />
          <span>{pick({ zh: '拒绝', en: 'Deny' })}</span>
        </Button>
        <Button
          type="button"
          size="xs"
          variant="default"
          disabled={resolvingApprovalId === pendingApprovalEntry.approval.id}
          onClick={() => {
            void handleApprovalDecision(
              pendingApprovalEntry.turnId,
              pendingApprovalEntry.approval,
              'allowed',
            );
          }}
        >
          <Check aria-hidden="true" className="size-3" />
          <span>{pick({ zh: '允许执行', en: 'Allow' })}</span>
        </Button>
      </div>
    </div>
  ) : null;

  return (
    <SideQuestionPane
      title={thread.title}
      messages={paneMessages}
      status={paneStatus}
      mergeBlockedReason={mergeBlockedReason}
      merging={merging}
      promoting={promoting}
      onMergeConclusion={() => {
        void handleMergeConclusion();
      }}
      onPromote={() => {
        void handlePromote();
      }}
      onOpenPromotedSession={
        thread.promotedSessionId
          ? () => {
              if (thread.promotedSessionId) {
                navigate(thread.promotedSessionId);
              }
            }
          : undefined
      }
      onClose={onClose}
      onSendMessage={handleSendMessage}
      onStop={isStreaming ? handleStop : undefined}
      inlineSlot={inlineSlot}
      errorMessage={
        thread.status === 'error' ? (thread.errorMessage ?? null) : null
      }
      onRetry={thread.status === 'error' ? handleRetry : undefined}
      hideCloseButton={hideCloseButton}
      className={className}
    />
  );
}
