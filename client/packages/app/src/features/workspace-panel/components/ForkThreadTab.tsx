import { useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  ArrowUpRight,
  Check,
  CornerDownLeft,
  GitFork,
  RotateCcw,
  ShieldAlert,
  X,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';
import { Streamdown } from 'streamdown';

import { pureBotName } from './items-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  queryKeys,
  useBotDetail,
  useBots,
  useSession,
  useShell,
} from '@/features/connection';
import {
  buildSideChatReply,
  detectSideChatApprovalCommand,
  getSideChatState,
  SessionComposer,
  streamTextIntoSideChat,
  useSideChatStore,
  type MergedSideChatReceipt,
  type SessionComposerProps,
  type SideChatThread,
  type SideChatTurn,
} from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import {
  createIdempotencyKey,
  isBotColorToken,
  isBotIconName,
  type RecordLine,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import type { Attachment } from '@/store/composer-drafts';
import type { PanelTab } from '@/store/workbench';

type ForkComposerSubmitMeta = Parameters<SessionComposerProps['onSubmit']>[2];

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

export interface ForkThreadTabProps {
  tab: PanelTab;
  fallbackBotId: string | null;
  /** 可选预置旁路线程态（供 Storybook 五态与单元测试确定性展示）。 */
  initialThread?: SideChatThread;
  /** 可选流式分片延迟（毫秒，默认 18ms；测试可传 0）。 */
  chunkDelayMs?: number;
  /** 回并主对话完成后的回调。 */
  onAddToChat?: (receipt: MergedSideChatReceipt) => void;
  /** 无损转正为独立会话后的回调。 */
  onPromote?: (promotedSessionId: string) => void;
}

/**
 * 真实流式 & 支持审批的 `btw` 旁路对话面板：
 * - 在线时直连 `POST /v1/sessions/{sid}/fork { mode: "btw" }` + `GET /v1/sessions/{side_id}/stream` 真流式 SSE；
 * - 右上角双出口：`Add to chat`（`POST .../side-chats/{side_id}/merge`）与 `Promote`（`POST /v1/sessions/{side_id}/promote`）；
 * - 离线/Storybook 模式自动降级为确定性本地流。
 */
export function ForkThreadTab({
  tab,
  fallbackBotId,
  initialThread,
  chunkDelayMs = 18,
  onAddToChat,
  onPromote,
}: ForkThreadTabProps) {
  const { t, locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const sourceSessionId =
    initialThread?.sourceSessionId ?? tab.sourceSessionId ?? 's-local';
  const { bots } = useBots({ include_paused: true });
  const botId =
    initialThread?.botId ?? tab.botId ?? fallbackBotId ?? bots[0]?.id ?? null;
  const botDetail = useBotDetail(botId);
  const bot =
    botDetail.data ??
    (botId ? (bots.find((b) => b.id === botId) ?? null) : null);

  const isLiveBackend = Boolean(
    shell &&
    !initialThread &&
    tab.sourceSessionId &&
    tab.sourceSessionId !== 's-local',
  );
  const { data: sourceSession } = useSession(
    isLiveBackend ? sourceSessionId : null,
  );

  const storeThread = useSideChatStore((state) => state.threads[tab.id]);
  const [merging, setMerging] = useState(false);
  const [promoting, setPromoting] = useState(false);
  const [lastPrompt, setLastPrompt] = useState('');
  const [liveSideSessionId, setLiveSideSessionId] = useState<string | null>(
    tab.sideSessionId ?? storeThread?.sideSessionId ?? null,
  );
  const sideSessionIdRef = useRef<string | null>(
    tab.sideSessionId ?? storeThread?.sideSessionId ?? null,
  );
  const hydratedSideIdRef = useRef<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const approvalIdempotencyKeysRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    mountedRef.current = true;
    sideSessionIdRef.current = tab.sideSessionId ?? sideSessionIdRef.current;
    if (tab.sideSessionId) {
      setLiveSideSessionId(tab.sideSessionId);
    }
    if (initialThread) {
      getSideChatState().upsertThread(initialThread);
    } else {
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
    }
    return () => {
      mountedRef.current = false;
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, [
    botId,
    initialThread,
    sourceSessionId,
    tab.excerpt,
    tab.id,
    tab.sideSessionId,
    tab.sourceNodeId,
    tab.sourceSeq,
    tab.title,
    t,
  ]);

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
        if (hydrated.length > 0) {
          getSideChatState().upsertThread({
            ...current,
            sideSessionId: liveSideSessionId,
            turns: hydrated,
          });
        }
      })
      .catch(() => undefined);
    return () => {
      controller.abort();
    };
  }, [isLiveBackend, liveSideSessionId, shell, storeThread, tab.id]);

  const thread: SideChatThread = useMemo(
    () =>
      storeThread ??
      initialThread ?? {
        id: tab.id,
        sourceSessionId,
        sourceSeq: tab.sourceSeq,
        sourceNodeId: tab.sourceNodeId,
        botId,
        title: tab.title || t('panel.tabFork'),
        excerpt: tab.excerpt,
        status: 'active',
        turns: [],
        updatedAt: new Date().toISOString(),
      },
    [
      botId,
      initialThread,
      sourceSessionId,
      storeThread,
      tab.excerpt,
      tab.id,
      tab.sourceNodeId,
      tab.sourceSeq,
      tab.title,
      t,
    ],
  );

  const isStreaming = thread.status === 'streaming';
  const isAwaitingApproval = thread.status === 'awaiting_approval';
  const isMerged = thread.status === 'merged';
  const isPromoted = thread.status === 'promoted';
  const isError = thread.status === 'error';
  const hasCompletedTurns = thread.turns.some(
    (turn) => !turn.streaming && turn.text.trim().length > 0,
  );

  const ensureLiveSideSession = async (
    meta?: ForkComposerSubmitMeta,
  ): Promise<string | null> => {
    if (!shell || !tab.sourceSessionId) return null;
    if (sideSessionIdRef.current) return sideSessionIdRef.current;
    const forked = await shell.api.forkSession(tab.sourceSessionId, {
      mode: 'btw',
      up_to_node_id: tab.sourceNodeId ?? null,
      title: tab.title ? `${tab.title} (btw)` : null,
    });
    const sideId = forked.session.id;
    hydratedSideIdRef.current = sideId;
    sideSessionIdRef.current = sideId;
    setLiveSideSessionId(sideId);
    const currentStatus =
      getSideChatState().threads[thread.id]?.status ?? 'active';
    getSideChatState().setStatus(thread.id, currentStatus, {
      sideSessionId: sideId,
    });

    const patchBody: Parameters<typeof shell.patchSession>[1] = {};
    let shouldPatch = false;
    if (meta?.modelOverride) {
      patchBody.model_override = meta.modelOverride.model;
      patchBody.effort_override = meta.modelOverride.effort;
      patchBody.fast_override = meta.modelOverride.fast;
      shouldPatch = true;
    }
    if (
      meta?.permissionMode &&
      meta.permissionMode !== sourceSession?.effective_config.permission_mode
    ) {
      patchBody.permission_mode_override = meta.permissionMode;
      shouldPatch = true;
    }
    if (
      meta?.projectId !== undefined &&
      meta.projectId !== (sourceSession?.project_id ?? null)
    ) {
      patchBody.project_id = meta.projectId;
      shouldPatch = true;
    }
    if (
      meta?.worktreeId !== undefined &&
      meta.worktreeId !== (sourceSession?.worktree_id ?? null)
    ) {
      patchBody.worktree_id = meta.worktreeId;
      shouldPatch = true;
    }
    if (shouldPatch) {
      await shell.patchSession(sideId, patchBody).catch(() => undefined);
    }

    await queryClient.invalidateQueries({
      queryKey: queryKeys.session(tab.sourceSessionId),
    });
    return sideId;
  };

  const streamOfflineReply = async (
    prompt: string,
    turnId: string,
    approvalOutcome?: 'allowed' | 'denied',
  ) => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    getSideChatState().setStatus(thread.id, 'streaming', {
      errorMessage: undefined,
    });
    const fullText = buildSideChatReply(
      prompt,
      thread.title,
      locale,
      approvalOutcome,
    );
    const finished = await streamTextIntoSideChat({
      sideChatId: thread.id,
      turnId,
      fullText,
      signal: controller.signal,
      chunkDelayMs,
    });
    if (!mountedRef.current) return;
    if (abortRef.current === controller) {
      abortRef.current = null;
    }
    getSideChatState().setStatus(thread.id, 'active');
    if (!finished) {
      toast.message(t('fork.stopped'));
    }
  };

  const streamLiveReply = async (
    prompt: string,
    turnId: string,
    attachments: readonly Attachment[] = [],
    meta?: ForkComposerSubmitMeta,
  ) => {
    if (!shell) return;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    getSideChatState().setStatus(thread.id, 'streaming', {
      errorMessage: undefined,
    });
    try {
      const sideId = await ensureLiveSideSession(meta);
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
                  getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
                    ...turn,
                    text: accumulated,
                    streaming: true,
                  }));
                }
              } else if (evt.event === 'approval.requested') {
                const approvalId =
                  typeof data.inbox_item_id === 'string'
                    ? data.inbox_item_id
                    : `apr-${Date.now()}`;
                const command =
                  typeof data.command === 'string'
                    ? data.command
                    : typeof data.summary === 'string'
                      ? data.summary
                      : 'tool';
                getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
                  ...turn,
                  streaming: false,
                  approval: {
                    id: approvalId,
                    tool: typeof data.tool === 'string' ? data.tool : 'bash',
                    command,
                    summary:
                      typeof data.summary === 'string' ? data.summary : prompt,
                    status: 'pending',
                    argsHash:
                      typeof data.args_hash === 'string'
                        ? data.args_hash
                        : null,
                    revision:
                      typeof data.revision === 'number'
                        ? data.revision
                        : undefined,
                  },
                }));
                getSideChatState().setStatus(thread.id, 'awaiting_approval');
              } else if (
                evt.event === 'run.state' &&
                (data.status === 'completed' || data.status === 'cancelled')
              ) {
                getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
                  ...turn,
                  text:
                    accumulated ||
                    (typeof data.text === 'string' ? data.text : turn.text),
                  streaming: false,
                }));
                getSideChatState().setStatus(thread.id, 'active');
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
                      : 'Side chat failed';
                getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
                  ...turn,
                  streaming: false,
                }));
                getSideChatState().setStatus(thread.id, 'error', {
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

      if (
        attachments.length > 0 ||
        (meta?.codeCommentIds && meta.codeCommentIds.length > 0)
      ) {
        await shell.send(sideId, prompt, attachments, {
          deliveryMode: 'auto',
          segments: meta?.apiSegments,
          codeCommentIds: meta?.codeCommentIds,
        });
      } else {
        await shell.api.sendMessage(sideId, {
          segments:
            meta?.apiSegments && meta.apiSegments.length > 0
              ? meta.apiSegments
              : [{ type: 'text', text: prompt }],
          delivery_mode: 'auto',
        });
      }

      await streamPromise;
      if (!mountedRef.current) return;
      getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
        ...turn,
        streaming: false,
      }));
      if (getSideChatState().threads[thread.id]?.status === 'streaming') {
        getSideChatState().setStatus(thread.id, 'active');
      }
    } catch (err) {
      if (!mountedRef.current) return;
      if (controller.signal.aborted) {
        getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
          ...turn,
          streaming: false,
        }));
        getSideChatState().setStatus(thread.id, 'active');
        toast.message(t('fork.stopped'));
        return;
      }
      getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
        ...turn,
        streaming: false,
      }));
      getSideChatState().setStatus(thread.id, 'error', {
        errorMessage: describeError(err).text,
      });
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
    }
  };

  const handleSend = (
    overrideText: string,
    attachments: readonly Attachment[] = [],
    meta?: ForkComposerSubmitMeta,
  ) => {
    const trimmed = overrideText.trim();
    const hasPayload =
      trimmed.length > 0 ||
      attachments.length > 0 ||
      Boolean(meta?.codeCommentIds && meta.codeCommentIds.length > 0);
    if (!hasPayload || isStreaming || isAwaitingApproval || isMerged) return;

    const displayUserText =
      trimmed ||
      (attachments.length > 0
        ? attachments.map((att) => att.name).join(', ')
        : pick({ zh: '代码批注', en: 'Code comments' }));
    const nowId = `${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`;
    const userTurn: SideChatTurn = {
      id: `u-${nowId}`,
      role: 'user',
      text: displayUserText,
      createdAt: new Date().toISOString(),
    };
    setLastPrompt(displayUserText);
    getSideChatState().appendTurn(thread.id, userTurn);

    const assistantTurnId = `a-${nowId}`;
    if (isLiveBackend) {
      getSideChatState().appendTurn(thread.id, {
        id: assistantTurnId,
        role: 'assistant',
        text: '',
        createdAt: new Date().toISOString(),
        streaming: true,
      });
      void streamLiveReply(trimmed, assistantTurnId, attachments, meta);
      return;
    }

    const approvalCmd = detectSideChatApprovalCommand(trimmed);
    if (approvalCmd) {
      getSideChatState().appendTurn(thread.id, {
        id: assistantTurnId,
        role: 'assistant',
        text: '',
        createdAt: new Date().toISOString(),
        approval: {
          id: `apr-${nowId}`,
          tool: 'bash',
          command: approvalCmd,
          summary: trimmed,
          status: 'pending',
        },
      });
      getSideChatState().setStatus(thread.id, 'awaiting_approval', {
        errorMessage: undefined,
      });
      return;
    }

    getSideChatState().appendTurn(thread.id, {
      id: assistantTurnId,
      role: 'assistant',
      text: '',
      createdAt: new Date().toISOString(),
      streaming: true,
    });
    void streamOfflineReply(trimmed, assistantTurnId);
  };

  const handleApprovalDecision = async (
    turnId: string,
    approvalId: string,
    prompt: string,
    decision: 'allowed' | 'denied',
    approvalMeta?: { argsHash?: string | null; revision?: number },
  ) => {
    getSideChatState().updateTurn(thread.id, turnId, (turn) => ({
      ...turn,
      streaming: true,
      approval: turn.approval
        ? { ...turn.approval, status: decision }
        : undefined,
    }));
    if (isLiveBackend && shell) {
      const cacheKey = `${approvalId}:${decision}`;
      let idempotencyKey = approvalIdempotencyKeysRef.current.get(cacheKey);
      if (!idempotencyKey) {
        idempotencyKey = createIdempotencyKey();
        approvalIdempotencyKeysRef.current.set(cacheKey, idempotencyKey);
      }
      try {
        let expectedArgsHash = approvalMeta?.argsHash ?? null;
        let expectedRevision = approvalMeta?.revision;
        if (!expectedArgsHash) {
          try {
            const inboxItem = await shell.api.getInboxItem(approvalId);
            expectedArgsHash = inboxItem.args_hash ?? null;
            expectedRevision ??= inboxItem.revision;
          } catch {
            // Keep proceeding if the inbox item lookup is unavailable.
          }
        }
        await shell.api.resolveInboxItem(
          approvalId,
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
        getSideChatState().setStatus(thread.id, 'active');
      } catch (err) {
        toast.error(describeError(err).text);
      }
      return;
    }
    void streamOfflineReply(prompt, turnId, decision);
  };

  const handleStop = () => {
    abortRef.current?.abort();
    if (isLiveBackend && shell && sideSessionIdRef.current) {
      void shell.api.stopSession(sideSessionIdRef.current).catch(() => {});
    }
  };

  const handleRetry = () => {
    const retryPrompt =
      lastPrompt ||
      [...thread.turns].reverse().find((turn) => turn.role === 'user')?.text ||
      '';
    if (!retryPrompt) {
      getSideChatState().setStatus(thread.id, 'active', {
        errorMessage: undefined,
      });
      return;
    }
    const turnId = `a-retry-${Date.now().toString(36)}`;
    getSideChatState().appendTurn(thread.id, {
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
  };

  const handleAddToChat = async () => {
    if (!hasCompletedTurns || isStreaming || isAwaitingApproval || merging) {
      return;
    }
    setMerging(true);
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
      const receipt = getSideChatState().mergeToMain(thread.id, 'summary');
      if (receipt) {
        onAddToChat?.(receipt);
        toast.success(t('fork.addedToChat'));
      }
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      if (mountedRef.current) setMerging(false);
    }
  };

  const handlePromote = async () => {
    if (isStreaming || isAwaitingApproval || promoting) return;
    if (thread.promotedSessionId) {
      navigate(thread.promotedSessionId);
      return;
    }
    setPromoting(true);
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
        ]);
      } else {
        targetSessionId = `sess_promoted_${Date.now().toString(36)}`;
      }
      getSideChatState().markPromoted(thread.id, targetSessionId);
      onPromote?.(targetSessionId);
      if (isLiveBackend) {
        navigate(targetSessionId);
      }
      toast.success(t('fork.promoted'));
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      if (mountedRef.current) setPromoting(false);
    }
  };

  const botNameLabel = bot ? pureBotName(bot.name) : t('panel.tabFork');

  return (
    <div
      data-testid="fork-thread-tab"
      data-side-chat-status={thread.status}
      className="flex h-full min-h-0 flex-col bg-background"
    >
      {/* Header strip with TWO top-right exits: Add to chat + Promote */}
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border px-3.5 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-border bg-secondary px-2 py-0.5 text-2xs font-medium text-foreground">
            <GitFork aria-hidden className="size-3 text-muted-foreground" />
            btw
          </span>
          <span className="min-w-0 truncate text-xs text-muted-foreground">
            {t('fork.from')}{' '}
            <span className="font-medium text-foreground">
              {thread.title || t('panel.tabFork')}
            </span>
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={
              !hasCompletedTurns ||
              isStreaming ||
              isAwaitingApproval ||
              merging ||
              isMerged
            }
            onClick={() => {
              void handleAddToChat();
            }}
            className="h-6 gap-1 px-2 text-2xs"
          >
            <CornerDownLeft aria-hidden className="size-3" />
            <span>
              {merging ? t('fork.addingToChat') : t('fork.addToChat')}
            </span>
          </Button>

          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={isStreaming || isAwaitingApproval || promoting}
            onClick={() => {
              void handlePromote();
            }}
            className="h-6 gap-1 px-2 text-2xs text-muted-foreground hover:text-foreground"
          >
            <span>
              {promoting
                ? t('fork.promoting')
                : isPromoted
                  ? t('fork.openPromoted')
                  : t('fork.promote')}
            </span>
            <ArrowUpRight aria-hidden className="size-3" />
          </Button>
        </div>
      </div>

      {/* Status notice after merge or promotion */}
      {(isMerged || isPromoted) && (
        <div className="flex shrink-0 items-center gap-2 border-b border-border bg-secondary/45 px-3.5 py-1.5 text-2xs text-muted-foreground">
          <Check aria-hidden className="size-3 shrink-0 text-success" />
          <span className="truncate">
            {isMerged ? t('fork.mergedNotice') : t('fork.promotedNotice')}
          </span>
        </div>
      )}

      {/* Scrollable body */}
      <div
        role="log"
        tabIndex={0}
        aria-label={t('panel.tabFork')}
        className="min-h-0 flex-1 space-y-3 overflow-y-auto px-3.5 py-3 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring"
      >
        {thread.excerpt && (
          <div className="rounded-lg border border-border bg-card/70 px-3 py-2.5 text-xs text-muted-foreground">
            <div className="mb-1 flex items-center gap-1.5 text-2xs font-medium text-foreground">
              {bot && (
                <BotAvatar
                  botId={bot.id}
                  icon={isBotIconName(bot.icon) ? bot.icon : undefined}
                  color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
                  avatar={bot.avatar_ref ?? undefined}
                  name={bot.name}
                  size="xs"
                />
              )}
              <span>{botNameLabel}</span>
            </div>
            <p className="line-clamp-4 leading-relaxed break-words whitespace-pre-wrap">
              {thread.excerpt}
            </p>
          </div>
        )}

        {thread.turns.length === 0 ? (
          <div className="rounded-lg border border-dashed border-border px-3 py-5 text-center text-xs leading-relaxed text-muted-foreground">
            {t('fork.emptyHint')}
          </div>
        ) : (
          thread.turns.map((turn, index) => {
            if (turn.role === 'user') {
              return (
                <div key={turn.id} className="flex justify-end">
                  <div className="max-w-[85%] rounded-xl border border-border bg-secondary/70 px-3 py-2 text-xs leading-relaxed break-words whitespace-pre-wrap text-foreground">
                    {turn.text}
                  </div>
                </div>
              );
            }
            const precedingUserText =
              thread.turns[index - 1]?.role === 'user'
                ? (thread.turns[index - 1]?.text ?? '')
                : '';

            return (
              <div
                key={turn.id}
                className="flex flex-col gap-1.5 text-xs leading-relaxed text-foreground"
              >
                <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                  {bot && (
                    <BotAvatar
                      botId={bot.id}
                      icon={isBotIconName(bot.icon) ? bot.icon : undefined}
                      color={isBotColorToken(bot.color) ? bot.color : 'indigo'}
                      avatar={bot.avatar_ref ?? undefined}
                      name={bot.name}
                      size="xs"
                    />
                  )}
                  <span className="font-sans font-medium">
                    {bot ? pureBotName(bot.name) : t('fork.assistantFallback')}
                  </span>
                  {turn.streaming && (
                    <span className="inline-flex items-center gap-1">
                      <Breathing label={t('fork.streaming')} />
                      <span>{t('fork.streaming')}</span>
                    </span>
                  )}
                </div>

                {turn.approval && (
                  <div
                    role="region"
                    aria-label={t('fork.approvalTitle')}
                    data-testid="side-chat-approval"
                    className="rounded-lg border border-border bg-card px-3 py-2.5 text-xs"
                  >
                    <div className="flex items-center gap-1.5 font-medium text-foreground">
                      <ShieldAlert
                        aria-hidden
                        className="size-3.5 shrink-0 text-warning"
                      />
                      <span>{t('fork.approvalTitle')}</span>
                    </div>
                    <div className="mt-1.5 rounded-md bg-muted px-2 py-1 font-mono text-2xs break-all text-foreground">
                      $ {turn.approval.command}
                    </div>
                    {turn.approval.status === 'pending' ? (
                      <div className="mt-2 flex items-center gap-1.5">
                        <Button
                          type="button"
                          size="xs"
                          variant="default"
                          onClick={() => {
                            void handleApprovalDecision(
                              turn.id,
                              turn.approval?.id ?? '',
                              precedingUserText,
                              'allowed',
                              {
                                argsHash: turn.approval?.argsHash,
                                revision: turn.approval?.revision,
                              },
                            );
                          }}
                          className="h-6 gap-1 px-2 text-2xs"
                        >
                          <Check aria-hidden className="size-3" />
                          <span>{t('fork.approvalAllow')}</span>
                        </Button>
                        <Button
                          type="button"
                          size="xs"
                          variant="outline"
                          onClick={() => {
                            void handleApprovalDecision(
                              turn.id,
                              turn.approval?.id ?? '',
                              precedingUserText,
                              'denied',
                              {
                                argsHash: turn.approval?.argsHash,
                                revision: turn.approval?.revision,
                              },
                            );
                          }}
                          className="h-6 gap-1 px-2 text-2xs"
                        >
                          <X aria-hidden className="size-3" />
                          <span>{t('fork.approvalDeny')}</span>
                        </Button>
                      </div>
                    ) : (
                      <div className="mt-1.5 text-2xs text-muted-foreground">
                        {turn.approval.status === 'allowed'
                          ? t('fork.approvalAllowed')
                          : t('fork.approvalDenied')}
                      </div>
                    )}
                  </div>
                )}

                {turn.text && (
                  <div
                    aria-busy={turn.streaming ? 'true' : undefined}
                    className="prose-sm text-xs break-words text-foreground [&_p]:my-1 [&_ul]:my-1 [&_ul]:list-disc [&_ul]:pl-4"
                  >
                    <Streamdown>{turn.text}</Streamdown>
                  </div>
                )}
              </div>
            );
          })
        )}

        {isError && (
          <div
            role="alert"
            className="flex items-start justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          >
            <div className="flex min-w-0 items-start gap-2">
              <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
              <div className="min-w-0">
                <div className="font-medium">{t('fork.errorTitle')}</div>
                {thread.errorMessage && (
                  <div className="mt-0.5 text-2xs break-words">
                    {thread.errorMessage}
                  </div>
                )}
              </div>
            </div>
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={handleRetry}
              className="h-6 shrink-0 gap-1 px-2 text-2xs"
            >
              <RotateCcw aria-hidden className="size-3" />
              <span>{t('fork.retryTurn')}</span>
            </Button>
          </div>
        )}
      </div>

      {/* 统一复用主会话完整 Composer：首条消息物化前绝不透传主会话 ID，防止修改模型/权限/工作树时串写主会话 */}
      <div className="shrink-0 border-t border-border">
        <SessionComposer
          sessionId={liveSideSessionId}
          botId={botId}
          defaultProjectId={sourceSession?.project_id ?? null}
          defaultWorktreeId={sourceSession?.worktree_id ?? null}
          draftKeyOverride={`fork:${tab.id}`}
          history={thread.turns
            .filter((turn) => turn.role === 'user')
            .map((turn) => turn.text)}
          running={isStreaming}
          disabled={isMerged || isAwaitingApproval}
          flush
          isSplitPane
          placeholder={
            isMerged ? t('fork.mergedNotice') : t('fork.placeholder')
          }
          onStop={handleStop}
          onSubmit={(text, attachments, meta) => {
            handleSend(text, attachments, meta);
          }}
        />
      </div>
    </div>
  );
}
