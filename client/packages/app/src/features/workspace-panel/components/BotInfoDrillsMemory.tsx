import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Brain,
  Check,
  ChevronLeft,
  FileText,
  Loader2,
  Lock,
  Pencil,
  Plus,
  Sparkles,
  Trash2,
  Undo2,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { BOT_INFO_COPY } from './BotInfoPanelCopy';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useBotMemory,
  useBotMemoryTidyRuns,
  useInbox,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Bot,
  InboxItem,
  MemoryTopicDetail,
  MemoryTopicItem,
} from '@/lib/api';
import { describeError } from '@/lib/errors';

type MemoryTypeValue = MemoryTopicDetail['type'];

interface MemoryIndexDocument {
  bot_id: string;
  content: string;
  etag: string;
  updated_at: string;
}

const TOPIC_SLUG_RE = /^[a-z0-9][a-z0-9_-]{0,62}$/;
const MEMORY_TYPES: readonly MemoryTypeValue[] = [
  'project',
  'feedback',
  'user',
  'reference',
];

function slugifyCandidateTopic(raw: string, fallbackId: string): string {
  const normalized = raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48);
  if (normalized && TOPIC_SLUG_RE.test(normalized)) {
    return normalized;
  }
  const suffix = fallbackId
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '')
    .slice(-8);
  return `candidate-${suffix || 'note'}`;
}

function isMemoryType(value: unknown): value is MemoryTypeValue {
  return (
    value === 'user' ||
    value === 'feedback' ||
    value === 'project' ||
    value === 'reference'
  );
}

function extractCandidateFields(item: InboxItem): {
  topic: string;
  type: MemoryTypeValue;
  description: string;
  body: string;
} {
  const payload = item.payload;
  const rawTopic =
    typeof payload.topic === 'string'
      ? payload.topic
      : typeof payload.topic_name === 'string'
        ? payload.topic_name
        : typeof payload.name === 'string'
          ? payload.name
          : item.title;
  const topic = slugifyCandidateTopic(rawTopic, item.id);
  const type: MemoryTypeValue = isMemoryType(payload.type)
    ? payload.type
    : isMemoryType(payload.memory_type)
      ? payload.memory_type
      : 'user';
  const rawDesc =
    typeof payload.description === 'string' && payload.description.trim()
      ? payload.description.trim()
      : item.summary.trim() || item.title.trim() || topic;
  const description = rawDesc.slice(0, 120);
  const rawBody =
    typeof payload.proposed_diff === 'string' && payload.proposed_diff.trim()
      ? payload.proposed_diff.trim()
      : typeof payload.body === 'string' && payload.body.trim()
        ? payload.body.trim()
        : typeof payload.content === 'string' && payload.content.trim()
          ? payload.content.trim()
          : item.summary.trim() || description;
  return {
    topic,
    type,
    description,
    body: rawBody.slice(0, 8000),
  };
}

export interface BotInfoDrillsMemoryProps {
  bot: Bot;
  onDeleteMemoryTopic: (topic: MemoryTopicItem) => Promise<void>;
}

/**
 * 右栏检查器 Topic 记忆面板（同时服务 `MEMORY.md` 顶层切页与 `BotSettingsView -> Memory` 钻取）：
 * - 顶部提供只读 `MEMORY.md` 索引预览开关、「手动整理」（`POST /memory/tidy` 轮询完成）、「撤回上次整理」（`POST .../undo` `scope=full`）与「新建」；
 * - 展示待处理 `memory_candidate` 候选队列（7px 状态点，零大面积琥珀底色），支持一键批准落盘或忽略；
 * - 支持单篇 Topic 查看、新建、编辑及 `maintenance: manual | auto` 手动维护保护切换。
 */
export function BotInfoDrillsMemory({
  bot,
  onDeleteMemoryTopic,
}: BotInfoDrillsMemoryProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const memoryQuery = useBotMemory(bot.id);
  const tidyRunsQuery = useBotMemoryTidyRuns(bot.id);
  const inboxQuery = useInbox({
    state: 'pending',
    kind: 'memory_candidate',
    bot_id: bot.id,
    limit: 50,
  });

  const [showIndex, setShowIndex] = useState(false);
  const [selectedTopicName, setSelectedTopicName] = useState<string | null>(
    null,
  );
  const [editorMode, setEditorMode] = useState<'create' | 'edit' | null>(null);
  const [tidying, setTidying] = useState(false);
  const [undoing, setUndoing] = useState(false);
  const [resolvingCandidateId, setResolvingCandidateId] = useState<
    string | null
  >(null);

  // Editor form state
  const [draftSlug, setDraftSlug] = useState('');
  const [draftType, setDraftType] = useState<MemoryTypeValue>('project');
  const [draftDesc, setDraftDesc] = useState('');
  const [draftBody, setDraftBody] = useState('');
  const [draftManual, setDraftManual] = useState(true);
  const [formError, setFormError] = useState<string | null>(null);
  const [savingTopic, setSavingTopic] = useState(false);
  const [togglingLock, setTogglingLock] = useState(false);

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setSelectedTopicName(null);
    setEditorMode(null);
    setFormError(null);
  }, [bot.id]);

  const indexQueryKey = useMemo(
    () => ['bots', 'memory-index', bot.id] as const,
    [bot.id],
  );

  const memoryIndexQuery = useQuery<MemoryIndexDocument>({
    queryKey: indexQueryKey,
    enabled: shell !== null && showIndex,
    queryFn: async ({ signal }) => {
      if (!shell) throw new Error('Disconnected');
      if (typeof shell.api.requestJson === 'function') {
        return shell.api.requestJson<MemoryIndexDocument>(
          'GET',
          `/v1/bots/${encodeURIComponent(bot.id)}/memory-index`,
          { signal },
        );
      }
      return {
        bot_id: bot.id,
        content: '',
        etag: '',
        updated_at: bot.updated_at,
      };
    },
  });

  const topicDetailQueryKey = useMemo(
    () => ['bots', 'memory-topic', bot.id, selectedTopicName ?? ''] as const,
    [bot.id, selectedTopicName],
  );

  const topicDetailQuery = useQuery<MemoryTopicDetail>({
    queryKey: topicDetailQueryKey,
    enabled:
      shell !== null && selectedTopicName !== null && editorMode !== 'create',
    queryFn: ({ signal }) => {
      if (!shell || !selectedTopicName) throw new Error('Disconnected');
      return shell.api.getBotMemoryTopic(bot.id, selectedTopicName, signal);
    },
  });

  const refreshMemoryQueries = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.botMemory(bot.id) }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botMemoryTidyRuns(bot.id),
      }),
      queryClient.invalidateQueries({ queryKey: queryKeys.botDetail(bot.id) }),
      queryClient.invalidateQueries({ queryKey: indexQueryKey }),
      queryClient.invalidateQueries({
        queryKey: ['bots', 'memory-topic', bot.id],
      }),
    ]);
  }, [bot.id, indexQueryKey, queryClient]);

  const topics = memoryQuery.data?.items ?? [];
  const latestTidyRun =
    tidyRunsQuery.data?.items[0] ?? memoryQuery.data?.latest_tidy_run ?? null;
  const canUndoTidy =
    latestTidyRun !== null &&
    latestTidyRun.status === 'completed' &&
    !latestTidyRun.undone_at;

  const candidates = useMemo(
    () =>
      inboxQuery.items.filter(
        (item) =>
          item.state === 'pending' &&
          item.kind === 'memory_candidate' &&
          item.bot_id === bot.id,
      ),
    [bot.id, inboxQuery.items],
  );

  const handleTriggerTidy = async () => {
    if (!shell || tidying) return;
    setTidying(true);
    try {
      const triggered = await shell.api.triggerBotMemoryTidy(bot.id);
      let completedRun = await shell.api.getBotMemoryTidyRun(
        bot.id,
        triggered.tidy_run_id,
      );
      let attempts = 0;
      while (
        mountedRef.current &&
        completedRun.status === 'running' &&
        attempts < 40
      ) {
        await new Promise<void>((resolve) => {
          window.setTimeout(resolve, 150);
        });
        completedRun = await shell.api.getBotMemoryTidyRun(
          bot.id,
          triggered.tidy_run_id,
        );
        attempts += 1;
      }
      await Promise.all([
        refreshMemoryQueries(),
        queryClient.invalidateQueries({ queryKey: queryKeys.inbox() }),
      ]);
      if (!mountedRef.current) return;
      if (completedRun.status === 'failed') {
        toast.error(pick(BOT_INFO_COPY.memoryTidyFailedToast));
      } else {
        toast.success(
          pick(
            BOT_INFO_COPY.memoryTidyDoneToast(
              completedRun.sessions_scanned,
              completedRun.changes_count,
            ),
          ),
        );
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      if (mountedRef.current) {
        setTidying(false);
      }
    }
  };

  const handleUndoTidy = async () => {
    if (!shell || !latestTidyRun || !canUndoTidy || undoing) return;
    setUndoing(true);
    try {
      await shell.api.undoBotMemoryTidy(bot.id, latestTidyRun.id, 'full');
      await refreshMemoryQueries();
      if (mountedRef.current) {
        toast.success(pick(BOT_INFO_COPY.memoryUndoDoneToast));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      if (mountedRef.current) {
        setUndoing(false);
      }
    }
  };

  const handleResolveCandidate = async (
    item: InboxItem,
    decision: 'accept' | 'reject',
  ) => {
    if (!shell || resolvingCandidateId) return;
    setResolvingCandidateId(item.id);
    try {
      if (decision === 'accept') {
        const parsed = extractCandidateFields(item);
        const existingSummary = topics.find((t) => t.name === parsed.topic);
        if (existingSummary) {
          const existing = await shell.api.getBotMemoryTopic(
            bot.id,
            parsed.topic,
          );
          const trimmedExisting = existing.body.trim();
          const trimmedIncoming = parsed.body.trim();
          const mergedBody = !trimmedExisting
            ? trimmedIncoming
            : trimmedExisting.includes(trimmedIncoming)
              ? trimmedExisting
              : `${trimmedExisting}\n${trimmedIncoming}`.slice(0, 8000);
          await shell.api.putBotMemoryTopic(bot.id, parsed.topic, {
            description: existing.description || parsed.description,
            type: existing.type,
            body: mergedBody,
            maintenance: existing.maintenance,
            expected_revision: existing.revision,
          });
        } else {
          await shell.api.putBotMemoryTopic(bot.id, parsed.topic, {
            description: parsed.description,
            type: parsed.type,
            body: parsed.body,
            maintenance: 'auto',
          });
        }
      }
      await shell.api.resolveInboxItem(item.id, {
        kind: 'memory_candidate',
        action: decision,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.inbox() }),
        refreshMemoryQueries(),
      ]);
      if (mountedRef.current) {
        toast.success(
          pick(
            decision === 'accept'
              ? BOT_INFO_COPY.memoryCandidateApproved
              : BOT_INFO_COPY.memoryCandidateDismissed,
          ),
        );
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      if (mountedRef.current) {
        setResolvingCandidateId(null);
      }
    }
  };

  const startCreateTopic = () => {
    setSelectedTopicName(null);
    setDraftSlug('');
    setDraftType('project');
    setDraftDesc('');
    setDraftBody('');
    setDraftManual(true);
    setFormError(null);
    setEditorMode('create');
  };

  const startEditTopic = (detail: MemoryTopicDetail) => {
    setDraftSlug(detail.name);
    setDraftType(detail.type);
    setDraftDesc(detail.description);
    setDraftBody(detail.body);
    setDraftManual(detail.maintenance === 'manual');
    setFormError(null);
    setEditorMode('edit');
  };

  const handleSaveTopic = async () => {
    if (!shell || savingTopic) return;
    const normalizedSlug =
      editorMode === 'create'
        ? draftSlug
            .trim()
            .toLowerCase()
            .replace(/\s+/g, '-')
            .replace(/\.md$/i, '')
        : (selectedTopicName ?? draftSlug.trim());
    if (!TOPIC_SLUG_RE.test(normalizedSlug)) {
      setFormError(pick(BOT_INFO_COPY.memoryInvalidSlug));
      return;
    }
    const cleanDesc = draftDesc.trim();
    const cleanBody = draftBody.trim();
    if (!cleanDesc || !cleanBody) {
      setFormError(pick(BOT_INFO_COPY.memoryRequiredFields));
      return;
    }

    setSavingTopic(true);
    setFormError(null);
    try {
      const existingRevision =
        editorMode === 'edit'
          ? (topicDetailQuery.data?.revision ?? null)
          : null;
      const saved = await shell.api.putBotMemoryTopic(bot.id, normalizedSlug, {
        description: cleanDesc,
        type: draftType,
        body: cleanBody,
        maintenance: draftManual ? 'manual' : 'auto',
        ...(existingRevision ? { expected_revision: existingRevision } : {}),
      });
      queryClient.setQueryData(
        ['bots', 'memory-topic', bot.id, saved.name],
        saved,
      );
      await refreshMemoryQueries();
      if (!mountedRef.current) return;
      setSelectedTopicName(saved.name);
      setEditorMode(null);
      toast.success(pick(BOT_INFO_COPY.memorySavedToast));
    } catch (err) {
      if (mountedRef.current) {
        const msg = describeError(err).text;
        setFormError(msg);
        toast.error(msg);
      }
    } finally {
      if (mountedRef.current) {
        setSavingTopic(false);
      }
    }
  };

  const handleToggleManualProtection = async (
    detail: MemoryTopicDetail,
    nextManual: boolean,
  ) => {
    if (!shell || togglingLock) return;
    setTogglingLock(true);
    try {
      const updated = await shell.api.putBotMemoryTopic(bot.id, detail.name, {
        description: detail.description,
        type: detail.type,
        body: detail.body,
        maintenance: nextManual ? 'manual' : 'auto',
        expected_revision: detail.revision,
      });
      queryClient.setQueryData(
        ['bots', 'memory-topic', bot.id, detail.name],
        updated,
      );
      await refreshMemoryQueries();
    } catch (err) {
      if (mountedRef.current) {
        toast.error(describeError(err).text);
      }
    } finally {
      if (mountedRef.current) {
        setTogglingLock(false);
      }
    }
  };

  // --- Create / Edit View ---
  if (editorMode !== null) {
    return (
      <div
        data-testid="bot-memory-topic-editor"
        className="flex flex-col gap-3 rounded-lg border border-border bg-card p-3"
      >
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => {
              setEditorMode(null);
              setFormError(null);
            }}
            className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeft aria-hidden className="size-3.5" />
            <span>{pick(BOT_INFO_COPY.memoryBackToList)}</span>
          </button>
          <span className="font-mono text-xs text-muted-foreground">
            {editorMode === 'edit' ? `${selectedTopicName}.md` : 'memory/*.md'}
          </span>
        </div>

        {editorMode === 'create' ? (
          <div className="grid gap-1">
            <label
              htmlFor={`mem-topic-slug-${bot.id}`}
              className="text-xs font-medium text-foreground"
            >
              {pick(BOT_INFO_COPY.memoryTopicNameLabel)}
            </label>
            <input
              id={`mem-topic-slug-${bot.id}`}
              type="text"
              value={draftSlug}
              placeholder={pick(BOT_INFO_COPY.memoryTopicNamePlaceholder)}
              onChange={(event) => {
                setDraftSlug(event.target.value);
                if (formError) setFormError(null);
              }}
              className="h-8 rounded-md border border-border bg-background px-2.5 font-mono text-xs text-foreground outline-none focus:border-ring"
            />
          </div>
        ) : null}

        <div className="grid grid-cols-[112px_minmax(0,1fr)] gap-2">
          <div className="grid gap-1">
            <label
              htmlFor={`mem-topic-type-${bot.id}`}
              className="text-xs font-medium text-foreground"
            >
              {pick(BOT_INFO_COPY.memoryTopicTypeLabel)}
            </label>
            <select
              id={`mem-topic-type-${bot.id}`}
              value={draftType}
              onChange={(event) => {
                const val = event.target.value;
                if (isMemoryType(val)) {
                  setDraftType(val);
                }
              }}
              className="h-8 rounded-md border border-border bg-background px-2 text-xs text-foreground outline-none focus:border-ring"
            >
              {MEMORY_TYPES.map((mt) => (
                <option key={mt} value={mt}>
                  {mt}
                </option>
              ))}
            </select>
          </div>

          <div className="grid gap-1">
            <label
              htmlFor={`mem-topic-desc-${bot.id}`}
              className="text-xs font-medium text-foreground"
            >
              {pick(BOT_INFO_COPY.memoryTopicDescLabel)}
            </label>
            <input
              id={`mem-topic-desc-${bot.id}`}
              type="text"
              maxLength={120}
              value={draftDesc}
              placeholder={pick(BOT_INFO_COPY.memoryTopicDescPlaceholder)}
              onChange={(event) => {
                setDraftDesc(event.target.value);
                if (formError) setFormError(null);
              }}
              className="h-8 rounded-md border border-border bg-background px-2.5 text-xs text-foreground outline-none focus:border-ring"
            />
          </div>
        </div>

        <div className="grid gap-1">
          <label
            htmlFor={`mem-topic-body-${bot.id}`}
            className="text-xs font-medium text-foreground"
          >
            {pick(BOT_INFO_COPY.memoryTopicBodyLabel)}
          </label>
          <textarea
            id={`mem-topic-body-${bot.id}`}
            rows={7}
            maxLength={8000}
            value={draftBody}
            placeholder={pick(BOT_INFO_COPY.memoryTopicBodyPlaceholder)}
            onChange={(event) => {
              setDraftBody(event.target.value);
              if (formError) setFormError(null);
            }}
            onKeyDown={(event) => {
              if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
                event.preventDefault();
                void handleSaveTopic();
              }
            }}
            className="min-h-[140px] w-full resize-y rounded-md border border-border bg-background px-2.5 py-2 font-mono text-xs leading-relaxed text-foreground outline-none focus:border-ring"
          />
        </div>

        <div className="flex min-h-[34px] items-center justify-between rounded-md border border-border bg-muted/35 px-2.5 py-1.5">
          <span className="inline-flex items-center gap-1.5 text-xs text-foreground">
            <Lock aria-hidden className="size-3.5 text-muted-foreground" />
            <span>{pick(BOT_INFO_COPY.memoryManualLockLabel)}</span>
          </span>
          <Switch
            checked={draftManual}
            aria-label={pick(BOT_INFO_COPY.memoryManualLockLabel)}
            onCheckedChange={setDraftManual}
          />
        </div>

        {formError ? (
          <p role="alert" className="text-xs text-destructive">
            {formError}
          </p>
        ) : null}

        <div className="flex items-center justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={savingTopic}
            onClick={() => {
              setEditorMode(null);
              setFormError(null);
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={savingTopic}
            data-testid="bot-memory-save-btn"
            onClick={() => {
              void handleSaveTopic();
            }}
          >
            {savingTopic ? (
              <Loader2 aria-hidden className="size-3.5 animate-spin" />
            ) : null}
            <span>
              {pick(
                savingTopic
                  ? BOT_INFO_COPY.memorySaving
                  : BOT_INFO_COPY.memorySave,
              )}
            </span>
          </Button>
        </div>
      </div>
    );
  }

  // --- Single Topic Detail View ---
  if (selectedTopicName !== null) {
    const detail = topicDetailQuery.data;
    const summaryItem = topics.find((item) => item.name === selectedTopicName);

    return (
      <div
        data-testid="bot-memory-topic-detail"
        className="flex flex-col gap-3 rounded-lg border border-border bg-card p-3"
      >
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => {
              setSelectedTopicName(null);
            }}
            className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeft aria-hidden className="size-3.5" />
            <span>{pick(BOT_INFO_COPY.memoryBackToList)}</span>
          </button>

          <div className="flex items-center gap-1">
            {detail ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                data-testid="bot-memory-edit-btn"
                onClick={() => {
                  startEditTopic(detail);
                }}
              >
                <Pencil aria-hidden className="size-3" />
                <span>{pick(BOT_INFO_COPY.memoryEdit)}</span>
              </Button>
            ) : null}
            {detail || summaryItem ? (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('bot.forget')}
                onClick={() => {
                  const target: MemoryTopicItem | null =
                    summaryItem ??
                    (detail
                      ? {
                          name: detail.name,
                          uri: detail.uri,
                          type: detail.type,
                          description: detail.description,
                          maintenance: detail.maintenance,
                          revision: detail.revision,
                          updated_at: detail.updated_at,
                        }
                      : null);
                  if (!target) return;
                  void onDeleteMemoryTopic(target).then(() => {
                    if (mountedRef.current) {
                      setSelectedTopicName(null);
                    }
                  });
                }}
              >
                <Trash2 aria-hidden className="size-3.5 text-destructive" />
              </Button>
            ) : null}
          </div>
        </div>

        {topicDetailQuery.isLoading ? (
          <div className="flex items-center gap-2 py-6 text-xs text-muted-foreground">
            <Loader2 aria-hidden className="size-3.5 animate-spin" />
            <span>{pick(BOT_INFO_COPY.memoryLoadingDetail)}</span>
          </div>
        ) : detail ? (
          <>
            <div className="flex flex-col gap-1 border-b border-border/70 pb-2.5">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-mono text-xs font-semibold text-foreground">
                  {detail.name}
                </span>
                <span className="rounded bg-muted px-1.5 py-0.5 text-2xs text-muted-foreground">
                  {detail.type}
                </span>
                {detail.maintenance === 'manual' ? (
                  <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-2xs text-foreground/85">
                    <Lock aria-hidden className="size-2.5" />
                    {pick(BOT_INFO_COPY.memoryManualBadge)}
                  </span>
                ) : null}
              </div>
              {detail.description ? (
                <p className="text-xs text-muted-foreground">
                  {detail.description}
                </p>
              ) : null}
            </div>

            <pre
              data-testid="bot-memory-topic-body"
              className="max-h-[320px] overflow-y-auto rounded-md bg-muted/35 p-2.5 font-mono text-xs leading-relaxed whitespace-pre-wrap text-foreground"
            >
              {detail.body}
            </pre>

            <div className="flex min-h-[34px] items-center justify-between rounded-md border border-border bg-muted/30 px-2.5 py-1.5">
              <span className="inline-flex items-center gap-1.5 text-xs text-foreground">
                <Lock aria-hidden className="size-3.5 text-muted-foreground" />
                <span>{pick(BOT_INFO_COPY.memoryManualLockLabel)}</span>
              </span>
              <Switch
                checked={detail.maintenance === 'manual'}
                disabled={togglingLock}
                aria-label={pick(BOT_INFO_COPY.memoryManualLockLabel)}
                onCheckedChange={(next) => {
                  void handleToggleManualProtection(detail, next);
                }}
              />
            </div>
          </>
        ) : (
          <div className="py-4 text-xs text-muted-foreground">
            {t('bot.memEmpty')}
          </div>
        )}
      </div>
    );
  }

  // --- List + Actions + Candidate Queue View ---
  const indexContent = (memoryIndexQuery.data?.content ?? '').trim();

  return (
    <div className="flex flex-col gap-2.5" data-testid="bot-memory-panel">
      {/* Top Action Bar */}
      <div className="flex flex-wrap items-center justify-between gap-1.5">
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-testid="bot-memory-index-toggle"
          onClick={() => {
            setShowIndex((prev) => !prev);
          }}
        >
          <FileText aria-hidden className="size-3" />
          <span>
            {pick(
              showIndex
                ? BOT_INFO_COPY.memoryIndexHide
                : BOT_INFO_COPY.memoryIndexToggle,
            )}
          </span>
        </Button>

        <div className="flex flex-wrap items-center gap-1">
          {canUndoTidy ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={undoing || tidying}
              data-testid="bot-memory-undo-tidy-btn"
              onClick={() => {
                void handleUndoTidy();
              }}
            >
              {undoing ? (
                <Loader2 aria-hidden className="size-3 animate-spin" />
              ) : (
                <Undo2 aria-hidden className="size-3" />
              )}
              <span>
                {pick(
                  undoing
                    ? BOT_INFO_COPY.memoryUndoing
                    : BOT_INFO_COPY.memoryUndoLast,
                )}
              </span>
            </Button>
          ) : null}

          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={tidying || undoing}
            data-testid="bot-memory-tidy-btn"
            onClick={() => {
              void handleTriggerTidy();
            }}
          >
            {tidying ? (
              <Loader2 aria-hidden className="size-3 animate-spin" />
            ) : (
              <Sparkles aria-hidden className="size-3" />
            )}
            <span>
              {pick(
                tidying
                  ? BOT_INFO_COPY.memoryTidying
                  : BOT_INFO_COPY.memoryTidyNow,
              )}
            </span>
          </Button>

          <Button
            type="button"
            variant="default"
            size="xs"
            data-testid="bot-memory-new-btn"
            onClick={startCreateTopic}
          >
            <Plus aria-hidden className="size-3" />
            <span>{pick(BOT_INFO_COPY.memoryNewTopic)}</span>
          </Button>
        </div>
      </div>

      {/* Latest Tidy Status Strip */}
      {latestTidyRun ? (
        <div
          data-testid="bot-memory-tidy-status"
          className="flex items-center justify-between gap-2 rounded-md border border-border bg-muted/35 px-2.5 py-1.5 text-[11px] text-muted-foreground"
        >
          <span className="truncate">
            {latestTidyRun.status === 'undone' || latestTidyRun.undone_at
              ? pick(BOT_INFO_COPY.memoryTidyUndoneLabel)
              : pick(
                  BOT_INFO_COPY.memoryTidySummary(
                    latestTidyRun.sessions_scanned,
                    latestTidyRun.changes_count,
                  ),
                )}
          </span>
          <RelativeTime
            value={latestTidyRun.undone_at ?? latestTidyRun.created_at}
            className="shrink-0 font-mono text-2xs"
          />
        </div>
      ) : null}

      {/* Read-only MEMORY.md Index Preview */}
      {showIndex ? (
        <div
          data-testid="bot-memory-index-preview"
          className="rounded-lg border border-border bg-muted/30 p-2.5"
        >
          <div className="mb-1 font-mono text-[11px] font-medium text-muted-foreground">
            MEMORY.md
          </div>
          <pre className="max-h-[180px] overflow-y-auto font-mono text-xs leading-relaxed whitespace-pre-wrap text-foreground">
            {memoryIndexQuery.isLoading
              ? '…'
              : indexContent || pick(BOT_INFO_COPY.memoryIndexEmpty)}
          </pre>
        </div>
      ) : null}

      {/* Pending memory_candidate Queue (neutral surface + 7px status dot, ZERO large amber fill) */}
      {candidates.length > 0 ? (
        <section
          data-testid="bot-memory-candidates"
          className="overflow-hidden rounded-lg border border-border bg-card"
        >
          <div className="flex items-center gap-2 border-b border-border/70 px-3 py-2 text-xs font-medium text-foreground">
            <span
              aria-hidden="true"
              className="size-[7px] shrink-0 rounded-full bg-warning-dot"
            />
            <span>
              {pick(BOT_INFO_COPY.memoryCandidatesTitle(candidates.length))}
            </span>
          </div>
          <div className="divide-y divide-border/70">
            {candidates.map((candidate) => {
              const parsed = extractCandidateFields(candidate);
              const busy = resolvingCandidateId === candidate.id;
              return (
                <div
                  key={candidate.id}
                  data-testid={`bot-memory-candidate-${candidate.id}`}
                  className="flex flex-col gap-2 px-3 py-2.5"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate font-mono text-xs font-medium text-foreground">
                        {parsed.topic}
                      </span>
                      <span className="rounded bg-muted px-1 py-0.5 text-2xs text-muted-foreground">
                        {parsed.type}
                      </span>
                    </div>
                    <p className="mt-0.5 text-xs leading-relaxed text-foreground/85">
                      {parsed.description}
                    </p>
                    {parsed.body && parsed.body !== parsed.description ? (
                      <p className="mt-0.5 line-clamp-2 font-mono text-[11px] text-muted-foreground">
                        {parsed.body}
                      </p>
                    ) : null}
                  </div>
                  <div className="flex items-center justify-end gap-1.5">
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={busy}
                      onClick={() => {
                        void handleResolveCandidate(candidate, 'reject');
                      }}
                    >
                      <X aria-hidden className="size-3" />
                      <span>{pick(BOT_INFO_COPY.memoryDismiss)}</span>
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={busy}
                      onClick={() => {
                        void handleResolveCandidate(candidate, 'accept');
                      }}
                    >
                      <Check aria-hidden className="size-3" />
                      <span>{pick(BOT_INFO_COPY.memoryApprove)}</span>
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        </section>
      ) : null}

      {/* Topic List */}
      {topics.length === 0 ? (
        <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-border bg-card px-4 py-8 text-muted-foreground">
          <Brain aria-hidden className="size-6 opacity-60" />
          <span className="text-sm font-medium">{t('bot.memEmpty')}</span>
        </div>
      ) : (
        <div className="divide-y divide-border/70 overflow-hidden rounded-lg border border-border bg-card">
          {topics.map((topic) => (
            <div
              key={topic.name}
              className="flex items-start gap-2 px-3 py-2.5 transition-colors hover:bg-accent/40"
            >
              <button
                type="button"
                data-testid={`bot-memory-topic-row-${topic.name}`}
                onClick={() => {
                  setSelectedTopicName(topic.name);
                }}
                className="min-w-0 flex-1 text-left outline-none focus-visible:ring-1 focus-visible:ring-ring"
              >
                <div className="flex items-center gap-1.5">
                  <span className="truncate font-mono text-xs font-medium text-foreground">
                    {topic.name}
                  </span>
                  <span className="rounded bg-muted px-1 py-0.5 text-2xs text-muted-foreground">
                    {topic.type}
                  </span>
                  {topic.maintenance === 'manual' ? (
                    <span className="inline-flex items-center gap-0.5 rounded bg-muted px-1 py-0.5 text-2xs text-foreground/80">
                      <Lock aria-hidden className="size-2.5" />
                      {pick(BOT_INFO_COPY.memoryManualBadge)}
                    </span>
                  ) : null}
                </div>
                {topic.description ? (
                  <p className="mt-0.5 text-xs leading-relaxed text-foreground/85">
                    {topic.description}
                  </p>
                ) : null}
                <div className="mt-0.5 font-mono text-2xs text-muted-foreground">
                  <RelativeTime value={topic.updated_at} />
                </div>
              </button>

              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t('bot.forget')}
                    onClick={() => {
                      void onDeleteMemoryTopic(topic);
                    }}
                  >
                    <Trash2 aria-hidden className="size-3.5" />
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="left">{t('bot.forget')}</TooltipContent>
              </Tooltip>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
