import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  ArrowUpRight,
  ChevronRight,
  Copy,
  Minimize2,
  Pencil,
  RefreshCw,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import { toast } from 'sonner';

import {
  fetchAuthoritativeLayerDocument,
  getBotPromptPreview,
  getSessionPromptPreview,
  saveAuthoritativeLayerDocument,
  type PromptPreviewEditTarget,
  type PromptPreviewLayer,
  type PromptPreviewResponse,
} from '../api/prompt-preview-api';
import {
  computePromptContextOverview,
  estimatePromptTokens,
  formatOverviewPct,
  formatOverviewTokens,
  isImeComposingEvent,
  parsePromptLines,
  resolveModelContextWindow,
  type PromptContextOverview,
} from '../model/prompt-context-helpers';

import { Button } from '@/components/ui/button';
import {
  queryKeys,
  useBotDetail,
  useHarnesses,
  useSession,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { ApiError, isAbort } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { formatCompactTokens } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { navigateTo } from '@/lib/navigation';
import { cn } from '@/utils/cn';

const COPIED_RESET_MS = 1_200;

/** `MEMORY.md` 为只读派生记忆索引层，在提示词预览中仅作只读展示，引导至 Bot 记忆库编辑具体记忆主题。 */
function isMemoryIndexLayer(layer: PromptPreviewLayer): boolean {
  return (
    layer.id === 'memory' ||
    layer.category === 'memory' ||
    layer.label.trim().toUpperCase() === 'MEMORY.MD'
  );
}

interface InlineEditState {
  layerId: string;
  editTarget: Exclude<PromptPreviewEditTarget, ''>;
  originalContent: string;
  draft: string;
  etag: string;
  baseTokens: number;
  conflict: boolean;
}

export interface PromptContextTabProps {
  /** 目标 Bot ID（用于写回 `SOUL.md` 以及无会话时的 Bot 预览）。 */
  botId: string | null;
  /** 目标会话 ID；为空时进入 Bot 预览态（对话历史显示 `0`）。 */
  sessionId?: string | null;
  /** 可选覆盖流式运行态（主要用于 Storybook / 单测）。 */
  runningOverride?: boolean;
  /** 可选初始展开层 ID 列表（主要用于 Storybook / 单测）。 */
  initialExpandedIds?: readonly string[];
  /** 可选初始进入原地编辑的层 ID（主要用于 Storybook / 单测）。 */
  initialEditingId?: string | null;
}

/**
 * 方案 A2 原生右侧工作台「提示词与上下文」Tab：
 * - 零弹窗、零遮罩，直接继承右侧分屏 `bg-background`；
 * - 顶部单色四档灰阶总览条（`<28%` 映射最小可视宽，无细分字段时诚实展示，流式期沿用非零快照绝不归零）；
 * - 极简 3 要素折叠层级列表（箭头 + 自然名 + 右对齐等宽 Token；只读层淡灰 `只读`，可编辑层 hover 淡入 `编辑`）；
 * - 展开区无框极淡底面（`bg-surface-expanded`）支持原地阅读、复制与原地编辑；
 * - 编辑前强制回拉权威文档接口（`/soul`、`/settings/global-rules`）与最新 ETag，
 *   防止预览截断或围栏文本覆盖磁盘原文；`MEMORY.md` 索引层统一只读展示并引导至记忆库编辑专题；
 *   写回处理 `409` 乐观锁冲突并支持 `⌘S/Ctrl+S`、`Esc` 与中文 IME 守卫。
 */
export function PromptContextTab({
  botId,
  sessionId = null,
  runningOverride,
  initialExpandedIds,
  initialEditingId = null,
}: PromptContextTabProps) {
  const { locale, t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const normalizedSessionId = sessionId?.trim() || null;
  const sessionQuery = useSession(normalizedSessionId);
  const session = sessionQuery.data;

  const previewQueryKey = useMemo(
    () =>
      normalizedSessionId
        ? queryKeys.sessionPromptPreview(normalizedSessionId)
        : botId
          ? queryKeys.botPromptPreview(botId)
          : (['prompt-preview', 'empty'] as const),
    [botId, normalizedSessionId],
  );

  const previewQuery = useQuery<PromptPreviewResponse>({
    queryKey: previewQueryKey,
    enabled: Boolean(shell && (normalizedSessionId || botId)),
    staleTime: 0,
    queryFn: ({ signal }) => {
      if (!shell) {
        throw new Error('Connection shell unavailable');
      }
      if (normalizedSessionId) {
        return getSessionPromptPreview(shell.api, normalizedSessionId, signal);
      }
      if (botId) {
        return getBotPromptPreview(shell.api, botId, signal);
      }
      throw new Error('Missing prompt preview target');
    },
  });

  const preview = previewQuery.data ?? null;
  const resolvedBotId = session?.bot_id ?? botId ?? preview?.bot_id ?? null;
  const botDetailQuery = useBotDetail(resolvedBotId);
  const bot = botDetailQuery.data ?? null;
  const { harnesses } = useHarnesses();
  const mode: 'session' | 'bot' = normalizedSessionId ? 'session' : 'bot';
  const running = runningOverride ?? Boolean(session?.active_run);

  const effectiveHarnessId =
    session?.harness_id ??
    preview?.harness_id ??
    bot?.default_harness_id ??
    null;

  // 仅当目标 Harness 与 Bot 默认 Harness 一致（或任一缺失）时，才回退使用 bot.default_model，避免跨 Harness 串模型
  const botDefaultModelForHarness =
    !bot?.default_harness_id ||
    !effectiveHarnessId ||
    effectiveHarnessId === bot.default_harness_id
      ? (bot?.default_model ?? null)
      : null;

  const modelContextWindow = useMemo(
    () =>
      resolveModelContextWindow({
        harnesses,
        harnessId: effectiveHarnessId,
        sessionModel: session?.effective_config.model ?? null,
        botDefaultModel: botDefaultModelForHarness,
      }),
    [
      botDefaultModelForHarness,
      effectiveHarnessId,
      harnesses,
      session?.effective_config.model,
    ],
  );

  const scopeKey = `${normalizedSessionId ?? ''}:${botId ?? ''}`;
  const [snapshotState, setSnapshotState] = useState<{
    scope: string;
    overview: PromptContextOverview | null;
  }>({ scope: scopeKey, overview: null });

  const lastNonZeroSnapshot =
    snapshotState.scope === scopeKey ? snapshotState.overview : null;

  const overview = useMemo(
    () =>
      computePromptContextOverview({
        mode,
        sessionContext: session?.context ?? null,
        promptPreview: preview,
        modelContextWindow,
        running,
        lastNonZeroSnapshot,
      }),
    [
      lastNonZeroSnapshot,
      mode,
      modelContextWindow,
      preview,
      running,
      session?.context,
    ],
  );

  useEffect(() => {
    if (overview.totalUsed <= 0) return;
    setSnapshotState((prev) => {
      if (
        prev.scope === scopeKey &&
        prev.overview &&
        prev.overview.totalUsed === overview.totalUsed &&
        prev.overview.maxTokens === overview.maxTokens &&
        prev.overview.promptTokens === overview.promptTokens &&
        prev.overview.toolsTokens === overview.toolsTokens &&
        prev.overview.messagesTokens === overview.messagesTokens &&
        prev.overview.reservedOutputTokens === overview.reservedOutputTokens &&
        prev.overview.freeTokens === overview.freeTokens &&
        prev.overview.hasBreakdown === overview.hasBreakdown
      ) {
        return prev;
      }
      return { scope: scopeKey, overview };
    });
  }, [overview, scopeKey]);

  const [expandedIds, setExpandedIds] = useState<ReadonlySet<string>>(
    () =>
      new Set([
        ...(initialExpandedIds ?? []),
        ...(initialEditingId ? [initialEditingId] : []),
      ]),
  );
  const [editing, setEditing] = useState<InlineEditState | null>(null);
  const [loadingEditId, setLoadingEditId] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [reloadingConflict, setReloadingConflict] = useState(false);
  const [compacting, setCompacting] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const mountedRef = useRef(true);
  const savingRef = useRef(false);
  const compactingRef = useRef(false);
  const editLoadSeqRef = useRef(0);
  const editLoadAbortRef = useRef<AbortController | null>(null);
  const copyTimerRef = useRef<number | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const initialEditAppliedRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      editLoadAbortRef.current?.abort();
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, []);

  // 自动增高原地编辑 textarea，保持无嵌套滚动条
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el || !editing) return;
    el.style.height = 'auto';
    el.style.height = `${String(Math.max(176, el.scrollHeight))}px`;
  }, [editing]);

  const invalidateAfterDocumentSave = useCallback(
    async (
      target: Exclude<PromptPreviewEditTarget, ''>,
      targetBotId: string,
    ) => {
      const tasks: Promise<unknown>[] = [
        queryClient.invalidateQueries({
          queryKey: queryKeys.botPromptPreview(targetBotId),
        }),
      ];
      if (normalizedSessionId) {
        tasks.push(
          queryClient.invalidateQueries({
            queryKey: queryKeys.sessionPromptPreview(normalizedSessionId),
          }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.session(normalizedSessionId),
          }),
        );
      }
      if (target === 'bot_soul') {
        tasks.push(
          queryClient.invalidateQueries({
            queryKey: queryKeys.botSoul(targetBotId),
          }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.botDetail(targetBotId),
          }),
        );
      } else {
        tasks.push(
          queryClient.invalidateQueries({
            queryKey: queryKeys.globalRules(),
          }),
        );
      }
      await Promise.all(tasks);
    },
    [normalizedSessionId, queryClient],
  );

  const startEditLayer = useCallback(
    async (layer: PromptPreviewLayer) => {
      if (
        !shell ||
        !resolvedBotId ||
        !layer.editable ||
        !layer.edit_target ||
        isMemoryIndexLayer(layer)
      ) {
        return;
      }
      const editTarget = layer.edit_target;
      editLoadAbortRef.current?.abort();
      const controller = new AbortController();
      editLoadAbortRef.current = controller;
      const reqSeq = editLoadSeqRef.current + 1;
      editLoadSeqRef.current = reqSeq;

      setExpandedIds((prev) => {
        if (prev.has(layer.id)) return prev;
        const next = new Set(prev);
        next.add(layer.id);
        return next;
      });
      setLoadingEditId(layer.id);

      try {
        const doc = await fetchAuthoritativeLayerDocument(
          shell.api,
          editTarget,
          resolvedBotId,
          controller.signal,
        );
        if (!mountedRef.current || editLoadSeqRef.current !== reqSeq) return;
        setEditing({
          layerId: layer.id,
          editTarget,
          originalContent: doc.content,
          draft: doc.content,
          etag: doc.etag,
          baseTokens: layer.tokens,
          conflict: false,
        });
        requestAnimationFrame(() => {
          textareaRef.current?.focus();
        });
      } catch (err) {
        if (isAbort(err)) return;
        if (mountedRef.current && editLoadSeqRef.current === reqSeq) {
          toast.error(describeError(err).text);
        }
      } finally {
        if (mountedRef.current && editLoadSeqRef.current === reqSeq) {
          setLoadingEditId(null);
        }
      }
    },
    [resolvedBotId, shell],
  );

  // 支持 Storybook / 单测预置直接进入某层原地编辑态
  useEffect(() => {
    if (!initialEditingId || initialEditAppliedRef.current || !preview) return;
    const layer = preview.layers.find((item) => item.id === initialEditingId);
    if (!layer || !layer.editable || isMemoryIndexLayer(layer)) return;
    initialEditAppliedRef.current = true;
    void startEditLayer(layer);
  }, [initialEditingId, preview, startEditLayer]);

  const handleCancelEdit = useCallback(() => {
    editLoadAbortRef.current?.abort();
    editLoadSeqRef.current += 1;
    setLoadingEditId(null);
    setEditing(null);
  }, []);

  const handleSaveEdit = useCallback(async () => {
    if (!editing || !shell || !resolvedBotId || savingRef.current) return;
    if (editing.draft === editing.originalContent && !editing.conflict) {
      setEditing(null);
      return;
    }
    savingRef.current = true;
    setSaving(true);
    try {
      await saveAuthoritativeLayerDocument(
        shell.api,
        editing.editTarget,
        resolvedBotId,
        {
          content: editing.draft,
          expected_etag: editing.etag,
        },
      );
      await invalidateAfterDocumentSave(editing.editTarget, resolvedBotId);
      if (mountedRef.current) {
        setEditing(null);
        toast.success(t('bot.saved'));
      }
    } catch (err) {
      if (!mountedRef.current) return;
      if (err instanceof ApiError && err.conflict) {
        setEditing((prev) => (prev ? { ...prev, conflict: true } : null));
      } else {
        toast.error(describeError(err).text);
      }
    } finally {
      savingRef.current = false;
      if (mountedRef.current) setSaving(false);
    }
  }, [editing, invalidateAfterDocumentSave, resolvedBotId, shell, t]);

  const handleReloadConflict = useCallback(async () => {
    if (!editing || !shell || !resolvedBotId || reloadingConflict) return;
    setReloadingConflict(true);
    try {
      const fresh = await fetchAuthoritativeLayerDocument(
        shell.api,
        editing.editTarget,
        resolvedBotId,
      );
      if (!mountedRef.current) return;
      setEditing((prev) =>
        prev
          ? {
              ...prev,
              originalContent: fresh.content,
              draft: fresh.content,
              etag: fresh.etag,
              baseTokens: estimatePromptTokens(fresh.content),
              conflict: false,
            }
          : null,
      );
      void invalidateAfterDocumentSave(editing.editTarget, resolvedBotId);
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      if (mountedRef.current) setReloadingConflict(false);
    }
  }, [
    editing,
    invalidateAfterDocumentSave,
    reloadingConflict,
    resolvedBotId,
    shell,
  ]);

  const handleToggleLayer = useCallback(
    (layerId: string) => {
      const isCurrentlyOpen = expandedIds.has(layerId);
      if (isCurrentlyOpen) {
        if (loadingEditId === layerId) {
          editLoadAbortRef.current?.abort();
          editLoadSeqRef.current += 1;
          setLoadingEditId(null);
        }
        if (editing?.layerId === layerId) {
          setEditing(null);
        }
      }
      setExpandedIds((prev) => {
        const next = new Set(prev);
        if (next.has(layerId)) {
          next.delete(layerId);
        } else {
          next.add(layerId);
        }
        return next;
      });
    },
    [editing?.layerId, expandedIds, loadingEditId],
  );

  const handleOpenMemoryTab = useCallback(() => {
    if (!resolvedBotId) return;
    navigateTo(
      `/b/${encodeURIComponent(resolvedBotId)}?tab=memory`,
      false,
      undefined,
      { viewTransition: true },
    );
  }, [resolvedBotId]);

  const handleCopyLayer = useCallback(
    (layer: PromptPreviewLayer) => {
      void copyText(layer.content, locale);
      setCopiedId(layer.id);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        if (mountedRef.current) {
          setCopiedId((cur) => (cur === layer.id ? null : cur));
        }
      }, COPIED_RESET_MS);
    },
    [locale],
  );

  const handleEditorKeyDown = useCallback(
    (event: KeyboardEvent<HTMLTextAreaElement>) => {
      if (isImeComposingEvent(event)) return;
      if (
        (event.metaKey || event.ctrlKey) &&
        !event.altKey &&
        !event.shiftKey &&
        event.key.toLowerCase() === 's'
      ) {
        event.preventDefault();
        void handleSaveEdit();
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        handleCancelEdit();
      }
    },
    [handleCancelEdit, handleSaveEdit],
  );

  const handleCompact = useCallback(async () => {
    if (!shell || !normalizedSessionId || running || compactingRef.current) {
      return;
    }
    compactingRef.current = true;
    setCompacting(true);
    try {
      const result = await shell.api.compactSession(normalizedSessionId);
      const freed = Math.max(0, result.saved_tokens);
      const fresh = await shell.api.records(normalizedSessionId, {
        limit: 200,
      });
      queryClient.setQueryData(
        queryKeys.transcript(normalizedSessionId),
        fresh,
      );
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: queryKeys.session(normalizedSessionId),
        }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.sessionPromptPreview(normalizedSessionId),
        }),
      ]);
      if (mountedRef.current) {
        toast.success(
          t('ctx.compacted', {
            amount: formatCompactTokens(freed),
          }),
        );
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      compactingRef.current = false;
      if (mountedRef.current) setCompacting(false);
    }
  }, [normalizedSessionId, queryClient, running, shell, t]);

  if (!normalizedSessionId && !botId) {
    return (
      <div
        data-testid="prompt-context-tab"
        className="flex h-full items-center justify-center bg-background p-6 text-xs text-muted-foreground"
      >
        {t('ctx.noTarget')}
      </div>
    );
  }

  if (previewQuery.isPending && !preview) {
    return (
      <div
        data-testid="prompt-context-tab"
        className="flex h-full items-center justify-center bg-background p-6 text-xs text-muted-foreground"
      >
        {t('ctx.loadingPreview')}
      </div>
    );
  }

  if (previewQuery.isError && !preview) {
    return (
      <div
        data-testid="prompt-context-tab"
        className="flex h-full flex-col items-center justify-center gap-2.5 bg-background p-6 text-center"
      >
        <p className="text-xs text-muted-foreground">{t('ctx.loadFailed')}</p>
        <Button
          type="button"
          variant="outline"
          size="xs"
          onClick={() => {
            void previewQuery.refetch();
          }}
        >
          <RefreshCw aria-hidden className="size-3" />
          <span>{t('ctx.retry')}</span>
        </Button>
      </div>
    );
  }

  const layers = preview?.layers ?? [];
  const deltaMemoryContent =
    preview?.pending_context_delta_preview?.trim() ?? '';
  const showDeltaMemoryLayer =
    overview.deltaMemoryTokens > 0 ||
    overview.deltaMemoryEntries > 0 ||
    deltaMemoryContent.length > 0;
  const totalLayersPromptTokens =
    overview.promptTokens > 0
      ? overview.promptTokens
      : (preview?.total_prompt_tokens ??
        layers.reduce((sum, item) => sum + item.tokens, 0));
  const totalLayerCount = layers.length + (showDeltaMemoryLayer ? 1 : 0);
  const deltaLayerId = 'delta_memory';
  const isDeltaLayerOpen = expandedIds.has(deltaLayerId);

  return (
    <div
      data-testid="prompt-context-tab"
      className="flex h-full min-h-0 w-full flex-col overflow-x-hidden overflow-y-auto overscroll-contain bg-background text-foreground"
    >
      {/* 顶部诚实比例总览区 */}
      <section
        aria-label={t('ctx.usageTitle')}
        className="shrink-0 border-b border-border px-5 pt-[18px] pb-4"
      >
        <div className="flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground">
          <span className="shrink-0">{t('ctx.usageTitle')}</span>
          {preview?.channel_label ? (
            <span
              data-testid="prompt-context-channel"
              className="min-w-0 truncate text-right text-muted-foreground"
            >
              {preview.channel_label}
            </span>
          ) : null}
        </div>

        <div className="mt-[5px] flex items-baseline justify-between gap-3">
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-[5px]">
            <span
              data-testid="prompt-context-total"
              className="text-[22px] leading-[1.15] font-semibold tracking-[-0.025em] text-foreground tabular-nums"
            >
              {formatOverviewTokens(overview.totalUsed)}
            </span>
            <span
              data-testid="prompt-context-sub"
              className="font-mono text-[12px] whitespace-nowrap text-muted-foreground tabular-nums"
            >
              / {formatOverviewTokens(overview.maxTokens)} ·{' '}
              {formatOverviewPct(overview.usedPct)}
            </span>
          </div>

          {normalizedSessionId ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="prompt-context-compact-btn"
              disabled={compacting || running || overview.totalUsed <= 0}
              onClick={() => {
                void handleCompact();
              }}
              className="ello-press h-[26px] shrink-0 gap-[5px] rounded-[6px] border-border bg-transparent px-2.5 text-[11.5px] font-medium text-foreground hover:bg-accent"
            >
              <Minimize2 aria-hidden className="size-3" />
              <span>{t('ctx.compactContext')}</span>
            </Button>
          ) : null}
        </div>

        {/* 真实线性比例条：0% 无色块，非零极小占比（如 0.2%）仅保留 2px 锐利指示线，右侧显式展示输出预留区 */}
        <div
          role="img"
          aria-label={t('ctx.barAria')}
          data-testid="prompt-context-bar"
          className="mt-3.5 flex h-[4px] w-full overflow-hidden rounded-full bg-bar-free"
        >
          {overview.segments.promptPct > 0 ? (
            <div
              data-testid="prompt-context-bar-prompt"
              style={{ width: `${overview.segments.promptPct.toFixed(2)}%` }}
              title={`${t('ctx.legendPrompt')} ${formatOverviewTokens(overview.promptTokens)}`}
              className="h-full min-w-[2px] bg-bar-prompt transition-[width] duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
            />
          ) : null}
          {overview.segments.toolsPct > 0 && overview.toolsTokens !== null ? (
            <div
              data-testid="prompt-context-bar-tools"
              style={{ width: `${overview.segments.toolsPct.toFixed(2)}%` }}
              title={`${t('ctx.legendTools')} ${formatOverviewTokens(overview.toolsTokens)}`}
              className="h-full min-w-[2px] bg-bar-tools transition-[width] duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
            />
          ) : null}
          {overview.segments.messagesPct > 0 ? (
            <div
              data-testid="prompt-context-bar-messages"
              style={{ width: `${overview.segments.messagesPct.toFixed(2)}%` }}
              title={`${t('ctx.legendMessages')} ${formatOverviewTokens(overview.messagesTokens)}`}
              className="h-full min-w-[2px] bg-bar-messages transition-[width] duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
            />
          ) : null}
          <div
            data-testid="prompt-context-bar-free"
            title={`${t('ctx.legendFree')} ${formatOverviewTokens(overview.freeTokens)}`}
            className="h-full flex-1 bg-bar-free"
          />
          {overview.segments.reservedOutputPct > 0 ? (
            <div
              data-testid="prompt-context-bar-reserved"
              style={{
                width: `${overview.segments.reservedOutputPct.toFixed(2)}%`,
              }}
              title={`${pick({ zh: '输出预留', en: 'Reserved output' })} ${formatOverviewTokens(overview.reservedOutputTokens)}`}
              className="h-full min-w-[2px] border-l border-background bg-muted-foreground/30 transition-[width] duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none"
            />
          ) : null}
        </div>

        {/* 窗口容量恒等占比行：已用 + 可用 + 输出预留 = 100% */}
        <div
          data-testid="prompt-context-ratio-summary"
          className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 font-mono text-2xs text-muted-foreground tabular-nums"
        >
          <span>
            {pick({
              zh: `已用 ${formatOverviewPct(overview.usedPct)} · 可用 ${formatOverviewPct(overview.freePct)}`,
              en: `Used ${formatOverviewPct(overview.usedPct)} · Free ${formatOverviewPct(overview.freePct)}`,
            })}
            {overview.reservedOutputTokens > 0
              ? pick({
                  zh: ` · 输出预留 ${formatOverviewPct(overview.reservedOutputPct)}`,
                  en: ` · Reserved ${formatOverviewPct(overview.reservedOutputPct)}`,
                })
              : ''}
          </span>
          {overview.promptFrozen ? (
            <span
              data-testid="prompt-context-frozen-badge"
              className="text-success"
            >
              {pick({
                zh: `前缀已冻结 · ${formatOverviewTokens(overview.frozenPromptTokens)}`,
                en: `Prefix frozen · ${formatOverviewTokens(overview.frozenPromptTokens)}`,
              })}
            </span>
          ) : null}
        </div>

        {/* 拉平的 Token 账目明细（杜绝重复计入，工具未拆报时明确标注「含于引擎底座」） */}
        <div
          data-testid="prompt-context-legend"
          className="mt-2.5 flex flex-wrap items-center gap-x-3.5 gap-y-1.5 text-xs text-muted-foreground"
        >
          <span className="inline-flex items-center gap-[5px] whitespace-nowrap">
            <span
              aria-hidden
              className="size-[6px] shrink-0 rounded-full bg-bar-prompt"
            />
            <span>{t('ctx.legendPrompt')}</span>
            <span
              data-testid="prompt-context-prompt-tokens"
              className="font-mono text-2xs text-foreground/85 tabular-nums"
            >
              {formatOverviewTokens(overview.promptTokens)}
            </span>
          </span>

          <span
            data-testid="prompt-context-tools-row"
            className="inline-flex items-center gap-[5px] whitespace-nowrap"
          >
            <span
              aria-hidden
              className="size-[6px] shrink-0 rounded-full bg-bar-tools"
            />
            <span>{t('ctx.legendTools')}</span>
            <span className="font-mono text-2xs text-foreground/85 tabular-nums">
              {overview.toolsTokens !== null
                ? formatOverviewTokens(overview.toolsTokens)
                : pick({ zh: '含于引擎底座', en: 'Included in harness base' })}
            </span>
          </span>

          <span className="inline-flex items-center gap-[5px] whitespace-nowrap">
            <span
              aria-hidden
              className="size-[6px] shrink-0 rounded-full bg-bar-messages"
            />
            <span>{pick({ zh: '净对话历史', en: 'Net history' })}</span>
            <span
              data-testid="prompt-context-messages-tokens"
              className="font-mono text-2xs text-foreground/85 tabular-nums"
            >
              {formatOverviewTokens(overview.messagesTokens)}
            </span>
          </span>

          {overview.reservedOutputTokens > 0 ? (
            <span
              data-testid="prompt-context-reserved-row"
              className="inline-flex items-center gap-[5px] whitespace-nowrap"
            >
              <span
                aria-hidden
                className="size-[6px] shrink-0 rounded-full bg-muted-foreground/45"
              />
              <span>{pick({ zh: '输出预留', en: 'Output reserve' })}</span>
              <span className="font-mono text-2xs text-foreground/85 tabular-nums">
                {formatOverviewTokens(overview.reservedOutputTokens)}
              </span>
            </span>
          ) : null}

          <span className="inline-flex items-center gap-[5px] whitespace-nowrap">
            <span
              aria-hidden
              className="size-[6px] shrink-0 rounded-full bg-bar-free ring-1 ring-border ring-inset"
            />
            <span>{t('ctx.legendFree')}</span>
            <span
              data-testid="prompt-context-free-tokens"
              className="font-mono text-2xs text-foreground/85 tabular-nums"
            >
              {formatOverviewTokens(overview.freeTokens)}
            </span>
          </span>
        </div>
      </section>

      {/* 分组标题行：提示词层级 + N 层 · X.XK */}
      <div className="flex shrink-0 items-center justify-between gap-2 px-5 pt-3.5 pb-1.5 text-[11.5px] text-muted-foreground">
        <span>{t('ctx.promptLayers')}</span>
        <span
          data-testid="prompt-layers-summary"
          className="font-mono text-[11px] text-muted-faint tabular-nums"
        >
          {t('ctx.layersSummary', {
            count: totalLayerCount,
            tokens: formatOverviewTokens(totalLayersPromptTokens),
          })}
        </span>
      </div>

      {/* 极简 3 要素提示词层级列表 */}
      <div data-testid="prompt-layers-list" className="flex flex-col pb-4">
        {showDeltaMemoryLayer ? (
          <div
            data-testid="prompt-layer-delta-memory"
            data-expanded={isDeltaLayerOpen ? 'true' : 'false'}
            className="border-b border-border-subtle"
          >
            <div
              className={cn(
                'group flex min-h-[38px] items-center justify-between gap-2 px-5 transition-colors duration-[110ms] ease-[var(--ease-out)] select-none',
                isDeltaLayerOpen ? 'bg-accent/30' : 'hover:bg-accent/55',
              )}
            >
              <button
                type="button"
                aria-expanded={isDeltaLayerOpen}
                data-testid="prompt-layer-toggle-delta-memory"
                onClick={() => {
                  handleToggleLayer(deltaLayerId);
                }}
                className="flex min-h-[38px] min-w-0 flex-1 cursor-pointer items-center gap-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
              >
                <ChevronRight
                  aria-hidden
                  className={cn(
                    'size-3.5 shrink-0 transition-[transform,color] duration-[160ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                    isDeltaLayerOpen
                      ? 'rotate-90 text-foreground'
                      : 'text-muted-faint',
                  )}
                />
                <span
                  aria-hidden
                  className="size-[6px] shrink-0 rounded-full bg-success"
                />
                <span className="min-w-0 truncate text-xs font-medium text-foreground">
                  {overview.deltaMemoryEntries > 0
                    ? pick({
                        zh: `FTS5 记忆按需增量（${overview.deltaMemoryEntries} 条）`,
                        en: `FTS5 Memory Delta (${overview.deltaMemoryEntries} entries)`,
                      })
                    : pick({
                        zh: 'FTS5 记忆按需增量',
                        en: 'FTS5 Memory Delta',
                      })}
                </span>
              </button>

              <div className="flex shrink-0 items-center gap-2.5">
                <span className="text-2xs font-normal text-success">
                  {pick({ zh: '按需增量', en: 'On-demand delta' })}
                </span>
                <span
                  data-testid="prompt-layer-tokens-delta-memory"
                  className="min-w-[38px] text-right font-mono text-xs text-muted-foreground tabular-nums"
                >
                  {formatOverviewTokens(overview.deltaMemoryTokens)}
                </span>
              </div>
            </div>

            {isDeltaLayerOpen ? (
              <div
                data-testid="prompt-layer-body-delta-memory"
                className="bg-surface-expanded pt-3 pr-5 pb-3.5 pl-[42px]"
              >
                {deltaMemoryContent ? (
                  <pre
                    data-testid="prompt-layer-content-delta-memory"
                    className="font-mono text-xs leading-[1.62] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-foreground"
                  >
                    {parsePromptLines(deltaMemoryContent).map((line, idx) => (
                      <span key={idx}>
                        {idx > 0 ? '\n' : null}
                        {line.kind === 'heading' ? (
                          <span className="font-semibold text-foreground">
                            {line.text}
                          </span>
                        ) : line.kind === 'key-value' ? (
                          <>
                            <span className="text-foreground/85">
                              {line.prefix}
                            </span>
                            {line.text}
                          </>
                        ) : (
                          line.text
                        )}
                      </span>
                    ))}
                  </pre>
                ) : (
                  <p className="text-xs leading-[1.62] text-muted-foreground">
                    {pick({
                      zh: '增量上下文已同步至当前会话，避免改写已冻结的系统前缀以保护 KV Cache。',
                      en: 'Context delta is already synced for this session while keeping the frozen prefix intact for KV Cache.',
                    })}
                  </p>
                )}
              </div>
            ) : null}
          </div>
        ) : null}
        {layers.map((layer) => {
          const isOpen = expandedIds.has(layer.id);
          const isMemoryIndex = isMemoryIndexLayer(layer);
          const canEditLayer =
            layer.editable && !isMemoryIndex && Boolean(layer.edit_target);
          const isEditing = editing?.layerId === layer.id;
          const isLoadingEdit = loadingEditId === layer.id;
          const isDirty =
            isEditing && editing.draft !== editing.originalContent;
          const liveTokens = isEditing
            ? estimatePromptTokens(editing.draft, {
                text: editing.originalContent,
                tokens: editing.baseTokens,
              })
            : layer.tokens;

          return (
            <div
              key={layer.id}
              data-testid={`prompt-layer-${layer.id}`}
              data-expanded={isOpen ? 'true' : 'false'}
              className="border-b border-border-subtle last:border-b-0"
            >
              {/* 折叠行：箭头 + 自然名 + 右对齐等宽 Token（零嵌套交互元素） */}
              <div
                className={cn(
                  'group flex min-h-[38px] items-center justify-between gap-2 px-5 transition-colors duration-[110ms] ease-[var(--ease-out)] select-none',
                  isOpen ? 'bg-accent/30' : 'hover:bg-accent/55',
                )}
              >
                <button
                  type="button"
                  aria-expanded={isOpen}
                  data-testid={`prompt-layer-toggle-${layer.id}`}
                  onClick={() => {
                    handleToggleLayer(layer.id);
                  }}
                  className="flex min-h-[38px] min-w-0 flex-1 cursor-pointer items-center gap-2 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ChevronRight
                    aria-hidden
                    className={cn(
                      'size-3.5 shrink-0 transition-[transform,color] duration-[160ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                      isOpen ? 'rotate-90 text-foreground' : 'text-muted-faint',
                    )}
                  />
                  <span
                    className={cn(
                      'min-w-0 truncate font-medium text-foreground',
                      layer.monospace_label
                        ? 'font-mono text-[12.5px]'
                        : 'text-[13px]',
                    )}
                  >
                    {layer.label}
                  </span>
                </button>

                <div className="flex shrink-0 items-center gap-2.5">
                  {canEditLayer ? (
                    !isOpen ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={isLoadingEdit}
                        data-testid={`prompt-layer-hover-edit-${layer.id}`}
                        onClick={() => {
                          void startEditLayer(layer);
                        }}
                        className="h-6 gap-1 px-1.5 text-[11.5px] text-muted-foreground opacity-0 transition-opacity duration-[120ms] ease-[var(--ease-out)] group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-accent hover:text-foreground focus-visible:opacity-100"
                      >
                        <Pencil aria-hidden className="size-3" />
                        <span>{t('ctx.edit')}</span>
                      </Button>
                    ) : null
                  ) : isMemoryIndex ? (
                    <span
                      data-testid="prompt-layer-memory-readonly-badge"
                      className="text-[11px] font-normal text-muted-faint"
                    >
                      {pick({ zh: '只读索引', en: 'Read-only index' })}
                    </span>
                  ) : (
                    <span className="text-[11px] font-normal text-muted-faint">
                      {t('ctx.readOnly')}
                    </span>
                  )}
                  <span
                    data-testid={`prompt-layer-tokens-${layer.id}`}
                    className="min-w-[38px] text-right font-mono text-[12px] text-muted-foreground tabular-nums"
                  >
                    {formatOverviewTokens(layer.tokens)}
                  </span>
                </div>
              </div>

              {/* 展开区：无框极淡底面（bg-surface-expanded），左缘与标题严格对齐（42px） */}
              {isOpen ? (
                <div
                  data-testid={`prompt-layer-body-${layer.id}`}
                  className="bg-surface-expanded pt-3 pr-5 pb-3.5 pl-[42px]"
                >
                  {isEditing ? (
                    <div>
                      <textarea
                        ref={textareaRef}
                        aria-label={layer.label}
                        data-testid={`prompt-layer-editor-${layer.id}`}
                        value={editing.draft}
                        spellCheck={false}
                        onChange={(event) => {
                          const value = event.target.value;
                          setEditing((prev) =>
                            prev ? { ...prev, draft: value } : null,
                          );
                        }}
                        onKeyDown={handleEditorKeyDown}
                        className="block min-h-[176px] w-full resize-none rounded-[6px] border border-border bg-background px-3 py-2.5 font-mono text-[11.5px] leading-[1.62] text-foreground outline-none focus:border-foreground/35"
                      />

                      {editing.conflict ? (
                        <div
                          role="alert"
                          data-testid={`prompt-layer-conflict-${layer.id}`}
                          className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-[6px] border border-border bg-background px-2.5 py-1.5 text-[11.5px] text-foreground"
                        >
                          <span className="inline-flex min-w-0 items-center gap-1.5 text-warning">
                            <AlertTriangle
                              aria-hidden
                              className="size-3.5 shrink-0"
                            />
                            <span className="break-words">
                              {t('ctx.conflictTitle')}
                            </span>
                          </span>
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            disabled={reloadingConflict}
                            data-testid={`prompt-layer-reload-${layer.id}`}
                            onClick={() => {
                              void handleReloadConflict();
                            }}
                            className="h-6 shrink-0 gap-1 px-2 text-[11px]"
                          >
                            <RefreshCw aria-hidden className="size-3" />
                            <span>{t('ctx.reload')}</span>
                          </Button>
                        </div>
                      ) : null}

                      <div className="mt-2 flex items-center justify-between gap-2">
                        <span
                          data-testid={`prompt-layer-live-tokens-${layer.id}`}
                          className="font-mono text-[11px] text-muted-foreground tabular-nums"
                        >
                          {formatOverviewTokens(liveTokens)} tok
                          {isDirty ? ` · ${t('ctx.unsaved')}` : ''}
                        </span>
                        <div className="flex shrink-0 items-center gap-1.5">
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            disabled={saving}
                            data-testid={`prompt-layer-cancel-${layer.id}`}
                            onClick={handleCancelEdit}
                            className="h-6 px-2 text-[11.5px] text-muted-foreground hover:bg-accent hover:text-foreground"
                          >
                            {t('common.cancel')}
                          </Button>
                          <Button
                            type="button"
                            size="xs"
                            loading={saving}
                            data-testid={`prompt-layer-save-${layer.id}`}
                            onClick={() => {
                              void handleSaveEdit();
                            }}
                            className="ello-press h-6 px-2.5 text-[11.5px]"
                          >
                            {t('common.save')}
                          </Button>
                        </div>
                      </div>
                    </div>
                  ) : (
                    <div className="min-w-0">
                      <div className="float-right -mt-1 mb-1 ml-2 flex items-center gap-1">
                        {layer.content.trim().length > 0 ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            data-testid={`prompt-layer-copy-${layer.id}`}
                            onClick={() => {
                              handleCopyLayer(layer);
                            }}
                            className={cn(
                              'h-6 gap-1 px-1.5 text-[11.5px] hover:bg-accent hover:text-foreground',
                              copiedId === layer.id
                                ? 'text-foreground'
                                : 'text-muted-foreground',
                            )}
                          >
                            <Copy aria-hidden className="size-3" />
                            <span>
                              {copiedId === layer.id
                                ? t('ctx.copied')
                                : t('ctx.copy')}
                            </span>
                          </Button>
                        ) : null}

                        {canEditLayer ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            loading={isLoadingEdit}
                            data-testid={`prompt-layer-edit-${layer.id}`}
                            onClick={() => {
                              void startEditLayer(layer);
                            }}
                            className="h-6 gap-1 px-1.5 text-[11.5px] text-muted-foreground hover:bg-accent hover:text-foreground"
                          >
                            <Pencil aria-hidden className="size-3" />
                            <span>{t('ctx.edit')}</span>
                          </Button>
                        ) : isMemoryIndex ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            data-testid="prompt-layer-open-memory-tab"
                            onClick={handleOpenMemoryTab}
                            className="h-6 gap-1 px-1.5 text-[11.5px] text-muted-foreground hover:bg-accent hover:text-foreground"
                          >
                            <span>
                              {pick({
                                zh: '前往记忆库编辑',
                                en: 'Edit in Memory',
                              })}
                            </span>
                            <ArrowUpRight aria-hidden className="size-3" />
                          </Button>
                        ) : null}
                      </div>

                      {layer.content.trim().length === 0 ? (
                        <p
                          data-testid={`prompt-layer-empty-${layer.id}`}
                          className="text-[11.5px] leading-[1.62] text-muted-foreground"
                        >
                          {canEditLayer
                            ? t('ctx.emptyLayer')
                            : t('ctx.emptyReadOnlyLayer')}
                        </p>
                      ) : (
                        <pre
                          data-testid={`prompt-layer-content-${layer.id}`}
                          className="font-mono text-[11.5px] leading-[1.62] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-foreground"
                        >
                          {parsePromptLines(layer.content).map((line, idx) => (
                            <span key={idx}>
                              {idx > 0 ? '\n' : null}
                              {line.kind === 'heading' ? (
                                <span className="font-semibold text-foreground">
                                  {line.text}
                                </span>
                              ) : line.kind === 'key-value' ? (
                                <>
                                  <span className="text-foreground/85">
                                    {line.prefix}
                                  </span>
                                  {line.text}
                                </>
                              ) : (
                                line.text
                              )}
                            </span>
                          ))}
                        </pre>
                      )}
                      <div className="clear-both" />
                    </div>
                  )}
                </div>
              ) : null}
            </div>
          );
        })}
      </div>
    </div>
  );
}
