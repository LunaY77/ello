/**
 * 生产接线版 `/btw` 旁问面板（`LiveSideQuestionPane`）：
 * - 在线时完整对接 `POST /v1/sessions/{sid}/fork`（`mode: 'btw'`）、`GET /v1/sessions/{side_id}/stream`、
 *   `PATCH /v1/sessions/{side_id}`（独立模型/思考档位切换）、
 *   `POST /v1/sessions/{sid}/side-chats/{side_id}/merge` 与 `POST /v1/sessions/{side_id}/promote`；
 * - 首轮 `/btw <question>` 启动状态机与在途句柄托管在 `side-chat-store`，严格免疫 React StrictMode 双挂载竞态，
 *   不会因模拟卸载中止 `fork -> attachStream -> sendMessage` 建链流程；
 * - 命令授权事件严格消费后端 `approval.requested` 携带的真实 `inbox_item_id` / `args_hash` / `revision`，
 *   并立即 invalidate `['inbox']`，绝不伪造 `apr-*` 假 ID；
 * - 当后端返回 `409` / `SESSION_BUSY` 时切换为自然中文/英文温和阻断提示，绝不暴露原始错误码。
 */

import { useQueryClient } from '@tanstack/react-query';
import { Check, RefreshCw, ShieldAlert, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  SideQuestionPane,
  type SideQuestionPaneMessage,
} from './SideQuestionPane';
import type {
  SideQuestionMergeBlockReason,
  SideQuestionStatus,
} from './split-workbench-types';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Textarea } from '@/components/ui/textarea';
import {
  queryKeys,
  useBots,
  useHarnesses,
  useSession,
  useShell,
} from '@/features/connection';
import {
  abortActiveSideChatFlight,
  bindSideChatHostSignal,
  buildSideChatReply,
  clearActiveSideChatFlight,
  detectSideChatApprovalCommand,
  getActiveSideChatFlight,
  getSideChatState,
  isSideChatMounted,
  ModelPickerPopover,
  promoteSideChatFlightToStreaming,
  registerSideChatMount,
  setActiveSideChatFlight,
  streamTextIntoSideChat,
  useSideChatStore,
  type ModelSelection,
  type SideChatApproval,
  type SideChatModelOverride,
  type SideChatThread,
  type SideChatTurn,
} from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import {
  ApiError,
  createIdempotencyKey,
  type HarnessId,
  type ReasoningEffort,
  type RecordLine,
  type Session,
} from '@/lib/api';
import {
  buildHarnessCapabilityCatalog,
  defaultEffortForModel,
  resolveModelCapability,
} from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import type { PanelTab } from '@/store/workbench';
import { cn } from '@/utils/cn';

const BTW_BRANCH_BOUNDARY_CODE = 'btw.branch_boundary';

/**
 * 从后端拉取的旁问记录中提取对话轮次：
 * 若记录内包含 `btw.branch_boundary` 分支边界通知，仅提取边界之后的旁问专属问答，
 * 避免复开旁问时把复制自父会话的全部主线记录重复灌入右侧面板。
 */
function extractTurnsFromRecords(
  records: readonly RecordLine[],
): SideChatTurn[] {
  let startIdx = 0;
  for (let i = records.length - 1; i >= 0; i -= 1) {
    const rec = records[i];
    if (
      rec?.kind === 'system.notice' &&
      typeof rec.data.code === 'string' &&
      rec.data.code === BTW_BRANCH_BOUNDARY_CODE
    ) {
      startIdx = i + 1;
      break;
    }
  }

  const turns: SideChatTurn[] = [];
  for (let i = startIdx; i < records.length; i += 1) {
    const line = records[i];
    if (!line || line.kind !== 'item') continue;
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

type SideChatMergeMode = 'summary' | 'verbatim_tail';
type SideChatDistillSource = 'llm' | 'heuristic' | 'verbatim';

function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError';
}

function buildLocalSideChatDraft(
  turns: readonly SideChatTurn[],
  mode: SideChatMergeMode,
): string {
  const nonEmpty = turns
    .map((turn) => ({ role: turn.role, text: turn.text.trim() }))
    .filter((turn) => turn.text.length > 0);
  if (nonEmpty.length === 0) return '';
  if (mode === 'verbatim_tail') {
    return nonEmpty
      .map((turn) => `- **${turn.role}**: ${turn.text}`)
      .join('\n');
  }
  const users = nonEmpty.filter((turn) => turn.role === 'user');
  const assistants = nonEmpty.filter((turn) => turn.role === 'assistant');
  const lines: string[] = [];
  if (users[0]) {
    lines.push(`- ${users[0].text.slice(0, 320)}`);
  }
  if (assistants.length > 1) {
    for (const mid of assistants.slice(0, -1).slice(-2)) {
      lines.push(`- ${mid.text.slice(0, 280)}`);
    }
  }
  const lastAssistant = assistants[assistants.length - 1];
  if (lastAssistant) {
    lines.push(`- ${lastAssistant.text.slice(0, 800)}`);
  }
  return lines.join('\n');
}

function normalizeDistillSource(raw: string): SideChatDistillSource {
  if (raw === 'llm' || raw === 'verbatim') return raw;
  return 'heuristic';
}

function formatHHMM(iso: string): string | undefined {
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return undefined;
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function normalizeHarnessId(raw: string | null | undefined): HarnessId {
  switch (raw) {
    case 'claude':
    case 'codex':
    case 'agy':
    case 'native':
      return raw;
    default:
      return 'native';
  }
}

function normalizeEffort(raw: string | null | undefined): ReasoningEffort {
  switch (raw) {
    case 'none':
    case 'minimal':
    case 'low':
    case 'medium':
    case 'high':
    case 'xhigh':
    case 'max':
    case 'ultra':
      return raw;
    default:
      return 'medium';
  }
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
 * 生产接线版 `/btw` 旁问面板：复用纯展示组件 `SideQuestionPane`，完整打通后端 fork/stream/model-patch/approval/merge/promote。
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
  const { harnesses } = useHarnesses();
  const { bots } = useBots();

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
  const [mergeModalOpen, setMergeModalOpen] = useState(false);
  const [mergeMode, setMergeMode] = useState<SideChatMergeMode>('summary');
  const [previewLoading, setPreviewLoading] = useState(false);
  const [draftConclusion, setDraftConclusion] = useState('');
  const [distilledBy, setDistilledBy] = useState<SideChatDistillSource | null>(
    null,
  );
  const [distillModel, setDistillModel] = useState<string | null>(null);
  const [turnsAnalyzed, setTurnsAnalyzed] = useState<number | null>(null);
  const [previewFallbackNotice, setPreviewFallbackNotice] = useState(false);
  const [resolvingApprovalId, setResolvingApprovalId] = useState<string | null>(
    null,
  );
  const [mergeBlockedReason, setMergeBlockedReason] =
    useState<SideQuestionMergeBlockReason | null>(null);

  useNativeBrowserOcclusion(mergeModalOpen);
  const [lastPrompt, setLastPrompt] = useState('');
  const [effortByModel, setEffortByModel] = useState<
    Record<string, ReasoningEffort>
  >({});
  const [localModelOverride, setLocalModelOverride] =
    useState<SideChatModelOverride | null>(
      () => storeThread?.modelOverride ?? null,
    );

  const liveSideSessionId =
    tab.sideSessionId ?? storeThread?.sideSessionId ?? null;
  const { data: liveSideSession } = useSession(
    isLiveBackend && liveSideSessionId ? liveSideSessionId : null,
  );

  const sideSessionIdRef = useRef<string | null>(liveSideSessionId);
  sideSessionIdRef.current = liveSideSessionId;
  const sourceSessionRef = useRef(sourceSession);
  sourceSessionRef.current = sourceSession;
  const localModelOverrideRef = useRef<SideChatModelOverride | null>(
    localModelOverride ?? storeThread?.modelOverride ?? null,
  );
  localModelOverrideRef.current =
    localModelOverride ?? storeThread?.modelOverride ?? null;
  const effortByModelRef = useRef(effortByModel);
  effortByModelRef.current = effortByModel;
  const modelPatchSeqRef = useRef(0);
  const modelRollbackSnapshotRef = useRef<{
    local: SideChatModelOverride | null;
    store: SideChatModelOverride | undefined;
    effortByModel: Record<string, ReasoningEffort>;
  } | null>(null);

  const hydratedSideIdRef = useRef<string | null>(null);
  const attachedRunSideIdRef = useRef<string | null>(null);
  const completedLocallySideIdRef = useRef<string | null>(null);
  const mountedRef = useRef(true);
  const exitActionLockRef = useRef<'merge' | 'promote' | null>(null);
  const approvalIdempotencyKeysRef = useRef<Map<string, string>>(new Map());
  const previewAbortRef = useRef<AbortController | null>(null);
  const previewReqSeqRef = useRef(0);
  const [recordsHydrated, setRecordsHydrated] = useState(!liveSideSessionId);

  const isMounted = useCallback(() => mountedRef.current, []);

  // 注册模块级挂载计数与宿主连接信号：StrictMode 模拟卸载后立刻重挂不中断正在进行的
  // fork -> stream -> sendMessage 建链；切主机或停机时立即中止在途 SSE 并清理缓存。
  useEffect(() => {
    mountedRef.current = true;
    if (shell) {
      bindSideChatHostSignal(shell.signal);
    }
    const unregisterMount = registerSideChatMount(tab.id);
    return () => {
      mountedRef.current = false;
      attachedRunSideIdRef.current = null;
      modelPatchSeqRef.current += 1;
      modelRollbackSnapshotRef.current = null;
      previewAbortRef.current?.abort();
      previewAbortRef.current = null;
      unregisterMount();
    };
  }, [shell, tab.id]);

  // 仅同步旁问线程元数据与后端会话 ID，不触发任何流中止
  useEffect(() => {
    if (tab.sideSessionId) {
      sideSessionIdRef.current = tab.sideSessionId;
    }
    getSideChatState().ensureThread({
      id: tab.id,
      sourceSessionId,
      sourceSeq: tab.sourceSeq,
      sourceNodeId: tab.sourceNodeId,
      originSnippet: tab.excerpt,
      sideSessionId: tab.sideSessionId,
      botId,
      title: tab.title || t('panel.tabFork'),
      excerpt: tab.excerpt,
      ...(initialPrompt?.trim() ? { pendingPrompt: initialPrompt.trim() } : {}),
    });
  }, [
    botId,
    initialPrompt,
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
    if (!isLiveBackend || !shell || !liveSideSessionId) {
      setRecordsHydrated(true);
      return;
    }
    const existingThread = getSideChatState().threads[tab.id];
    const activeFlight = getActiveSideChatFlight(tab.id);
    if (
      activeFlight ||
      hydratedSideIdRef.current === liveSideSessionId ||
      (existingThread && existingThread.turns.length > 0)
    ) {
      setRecordsHydrated(true);
      return;
    }
    hydratedSideIdRef.current = liveSideSessionId;
    setRecordsHydrated(false);
    const controller = new AbortController();
    void shell.api
      .records(liveSideSessionId, { limit: 200 }, controller.signal)
      .then((res) => {
        if (!mountedRef.current || controller.signal.aborted) return;
        const current = getSideChatState().threads[tab.id];
        if (!current || current.turns.length > 0) return;
        const hydrated = extractTurnsFromRecords(res.records);
        const serverSummary = sourceSessionRef.current?.side_chats.find(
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
          originSnippet: serverSummary?.origin_snippet ?? current.originSnippet,
          status: nextStatus,
          ...(hydrated.length > 0 ? { turns: hydrated } : {}),
        });
      })
      .catch(() => undefined)
      .finally(() => {
        if (mountedRef.current && !controller.signal.aborted) {
          setRecordsHydrated(true);
        }
      });
    return () => {
      controller.abort();
      if (hydratedSideIdRef.current === liveSideSessionId) {
        const current = getSideChatState().threads[tab.id];
        if (!current || current.turns.length === 0) {
          hydratedSideIdRef.current = null;
        }
      }
    };
  }, [isLiveBackend, liveSideSessionId, shell, tab.id]);

  const thread: SideChatThread = useMemo(
    () =>
      storeThread ?? {
        id: tab.id,
        sourceSessionId,
        sourceSeq: tab.sourceSeq,
        sourceNodeId: tab.sourceNodeId,
        originSnippet: tab.excerpt,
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

  // 解析旁问专属引擎与模型能力目录（完全独立于主会话，不影响父会话配置）。
  const harnessCatalog = useMemo(
    () => buildHarnessCapabilityCatalog(harnesses),
    [harnesses],
  );
  const resolvedBot = useMemo(
    () =>
      bots.find(
        (b) =>
          b.id ===
          (liveSideSession?.bot_id ?? sourceSession?.bot_id ?? botId ?? ''),
      ) ?? null,
    [botId, bots, liveSideSession?.bot_id, sourceSession?.bot_id],
  );
  const activeEngine: HarnessId = normalizeHarnessId(
    liveSideSession?.harness_id ??
      sourceSession?.harness_id ??
      resolvedBot?.default_harness_id,
  );
  const engineModels = harnessCatalog[activeEngine].models;
  const fallbackModelId =
    engineModels.find((item) => item.available)?.id ??
    engineModels[0]?.id ??
    '';

  const effectiveOverride = localModelOverride ?? thread.modelOverride ?? null;
  const activeModel =
    effectiveOverride?.model ??
    liveSideSession?.overrides.model ??
    liveSideSession?.effective_config.model ??
    sourceSession?.overrides.model ??
    sourceSession?.effective_config.model ??
    resolvedBot?.default_model ??
    fallbackModelId;
  const activeModelCap = useMemo(
    () => resolveModelCapability(harnessCatalog, activeEngine, activeModel),
    [activeEngine, activeModel, harnessCatalog],
  );
  const activeEffort: ReasoningEffort =
    effectiveOverride?.effort ??
    normalizeEffort(
      liveSideSession?.overrides.effort ??
        liveSideSession?.effective_config.effort ??
        sourceSession?.overrides.effort ??
        sourceSession?.effective_config.effort ??
        resolvedBot?.default_effort ??
        (activeModelCap ? defaultEffortForModel(activeModelCap) : 'medium'),
    );
  const activeFast: boolean =
    effectiveOverride?.fast ??
    liveSideSession?.overrides.fast ??
    liveSideSession?.effective_config.fast ??
    sourceSession?.overrides.fast ??
    sourceSession?.effective_config.fast ??
    resolvedBot?.default_fast ??
    false;

  const handleModelChange = useCallback(
    (next: ModelSelection) => {
      const targetSideId = sideSessionIdRef.current;
      const isLivePatch = Boolean(isLiveBackend && shell && targetSideId);
      if (isLivePatch && modelRollbackSnapshotRef.current === null) {
        modelRollbackSnapshotRef.current = {
          local: localModelOverrideRef.current,
          store: getSideChatState().threads[tab.id]?.modelOverride,
          effortByModel: { ...effortByModelRef.current },
        };
      }

      const prevCap = resolveModelCapability(
        harnessCatalog,
        activeEngine,
        activeModel,
      );
      const nextCap = resolveModelCapability(
        harnessCatalog,
        next.engine ?? activeEngine,
        next.model,
      );
      setEffortByModel((prev) => {
        const updated: Record<string, ReasoningEffort> = { ...prev };
        if (prevCap && prevCap.id !== nextCap?.id) {
          updated[prevCap.id] = activeEffort;
          updated[activeModel] = activeEffort;
        }
        if (nextCap) {
          updated[nextCap.id] = next.effort;
        }
        updated[next.model] = next.effort;
        effortByModelRef.current = updated;
        return updated;
      });
      const override: SideChatModelOverride = {
        model: next.model,
        effort: next.effort,
        fast: next.fast,
      };
      localModelOverrideRef.current = override;
      setLocalModelOverride(override);
      getSideChatState().setModelOverride(tab.id, override);

      if (!isLiveBackend || !shell || !targetSideId) return;

      const reqSeq = ++modelPatchSeqRef.current;
      const patchBody = {
        model_override: next.model,
        effort_override: next.effort,
        fast_override: next.fast,
      };

      void (async () => {
        try {
          let updated: Session;
          try {
            updated = await shell.patchSession(targetSideId, patchBody);
          } catch (err) {
            if (
              err instanceof ApiError &&
              err.conflict &&
              !shell.signal.aborted &&
              reqSeq === modelPatchSeqRef.current
            ) {
              // 409 REVISION_CONFLICT：刷新服务端最新会话版本并安全重试一次。
              const fresh = await shell.api.getSession(
                targetSideId,
                shell.signal,
              );
              queryClient.setQueryData(queryKeys.session(targetSideId), fresh);
              updated = await shell.patchSession(targetSideId, {
                ...patchBody,
                expected_revision: fresh.revision,
              });
            } else {
              throw err;
            }
          }
          if (reqSeq !== modelPatchSeqRef.current) return;
          modelRollbackSnapshotRef.current = null;
          queryClient.setQueryData(queryKeys.session(targetSideId), updated);
          // 服务端确认后清除本地乐观覆写，回归 liveSideSession 服务端真值。
          localModelOverrideRef.current = null;
          if (mountedRef.current) {
            setLocalModelOverride(null);
          }
          getSideChatState().setModelOverride(tab.id, undefined);
        } catch (err: unknown) {
          if (reqSeq !== modelPatchSeqRef.current) return;
          const snapshot = modelRollbackSnapshotRef.current;
          modelRollbackSnapshotRef.current = null;
          const rollbackLocal = snapshot?.local ?? null;
          const rollbackStore = snapshot?.store;
          localModelOverrideRef.current = rollbackLocal;
          if (mountedRef.current) {
            setLocalModelOverride(rollbackLocal);
            if (snapshot) {
              effortByModelRef.current = snapshot.effortByModel;
              setEffortByModel(snapshot.effortByModel);
            }
          }
          getSideChatState().setModelOverride(tab.id, rollbackStore);
          if (!shell.signal.aborted) {
            toast.error(describeError(err, locale).text);
          }
        }
      })();
    },
    [
      activeEffort,
      activeEngine,
      activeModel,
      harnessCatalog,
      isLiveBackend,
      locale,
      queryClient,
      shell,
      tab.id,
    ],
  );

  const ensureLiveSideSession = useCallback(
    async (questionTitle?: string): Promise<string | null> => {
      if (!shell || !tab.sourceSessionId) return null;
      const existingId =
        sideSessionIdRef.current ??
        getSideChatState().threads[tab.id]?.sideSessionId ??
        null;
      if (existingId) {
        sideSessionIdRef.current = existingId;
        return existingId;
      }
      const rawTitle = questionTitle?.trim() || tab.title?.trim() || '';
      const currentThread = getSideChatState().threads[tab.id];
      const pendingOverride =
        localModelOverrideRef.current ?? currentThread?.modelOverride ?? null;
      const forked = await shell.api.forkSession(tab.sourceSessionId, {
        mode: 'btw',
        up_to_node_id: tab.sourceNodeId ?? currentThread?.sourceNodeId ?? null,
        title: rawTitle ? rawTitle.slice(0, 80) : null,
        ...(pendingOverride
          ? {
              model_override: pendingOverride.model,
              effort_override: pendingOverride.effort,
              fast_override: pendingOverride.fast,
            }
          : {}),
      });
      const sideId = forked.session.id;
      hydratedSideIdRef.current = sideId;
      sideSessionIdRef.current = sideId;
      queryClient.setQueryData(queryKeys.session(sideId), forked.session);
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
      abortActiveSideChatFlight(tab.id);
      const controller = new AbortController();
      setActiveSideChatFlight(tab.id, {
        tabId: tab.id,
        controller,
        stage: 'streaming',
        sideSessionId: null,
        turnId,
        prompt,
      });
      if (mountedRef.current) {
        setMergeBlockedReason(null);
      }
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
      clearActiveSideChatFlight(tab.id, controller);
      getSideChatState().markPendingPromptSent(tab.id);
      getSideChatState().setStatus(tab.id, 'active');
      if (!finished && mountedRef.current) {
        toast.message(t('fork.stopped'));
      }
    },
    [locale, t, tab.id, thread.title],
  );

  const attachLiveSideStream = useCallback(
    async (
      sideId: string,
      turnId: string,
      promptHint: string,
      controller: AbortController,
      initialText = '',
    ): Promise<{ receivedDelta: boolean }> => {
      if (!shell) return { receivedDelta: false };
      let accumulated = initialText;
      let receivedDelta = false;
      await shell.api
        .streamSession(
          sideId,
          {
            onFrame: (frame) => {
              // 允许在 StrictMode 重挂过渡期间继续写入 Zustand，仅在显式中止时停写
              if (controller.signal.aborted || frame.kind !== 'event') {
                return;
              }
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
                  receivedDelta = true;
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
                    : promptHint;
                const argsHash =
                  typeof data.args_hash === 'string' ? data.args_hash : null;
                const revision =
                  typeof data.revision === 'number' ? data.revision : undefined;

                const applyApproval = (
                  resolvedId: string,
                  meta?: {
                    argsHash?: string | null;
                    revision?: number;
                    summary?: string;
                  },
                ) => {
                  if (controller.signal.aborted || !resolvedId) {
                    return;
                  }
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
                    .listInbox(
                      {
                        state: 'pending',
                        session_id: sideId,
                        limit: 10,
                      },
                      controller.signal,
                    )
                    .then((res) => {
                      if (controller.signal.aborted) {
                        return;
                      }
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
                completedLocallySideIdRef.current = sideId;
                getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
                  ...turn,
                  text:
                    accumulated ||
                    (typeof data.text === 'string' ? data.text : turn.text),
                  streaming: false,
                }));
                getSideChatState().setStatus(tab.id, 'active');
                if (mountedRef.current) {
                  setMergeBlockedReason(null);
                }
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
                completedLocallySideIdRef.current = sideId;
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
      return { receivedDelta };
    },
    [pick, queryClient, shell, tab.id, tab.sourceSessionId],
  );

  // 复开运行中旁问（`has_active_run === true`）时主动附着实时 SSE 并检查待审批指令，消除永久卡死在「回复中」
  useEffect(() => {
    if (!isLiveBackend || !shell || !liveSideSessionId || !recordsHydrated) {
      return;
    }
    const serverSummary = sourceSession?.side_chats.find(
      (item) => item.id === liveSideSessionId,
    );
    if (!serverSummary) return;

    if (
      serverSummary.origin_snippet &&
      !getSideChatState().threads[tab.id]?.originSnippet
    ) {
      const current = getSideChatState().threads[tab.id];
      if (current) {
        getSideChatState().setStatus(tab.id, current.status, {
          originSnippet: serverSummary.origin_snippet,
        });
      }
    }

    if (
      serverSummary.status === 'merged' ||
      serverSummary.status === 'promoted'
    ) {
      const current = getSideChatState().threads[tab.id];
      if (current && current.status !== serverSummary.status) {
        getSideChatState().setStatus(tab.id, serverSummary.status);
      }
      return;
    }

    if (!serverSummary.has_active_run) {
      if (completedLocallySideIdRef.current === liveSideSessionId) {
        completedLocallySideIdRef.current = null;
      }
      const current = getSideChatState().threads[tab.id];
      if (
        !getActiveSideChatFlight(tab.id) &&
        current &&
        current.status === 'streaming'
      ) {
        const syncController = new AbortController();
        void shell.api
          .records(liveSideSessionId, { limit: 200 }, syncController.signal)
          .then((res) => {
            if (!mountedRef.current || syncController.signal.aborted) return;
            const hydrated = extractTurnsFromRecords(res.records);
            const latest = getSideChatState().threads[tab.id];
            if (!latest) return;
            getSideChatState().upsertThread({
              ...latest,
              sideSessionId: liveSideSessionId,
              status: 'active',
              ...(hydrated.length > 0 ? { turns: hydrated } : {}),
            });
          })
          .catch(() => {
            if (!mountedRef.current) return;
            getSideChatState().setStatus(tab.id, 'active');
          });
        return () => {
          syncController.abort();
        };
      }
      return;
    }

    if (
      getActiveSideChatFlight(tab.id) ||
      attachedRunSideIdRef.current === liveSideSessionId ||
      completedLocallySideIdRef.current === liveSideSessionId
    ) {
      return;
    }

    attachedRunSideIdRef.current = liveSideSessionId;
    const current = getSideChatState().threads[tab.id];
    const lastTurn = current?.turns[current.turns.length - 1];
    const promptHint =
      [...(current?.turns ?? [])].reverse().find((turn) => turn.role === 'user')
        ?.text ??
      tab.title ??
      '';
    let targetTurnId: string;
    let initialText = '';
    if (lastTurn && lastTurn.role === 'assistant' && lastTurn.streaming) {
      targetTurnId = lastTurn.id;
      initialText = lastTurn.text;
    } else {
      targetTurnId = `a-attach-${Date.now().toString(36)}`;
      getSideChatState().appendTurn(tab.id, {
        id: targetTurnId,
        role: 'assistant',
        text: '',
        createdAt: new Date().toISOString(),
        streaming: true,
      });
    }

    const controller = new AbortController();
    setActiveSideChatFlight(tab.id, {
      tabId: tab.id,
      controller,
      stage: 'streaming',
      sideSessionId: liveSideSessionId,
      turnId: targetTurnId,
      prompt: promptHint,
    });
    getSideChatState().setStatus(tab.id, 'streaming', {
      sideSessionId: liveSideSessionId,
      errorMessage: undefined,
    });

    // 复开时同步探测是否已处于待审批阻塞态
    void shell.api
      .listInbox(
        { state: 'pending', session_id: liveSideSessionId, limit: 10 },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) return;
        const pending = res.items.find(
          (item) => item.kind === 'cmd' && item.state === 'pending',
        );
        if (!pending) return;
        getSideChatState().updateTurn(tab.id, targetTurnId, (turn) => ({
          ...turn,
          streaming: false,
          approval: {
            id: pending.id,
            tool: 'bash',
            command: pending.summary || 'bash',
            summary: pending.summary || promptHint,
            status: 'pending',
            argsHash: pending.args_hash ?? null,
            revision: pending.revision,
          },
        }));
        getSideChatState().setStatus(tab.id, 'awaiting_approval');
      })
      .catch(() => undefined);

    void attachLiveSideStream(
      liveSideSessionId,
      targetTurnId,
      promptHint,
      controller,
      initialText,
    )
      .then(async ({ receivedDelta }) => {
        getSideChatState().updateTurn(tab.id, targetTurnId, (turn) => ({
          ...turn,
          streaming: false,
        }));
        if (!receivedDelta && !controller.signal.aborted) {
          try {
            const res = await shell.api.records(liveSideSessionId, {
              limit: 200,
            });
            const hydrated = extractTurnsFromRecords(res.records);
            const latest = getSideChatState().threads[tab.id];
            if (latest && hydrated.length > 0) {
              getSideChatState().upsertThread({
                ...latest,
                sideSessionId: liveSideSessionId,
                status:
                  latest.status === 'streaming' ? 'active' : latest.status,
                turns: hydrated,
              });
            }
          } catch {
            // 忽略补拉失败，走正常终态收敛
          }
        }
        if (getSideChatState().threads[tab.id]?.status === 'streaming') {
          getSideChatState().setStatus(tab.id, 'active');
        }
        if (tab.sourceSessionId) {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(tab.sourceSessionId),
          });
        }
      })
      .finally(() => {
        clearActiveSideChatFlight(tab.id, controller);
        if (attachedRunSideIdRef.current === liveSideSessionId) {
          attachedRunSideIdRef.current = null;
        }
      });
  }, [
    attachLiveSideStream,
    isLiveBackend,
    liveSideSessionId,
    queryClient,
    recordsHydrated,
    shell,
    sourceSession?.side_chats,
    tab.id,
    tab.sourceSessionId,
    tab.title,
  ]);

  const streamLiveReply = useCallback(
    async (prompt: string, turnId: string) => {
      if (!shell) return;
      completedLocallySideIdRef.current = null;
      abortActiveSideChatFlight(tab.id);
      const controller = new AbortController();
      const flight = {
        tabId: tab.id,
        controller,
        stage: 'launching' as 'launching' | 'streaming',
        sideSessionId: sideSessionIdRef.current,
        turnId,
        prompt,
      };
      setActiveSideChatFlight(tab.id, flight);
      if (mountedRef.current) {
        setMergeBlockedReason(null);
      }
      getSideChatState().setStatus(tab.id, 'streaming', {
        errorMessage: undefined,
      });

      try {
        const sideId = await ensureLiveSideSession(prompt);
        // 仅当显式停止或关闭标签中止了 controller 时退出；绝不因 StrictMode 模拟卸载中断建链
        if (controller.signal.aborted) return;
        if (!sideId) throw new Error('Side chat session could not be created');

        flight.sideSessionId = sideId;
        // 若 forkSession 期间面板已永久卸载，则跳过无主 SSE 订阅，仅确保 sendMessage 送达后立刻收尾。
        const streamPromise = isSideChatMounted(tab.id)
          ? attachLiveSideStream(sideId, turnId, prompt, controller)
          : Promise.resolve({ receivedDelta: false });

        await shell.api.sendMessage(sideId, {
          segments: [{ type: 'text', text: prompt }],
          delivery_mode: 'auto',
        });

        // 跃迁至 streaming 时复核中止状态与存活挂载计数：
        // - aborted（停止/切主机）：静默退出，绝不污染新状态；
        // - unmounted（建链期间面板已永久卸载）：标记已发送并立刻中止 SSE，避免连接泄漏；
        // - streaming：正常等待流式完成。
        const transition = promoteSideChatFlightToStreaming(tab.id, controller);
        if (transition === 'aborted') {
          await streamPromise;
          return;
        }
        getSideChatState().markPendingPromptSent(tab.id);
        if (transition === 'unmounted') {
          await streamPromise;
          if (tab.sourceSessionId && !shell.signal.aborted) {
            void queryClient.invalidateQueries({
              queryKey: queryKeys.session(tab.sourceSessionId),
            });
          }
          return;
        }

        await streamPromise;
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
        // 先记录中止标志并立刻中止后台挂起的 SSE，防止 sendMessage 报错时旁问流永久泄漏
        const wasAborted = controller.signal.aborted;
        if (!wasAborted) {
          controller.abort();
        }
        if (wasAborted) {
          getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
            ...turn,
            streaming: false,
          }));
          getSideChatState().setStatus(tab.id, 'active');
          if (mountedRef.current) {
            toast.message(t('fork.stopped'));
          }
          return;
        }
        getSideChatState().markPendingPromptFailed(tab.id);
        getSideChatState().updateTurn(tab.id, turnId, (turn) => ({
          ...turn,
          streaming: false,
        }));
        getSideChatState().setStatus(tab.id, 'error', {
          errorMessage: describeError(err, locale).text,
        });
      } finally {
        clearActiveSideChatFlight(tab.id, controller);
      }
    },
    [
      attachLiveSideStream,
      ensureLiveSideSession,
      locale,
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
        getSideChatState().markPendingPromptSent(tab.id);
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

  // 主会话运行中或空闲时提交 `/btw <问题>` 后，面板挂载时通过 Store 级受控状态机自动发起首轮旁问。
  // StrictMode 二次挂载时 `claimPendingPrompt` 因状态已是 `launching`（且在途请求仍在运行）而幂等跳过，
  // 组件无缝接回正在进行的流式渲染，零孤儿会话、零丢失 `sendMessage`。
  useEffect(() => {
    if (getActiveSideChatFlight(tab.id)) return;
    if (tab.sourceSessionId && tab.sourceSessionId !== 's-local' && !shell) {
      return;
    }
    const current = getSideChatState().threads[tab.id];
    if (!current || current.turns.length > 0) return;
    const claimedPrompt = getSideChatState().claimPendingPrompt(tab.id);
    if (!claimedPrompt) return;
    handleSendMessage(claimedPrompt);
  }, [
    handleSendMessage,
    shell,
    storeThread?.pendingPrompt,
    storeThread?.pendingPromptStatus,
    tab.id,
    tab.sourceSessionId,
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
    abortActiveSideChatFlight(tab.id);
    if (isLiveBackend && shell && sideSessionIdRef.current) {
      void shell.api.stopSession(sideSessionIdRef.current).catch(() => {});
    }
  }, [isLiveBackend, shell, tab.id]);

  const handleClose = useCallback(() => {
    abortActiveSideChatFlight(tab.id);
    onClose?.();
  }, [onClose, tab.id]);

  const handleRetry = useCallback(() => {
    const retryPrompt =
      lastPrompt ||
      thread.pendingPrompt?.trim() ||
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
    thread.pendingPrompt,
    thread.turns,
  ]);

  const loadMergePreview = useCallback(
    async (targetMode: SideChatMergeMode) => {
      previewAbortRef.current?.abort();
      const seq = ++previewReqSeqRef.current;
      setMergeMode(targetMode);
      setPreviewFallbackNotice(false);
      setDistillModel(null);

      const currentTurns = getSideChatState().threads[tab.id]?.turns ?? [];
      if (
        !isLiveBackend ||
        !shell ||
        !tab.sourceSessionId ||
        !sideSessionIdRef.current
      ) {
        setDraftConclusion(buildLocalSideChatDraft(currentTurns, targetMode));
        setDistilledBy(
          targetMode === 'verbatim_tail' ? 'verbatim' : 'heuristic',
        );
        setTurnsAnalyzed(currentTurns.length);
        setPreviewLoading(false);
        return;
      }

      const controller = new AbortController();
      previewAbortRef.current = controller;
      setDraftConclusion('');
      setDistilledBy(null);
      setDistillModel(null);
      setTurnsAnalyzed(null);
      setPreviewFallbackNotice(false);
      setPreviewLoading(true);
      try {
        const res = await shell.api.previewSideChatMerge(
          tab.sourceSessionId,
          sideSessionIdRef.current,
          { mode: targetMode },
          controller.signal,
        );
        if (
          !mountedRef.current ||
          controller.signal.aborted ||
          seq !== previewReqSeqRef.current
        ) {
          return;
        }
        setDraftConclusion(res.draft_conclusion);
        setDistilledBy(normalizeDistillSource(res.distilled_by));
        setDistillModel(res.model?.trim() ? res.model.trim() : null);
        setTurnsAnalyzed(res.turns_analyzed);
        setPreviewFallbackNotice(false);
      } catch (err) {
        if (
          !mountedRef.current ||
          controller.signal.aborted ||
          isAbortError(err) ||
          seq !== previewReqSeqRef.current
        ) {
          return;
        }
        if (isBusyConflictError(err)) {
          setMergeModalOpen(false);
          setMergeBlockedReason('conflict_409');
          return;
        }
        const fallbackTurns = getSideChatState().threads[tab.id]?.turns ?? [];
        setDraftConclusion(buildLocalSideChatDraft(fallbackTurns, targetMode));
        setDistilledBy(
          targetMode === 'verbatim_tail' ? 'verbatim' : 'heuristic',
        );
        setTurnsAnalyzed(fallbackTurns.length);
        setPreviewFallbackNotice(true);
      } finally {
        if (mountedRef.current && seq === previewReqSeqRef.current) {
          setPreviewLoading(false);
        }
      }
    },
    [isLiveBackend, shell, tab.id, tab.sourceSessionId],
  );

  const handleOpenMergePreview = useCallback(() => {
    if (
      exitActionLockRef.current !== null ||
      isStreaming ||
      isAwaitingApproval ||
      isMerged ||
      isPromoted ||
      merging ||
      promoting
    ) {
      return;
    }
    setMergeBlockedReason(null);
    setMergeModalOpen(true);
    void loadMergePreview('summary');
  }, [
    isAwaitingApproval,
    isMerged,
    isPromoted,
    isStreaming,
    loadMergePreview,
    merging,
    promoting,
  ]);

  const handleMergeModalOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) {
        if (merging) return;
        previewAbortRef.current?.abort();
        previewAbortRef.current = null;
        previewReqSeqRef.current += 1;
        setPreviewLoading(false);
        setMergeModalOpen(false);
      } else {
        setMergeModalOpen(true);
      }
    },
    [merging],
  );

  const submitMergeConclusion = useCallback(
    async (mode: SideChatMergeMode, conclusion?: string) => {
      if (
        exitActionLockRef.current !== null ||
        isStreaming ||
        isAwaitingApproval ||
        isMerged ||
        isPromoted ||
        merging ||
        promoting
      ) {
        return;
      }
      previewAbortRef.current?.abort();
      previewAbortRef.current = null;
      previewReqSeqRef.current += 1;
      setPreviewLoading(false);

      exitActionLockRef.current = 'merge';
      setMerging(true);
      setMergeBlockedReason(null);
      try {
        const trimmedConclusion = conclusion?.trim();
        if (
          isLiveBackend &&
          shell &&
          tab.sourceSessionId &&
          sideSessionIdRef.current
        ) {
          await shell.api.mergeSideChat(
            tab.sourceSessionId,
            sideSessionIdRef.current,
            {
              mode,
              ...(trimmedConclusion ? { conclusion: trimmedConclusion } : {}),
            },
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
        const receipt = getSideChatState().mergeToMain(tab.id, mode);
        if (isMounted()) {
          setMergeModalOpen(false);
        }
        if (receipt) {
          toast.success(t('fork.addedToChat'));
        }
      } catch (err) {
        if (isBusyConflictError(err)) {
          if (isMounted()) {
            setMergeModalOpen(false);
          }
          setMergeBlockedReason('conflict_409');
        } else {
          // 保留确认弹窗及用户已编辑草稿，避免瞬态失败导致内容丢失。
          toast.error(describeError(err, locale).text);
        }
      } finally {
        exitActionLockRef.current = null;
        if (isMounted()) setMerging(false);
      }
    },
    [
      isAwaitingApproval,
      isLiveBackend,
      isMerged,
      isMounted,
      isPromoted,
      isStreaming,
      locale,
      merging,
      promoting,
      queryClient,
      shell,
      t,
      tab.id,
      tab.sourceSessionId,
    ],
  );

  const handlePromote = useCallback(async () => {
    if (
      exitActionLockRef.current !== null ||
      isStreaming ||
      isAwaitingApproval ||
      merging ||
      promoting
    ) {
      return;
    }
    if (thread.promotedSessionId) {
      navigate(thread.promotedSessionId);
      return;
    }
    exitActionLockRef.current = 'promote';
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
          const currentThread = getSideChatState().threads[tab.id];
          const pendingOverride =
            localModelOverrideRef.current ??
            currentThread?.modelOverride ??
            null;
          const forked = await shell.api.forkSession(tab.sourceSessionId, {
            mode: 'standalone',
            up_to_node_id:
              tab.sourceNodeId ?? currentThread?.sourceNodeId ?? null,
            title: tab.title ? `${tab.title} (btw)` : null,
            ...(pendingOverride
              ? {
                  model_override: pendingOverride.model,
                  effort_override: pendingOverride.effort,
                  fast_override: pendingOverride.fast,
                }
              : {}),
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
      exitActionLockRef.current = null;
      if (isMounted()) setPromoting(false);
    }
  }, [
    isAwaitingApproval,
    isLiveBackend,
    isMounted,
    isStreaming,
    locale,
    merging,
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

  const paneMessages: SideQuestionPaneMessage[] = useMemo(
    () =>
      thread.turns
        .filter((turn) => turn.text.trim().length > 0)
        .map((turn) => ({
          id: turn.id,
          role: turn.role,
          content: turn.text,
          timestamp: formatHHMM(turn.createdAt),
          streaming: Boolean(turn.streaming),
        })),
    [thread.turns],
  );

  const originSnippet = useMemo(() => {
    const serverSummary = liveSideSessionId
      ? sourceSession?.side_chats.find((item) => item.id === liveSideSessionId)
      : undefined;
    return (
      serverSummary?.origin_snippet?.trim() ||
      thread.originSnippet?.trim() ||
      tab.excerpt?.trim() ||
      null
    );
  }, [
    liveSideSessionId,
    sourceSession?.side_chats,
    tab.excerpt,
    thread.originSnippet,
  ]);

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

  const modelPickerSlot = (
    <ModelPickerPopover
      engine={activeEngine}
      model={activeModel}
      effort={activeEffort}
      fast={activeFast}
      disabled={isStreaming || isPromoted}
      catalog={harnessCatalog}
      effortByModel={effortByModel}
      onChange={handleModelChange}
    />
  );

  return (
    <>
      <SideQuestionPane
        title={thread.title}
        messages={paneMessages}
        status={paneStatus}
        mergeBlockedReason={mergeBlockedReason}
        merging={merging}
        promoting={promoting}
        sideSessionId={liveSideSessionId}
        originSnippet={originSnippet}
        composerToolbarLeading={modelPickerSlot}
        onMergeConclusion={handleOpenMergePreview}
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
        onClose={onClose ? handleClose : undefined}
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

      <Dialog open={mergeModalOpen} onOpenChange={handleMergeModalOpenChange}>
        <DialogContent
          data-testid="side-question-merge-modal"
          className="sm:max-w-xl"
        >
          <DialogHeader>
            <DialogTitle>{t('sideQuestion.mergeModalTitle')}</DialogTitle>
            <DialogDescription className="sr-only">
              {t('sideQuestion.editorLabel')}
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <div
              role="group"
              aria-label={t('sideQuestion.mergeModalTitle')}
              className="inline-flex items-center rounded-md bg-muted p-0.5"
            >
              <button
                type="button"
                data-testid="side-question-merge-mode-summary"
                aria-pressed={mergeMode === 'summary'}
                disabled={merging}
                onClick={() => {
                  if (mergeMode !== 'summary') {
                    void loadMergePreview('summary');
                  }
                }}
                className={cn(
                  'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors duration-[150ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50',
                  mergeMode === 'summary'
                    ? 'bg-paper text-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t('sideQuestion.modeDistilled')}
              </button>
              <button
                type="button"
                data-testid="side-question-merge-mode-verbatim"
                aria-pressed={mergeMode === 'verbatim_tail'}
                disabled={merging}
                onClick={() => {
                  if (mergeMode !== 'verbatim_tail') {
                    void loadMergePreview('verbatim_tail');
                  }
                }}
                className={cn(
                  'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors duration-[150ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50',
                  mergeMode === 'verbatim_tail'
                    ? 'bg-paper text-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t('sideQuestion.modeVerbatim')}
              </button>
            </div>

            <Button
              type="button"
              size="xs"
              variant="ghost"
              data-testid="side-question-merge-redistill-btn"
              disabled={previewLoading || merging}
              onClick={() => {
                void loadMergePreview(mergeMode);
              }}
            >
              <RefreshCw aria-hidden="true" className="size-3" />
              <span>{t('sideQuestion.redistill')}</span>
            </Button>
          </div>

          {previewLoading ? (
            <div
              role="status"
              data-testid="side-question-merge-loading"
              className="flex items-center justify-between gap-2 rounded-lg border border-border bg-paper px-3 py-2 text-xs text-muted-foreground"
            >
              <span className="inline-flex items-center gap-2">
                <Breathing />
                <span>{t('sideQuestion.distilling')}</span>
              </span>
              <Button
                type="button"
                size="xs"
                variant="outline"
                data-testid="side-question-merge-skip-btn"
                disabled={merging}
                onClick={() => {
                  void submitMergeConclusion(mergeMode);
                }}
              >
                {t('sideQuestion.skipDistillMerge')}
              </Button>
            </div>
          ) : null}

          <Textarea
            rows={8}
            value={draftConclusion}
            disabled={previewLoading || merging}
            data-testid="side-question-merge-editor"
            aria-label={t('sideQuestion.editorLabel')}
            placeholder={t('sideQuestion.editorPlaceholder')}
            onChange={(event) => {
              setDraftConclusion(event.target.value);
            }}
            className="min-h-40 font-mono text-xs leading-relaxed"
          />

          {!previewLoading &&
          (previewFallbackNotice ||
            distilledBy === 'heuristic' ||
            (distilledBy === 'llm' && turnsAnalyzed !== null)) ? (
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
              {previewFallbackNotice || distilledBy === 'heuristic' ? (
                <span data-testid="side-question-merge-fallback-hint">
                  {previewFallbackNotice
                    ? t('sideQuestion.previewFailedHint')
                    : t('sideQuestion.heuristicFallbackHint')}
                </span>
              ) : (
                <span data-testid="side-question-merge-distill-meta">
                  {t('sideQuestion.turnsAnalyzed', {
                    count: turnsAnalyzed ?? 0,
                  })}
                </span>
              )}
              {distilledBy === 'llm' && distillModel ? (
                <span className="font-mono text-2xs text-muted-foreground">
                  {distillModel}
                </span>
              ) : null}
            </div>
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              data-testid="side-question-merge-cancel-btn"
              disabled={merging}
              onClick={() => {
                handleMergeModalOpenChange(false);
              }}
            >
              {t('sideQuestion.cancelMerge')}
            </Button>
            <Button
              type="button"
              variant="default"
              data-testid="side-question-merge-confirm-btn"
              loading={merging}
              disabled={
                merging || previewLoading || draftConclusion.trim().length === 0
              }
              onClick={() => {
                void submitMergeConclusion(mergeMode, draftConclusion);
              }}
            >
              {t('sideQuestion.confirmMerge')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
