import {
  useQuery,
  useQueryClient,
  type InfiniteData,
  type QueryClient,
} from '@tanstack/react-query';
import { ArrowLeft, Check } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import { formatCompactAge, pureBotName } from './items-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  ALREADY_ANSWERED_TEXT,
  approvalStatusOf,
  extractChoiceContext,
  extractChoiceQuestionTitle,
  extractResolvedChoiceDetail,
  findApproval,
  formatSelectedChoiceSummary,
  isChoiceMultiSelect,
  isChoiceNoteAllowed,
  parseChoiceOptions,
  useWatchApprovals,
  type ResolvedChoiceDetail,
} from '@/features/approvals';
import {
  queryKeys,
  useBots,
  useShell,
  workItemQueryKeys,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  createIdempotencyKey,
  isBotColorToken,
  isBotIconName,
  type Bot,
  type InboxItem,
  type InboxListResponse,
  type InboxResolveRequest,
} from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { cn } from '@/utils/cn';

const RAW_BOT_ULID_RE = /^bot_[0-9A-HJKMNP-TV-Z]{20,}$/i;

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest('[contenteditable="true"]'));
}

/**
 * 答复成功后同步回写 React Query 中全部 `['inbox']` 列表与详情缓存：
 * - 从 `state === 'pending'` 列表移除该项；
 * - 在全量/历史列表中原地替换为最新已答复项（或插入首页头部）；
 * 彻底杜绝 `pendingQuery` 与 `historyQuery` 异步刷新窗口导致的对话流闪烁或短暂消失。
 */
function syncResolvedInboxIntoCache(
  queryClient: QueryClient,
  resolvedItem: InboxItem,
): void {
  queryClient.setQueryData(queryKeys.inboxItem(resolvedItem.id), resolvedItem);
  const queries = queryClient.getQueriesData<InfiniteData<InboxListResponse>>({
    queryKey: ['inbox'],
  });
  for (const [key, data] of queries) {
    if (!data || !Array.isArray(data.pages)) continue;
    const queryFilter =
      key.length > 1 && typeof key[1] === 'object' && key[1] !== null
        ? (key[1] as { state?: string; bot_id?: string })
        : null;
    if (
      queryFilter?.bot_id &&
      resolvedItem.bot_id &&
      queryFilter.bot_id !== resolvedItem.bot_id
    ) {
      continue;
    }
    if (queryFilter?.state === 'pending') {
      queryClient.setQueryData<InfiniteData<InboxListResponse>>(key, {
        ...data,
        pages: data.pages.map((page) => ({
          ...page,
          items: page.items.filter((entry) => entry.id !== resolvedItem.id),
        })),
      });
    } else {
      const exists = data.pages.some((page) =>
        page.items.some((entry) => entry.id === resolvedItem.id),
      );
      const nextPages = exists
        ? data.pages.map((page) => ({
            ...page,
            items: page.items.map((entry) =>
              entry.id === resolvedItem.id ? resolvedItem : entry,
            ),
          }))
        : data.pages.map((page, index) =>
            index === 0
              ? { ...page, items: [resolvedItem, ...page.items] }
              : page,
          );
      queryClient.setQueryData<InfiniteData<InboxListResponse>>(key, {
        ...data,
        pages: nextPages,
      });
    }
  }
}

export interface InboxDecisionDetailProps {
  /** 要展示的独立 `ello ask` 收件箱决策项 ID（`inb_...`）。 */
  inboxId: string;
  /** 可选当前右侧栏所属 Bot ID；若读取到的记录归属其他 Bot，自动退回列表避免跨 Bot 滞留劫持。 */
  expectedBotId?: string | null;
  /** 可选直传项（供 Storybook / 单测免拉取或自定义态展示）。 */
  itemOverride?: InboxItem | null;
  /** 点击顶部 `← 返回` 或在非输入焦点下按 `Esc` 关闭详情。 */
  onBack: () => void;
  /** 提交回答并成功收敛后的可选回调。 */
  onResolved?: (item: InboxItem) => void;
}

/**
 * 右侧栏统一独立决策详情（`InboxDecisionDetail`）：
 * - 与 `ItemDetailView` 共享 `bg-card` 面板框架与视觉节奏，挂载在 `ItemsPanel` 同一详情槽位；
 * - 顶栏仅展示 `← 返回`，绝不暴露裸 `inb_...` ULID 徽章；
 * - 支持完整问题标题、可选上下文、单选/多选选项、`1-9` 键盘速选、带中文 IME Enter 守卫的可选补充说明框、
 *   右对齐单色 `发送回答` 按钮，提交后原位收敛为安静单色只读摘要，并同步刷新 `['inbox']` 与 `['bots']`。
 */
export function InboxDecisionDetail({
  inboxId,
  expectedBotId = null,
  itemOverride,
  onBack,
  onResolved,
}: InboxDecisionDetailProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const approvals = useWatchApprovals();
  const { bots } = useBots({ include_paused: true, include_archived: true });

  const cachedFromLists = useMemo(
    () => findApproval(approvals, inboxId) ?? null,
    [approvals, inboxId],
  );

  const detailQuery = useQuery<InboxItem>({
    queryKey: queryKeys.inboxItem(inboxId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.getInboxItem(inboxId, signal);
    },
    enabled: Boolean(!itemOverride && shell && inboxId),
    initialData: cachedFromLists ?? undefined,
  });

  const item = itemOverride ?? detailQuery.data ?? cachedFromLists;
  const isCrossBotMismatch = Boolean(
    expectedBotId && item?.bot_id && item.bot_id !== expectedBotId,
  );

  useEffect(() => {
    if (isCrossBotMismatch) {
      onBack();
    }
  }, [isCrossBotMismatch, onBack]);

  const topReturnBar = (
    <div className="flex h-[34px] shrink-0 items-center justify-between gap-2 px-2.5">
      <button
        type="button"
        data-testid="inbox-detail-back"
        onClick={onBack}
        className="inline-flex items-center gap-1.5 rounded-[5px] px-1.5 py-1 text-[12px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
      >
        <ArrowLeft aria-hidden className="size-3.5" />
        <span>{pick({ zh: '返回', en: 'Back' })}</span>
      </button>
    </div>
  );

  if (isCrossBotMismatch) {
    return null;
  }

  if (!item) {
    const isLoading =
      !itemOverride &&
      (!shell ||
        detailQuery.isLoading ||
        detailQuery.isFetching ||
        approvals.pending.status === 'loading' ||
        approvals.history.status === 'loading');
    const isError = !itemOverride && !isLoading && detailQuery.isError;
    return (
      <div
        data-testid={
          isLoading
            ? 'inbox-decision-detail-loading'
            : 'inbox-decision-detail-empty'
        }
        data-inbox-id={inboxId}
        className="@container flex h-full min-h-0 flex-col bg-card outline-none"
      >
        {topReturnBar}
        {isLoading ? (
          <div className="space-y-2.5 px-3.5 py-3" aria-busy="true">
            <Skeleton className="h-5 w-4/5 rounded-[6px] bg-muted" />
            <Skeleton className="h-4 w-2/5 rounded-[6px] bg-muted" />
            <Skeleton className="mt-3 h-10 w-full rounded-[8px] bg-muted" />
            <Skeleton className="h-10 w-full rounded-[8px] bg-muted" />
          </div>
        ) : (
          <div className="flex flex-1 flex-col items-center justify-center gap-2.5 px-4 text-center text-xs text-muted-foreground">
            <span>
              {isError
                ? pick({
                    zh: '没能读取这条决策记录',
                    en: 'Could not load this decision',
                  })
                : pick({
                    zh: '未找到这条决策记录',
                    en: 'Decision not found',
                  })}
            </span>
            {isError ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() => {
                  void detailQuery.refetch();
                }}
              >
                {pick({ zh: '重试', en: 'Retry' })}
              </Button>
            ) : null}
          </div>
        )}
      </div>
    );
  }

  const bot = bots.find((b) => b.id === item.bot_id) ?? null;

  return (
    <InboxDecisionContent
      key={item.id}
      item={item}
      bot={bot}
      topReturnBar={topReturnBar}
      onBack={onBack}
      onResolved={onResolved}
    />
  );
}

interface InboxDecisionContentProps {
  item: InboxItem;
  bot: Bot | null;
  topReturnBar: React.ReactNode;
  onBack: () => void;
  onResolved?: (item: InboxItem) => void;
}

function InboxDecisionContent({
  item,
  bot,
  topReturnBar,
  onBack,
  onResolved,
}: InboxDecisionContentProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const payload = item.payload as Record<string, unknown>;
  const options = useMemo(() => parseChoiceOptions(payload), [payload]);
  const multiSelect = isChoiceMultiSelect(payload);
  const allowNote = isChoiceNoteAllowed(payload);
  const status = approvalStatusOf(item);

  const questionTitle = extractChoiceQuestionTitle(
    item,
    pick({ zh: '待你确认', en: 'Decision needed' }),
  );
  const contextText = extractChoiceContext(item, questionTitle);

  const [selectedIds, setSelectedIds] = useState<string[]>(() => {
    const initial =
      options.find((opt) => opt.recommended)?.id ?? options[0]?.id;
    return initial ? [initial] : [];
  });
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [localResolved, setLocalResolved] =
    useState<ResolvedChoiceDetail | null>(null);

  const rootRef = useRef<HTMLDivElement>(null);
  const composingRef = useRef(false);
  const lockedRef = useRef(false);
  const idempotencyRef = useRef<{ sig: string; key: string } | null>(null);

  const resolvedDetail = useMemo(
    () => extractResolvedChoiceDetail(item, status) ?? localResolved,
    [item, localResolved, status],
  );
  const isResolved = resolvedDetail !== null;

  const botName = useMemo(() => {
    if (bot) return pureBotName(bot.name);
    if (item.bot_id && !RAW_BOT_ULID_RE.test(item.bot_id)) {
      return pureBotName(item.bot_id);
    }
    return pick({ zh: '助手', en: 'Bot' });
  }, [bot, item.bot_id, pick]);

  const compactAge = formatCompactAge(
    isResolved ? (item.resolved_at ?? item.created_at) : item.created_at,
  );

  const toggleOption = useCallback(
    (optId: string) => {
      if (submitting || isResolved) return;
      setSelectedIds((prev) => {
        if (multiSelect) {
          return prev.includes(optId)
            ? prev.filter((id) => id !== optId)
            : [...prev, optId];
        }
        return [optId];
      });
    },
    [isResolved, multiSelect, submitting],
  );

  const canSubmit =
    options.length > 0 ? selectedIds.length > 0 : note.trim().length > 0;

  const handleSubmit = useCallback(async () => {
    if (!shell || lockedRef.current || !canSubmit || isResolved) return;
    lockedRef.current = true;
    setSubmitting(true);
    setError(null);

    const trimmedNote = allowNote ? note.trim() : '';
    const req: InboxResolveRequest = {
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: selectedIds,
      note: trimmedNote || null,
      decided_via: 'app',
      expected_revision: item.revision,
    };
    const sig = `${item.id}:${String(item.revision)}:${selectedIds.join(',')}:${trimmedNote}`;
    if (!idempotencyRef.current || idempotencyRef.current.sig !== sig) {
      idempotencyRef.current = { sig, key: createIdempotencyKey() };
    }

    try {
      const result = await shell.resolveInboxItem(
        item.id,
        req,
        idempotencyRef.current.key,
      );
      idempotencyRef.current = null;
      if (
        'already_resolved' in result &&
        (result as { already_resolved?: boolean }).already_resolved === true
      ) {
        setLocalResolved({ answer: ALREADY_ANSWERED_TEXT, note: null });
      } else {
        syncResolvedInboxIntoCache(queryClient, result.item);
        const answerLabel =
          formatSelectedChoiceSummary(selectedIds, options, null) ??
          (trimmedNote || pick({ zh: '已答复', en: 'Answered' }));
        setLocalResolved({
          answer: answerLabel,
          note:
            selectedIds.length > 0 && trimmedNote.length > 0
              ? trimmedNote
              : null,
        });
        onResolved?.(result.item);
      }
      void queryClient.invalidateQueries({ queryKey: ['inbox'] });
      void queryClient.invalidateQueries({ queryKey: ['bots'] });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      void queryClient.invalidateQueries({ queryKey: workItemQueryKeys.all() });
    } catch (reason) {
      if (isConflict(reason)) {
        idempotencyRef.current = null;
        setLocalResolved({ answer: ALREADY_ANSWERED_TEXT, note: null });
        void queryClient.invalidateQueries({ queryKey: ['inbox'] });
        void queryClient.invalidateQueries({ queryKey: ['bots'] });
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
      } else {
        setError(describeError(reason).text);
      }
    } finally {
      lockedRef.current = false;
      setSubmitting(false);
    }
  }, [
    allowNote,
    canSubmit,
    isResolved,
    item.id,
    item.revision,
    note,
    onResolved,
    options,
    pick,
    queryClient,
    selectedIds,
    shell,
  ]);

  const handleRootKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (event.key === 'Escape') {
        if (isEditableTarget(event.target)) {
          (event.target as HTMLElement).blur();
          return;
        }
        event.preventDefault();
        onBack();
        return;
      }
      if (
        isResolved ||
        submitting ||
        isEditableTarget(event.target) ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey
      ) {
        return;
      }
      if (/^[1-9]$/.test(event.key)) {
        const option = options[Number(event.key) - 1];
        if (option) {
          event.preventDefault();
          toggleOption(option.id);
        }
      }
    },
    [isResolved, onBack, options, submitting, toggleOption],
  );

  return (
    <div
      ref={rootRef}
      tabIndex={-1}
      onKeyDown={handleRootKeyDown}
      data-testid="inbox-decision-detail"
      data-inbox-id={item.id}
      className="@container flex h-full min-h-0 flex-col bg-card outline-none"
    >
      {topReturnBar}

      {/* Sticky Header */}
      <div className="sticky top-0 z-10 shrink-0 border-b border-border/70 bg-card px-3.5 pt-0.5 pb-3">
        <h2
          data-testid="inbox-detail-title"
          className="text-[14.5px] leading-[20.5px] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-foreground"
        >
          {questionTitle}
        </h2>

        <div
          data-testid="inbox-detail-meta"
          className="mt-2 flex flex-wrap items-center gap-1.5 text-[12px] text-muted-foreground"
        >
          {isResolved ? (
            <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
              <Check
                aria-hidden
                className="size-3.5 shrink-0 text-[var(--success)]"
                strokeWidth={2.4}
              />
              <span>{pick({ zh: '已答复', en: 'Answered' })}</span>
            </span>
          ) : (
            <span className="inline-flex items-center gap-1.5 font-medium text-[var(--warning)]">
              <span
                aria-hidden
                className="size-[7px] shrink-0 rounded-full bg-[var(--warning-dot)]"
              />
              <span>Needs you</span>
            </span>
          )}

          <span aria-hidden className="text-muted-faint">
            ·
          </span>

          <span className="inline-flex min-w-0 items-center gap-1.5">
            <BotAvatar
              botId={bot?.id ?? item.bot_id}
              icon={bot && isBotIconName(bot.icon) ? bot.icon : undefined}
              color={bot && isBotColorToken(bot.color) ? bot.color : 'indigo'}
              avatar={bot?.avatar_ref ?? undefined}
              name={botName}
              size="2xs"
            />
            <span className="max-w-[120px] truncate">{botName}</span>
          </span>

          {compactAge ? (
            <>
              <span aria-hidden className="text-muted-faint">
                ·
              </span>
              <span className="tabular-nums">{compactAge}</span>
            </>
          ) : null}
        </div>
      </div>

      {/* Scrollable Body */}
      <div className="min-h-0 flex-1 space-y-3.5 overflow-y-auto overscroll-contain px-3.5 py-3.5">
        {contextText ? (
          <p
            data-testid="inbox-detail-context"
            className="text-[12.5px] leading-[19px] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-muted-foreground"
          >
            {contextText}
          </p>
        ) : null}

        {isResolved ? (
          <div
            data-testid="inbox-detail-resolved-summary"
            className="ello-enter-morph flex flex-col gap-2 rounded-[8px] border border-border bg-foreground/[0.025] p-3"
          >
            <div className="flex items-start gap-2 text-[13px] font-medium text-foreground">
              <Check
                aria-hidden
                className="mt-0.5 size-3.5 shrink-0 text-[var(--success)]"
                strokeWidth={2.4}
              />
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                {resolvedDetail.answer}
              </span>
            </div>
            {resolvedDetail.note ? (
              <p
                data-testid="inbox-detail-resolved-note"
                className="pl-[22px] text-[12.5px] leading-[18.5px] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-muted-foreground"
              >
                {resolvedDetail.note}
              </p>
            ) : null}
          </div>
        ) : (
          <>
            {options.length > 0 ? (
              <div
                role={multiSelect ? 'group' : 'radiogroup'}
                aria-label={questionTitle}
                className="flex flex-col gap-[7px]"
              >
                {options.map((opt, index) => {
                  const selected = selectedIds.includes(opt.id);
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      role={multiSelect ? undefined : 'radio'}
                      aria-checked={multiSelect ? undefined : selected}
                      aria-pressed={multiSelect ? selected : undefined}
                      disabled={submitting}
                      data-testid={`inbox-detail-option-${opt.id}`}
                      onClick={() => {
                        toggleOption(opt.id);
                      }}
                      className={cn(
                        'ello-press-subtle flex min-h-[38px] w-full items-center gap-2.5 rounded-[8px] border px-3 py-2 text-left text-[13px] leading-[1.4] transition-[background-color,border-color,color] duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                        selected
                          ? 'border-ring bg-accent font-medium text-foreground'
                          : 'border-border bg-transparent text-foreground hover:bg-foreground/[0.045]',
                      )}
                    >
                      <span
                        aria-hidden
                        className={cn(
                          'inline-flex size-3.5 shrink-0 items-center justify-center border-[1.5px]',
                          multiSelect ? 'rounded-[4px]' : 'rounded-full',
                          selected
                            ? 'border-foreground bg-foreground text-background'
                            : 'border-muted-faint',
                        )}
                      >
                        {selected ? (
                          multiSelect ? (
                            <Check className="size-2.5" strokeWidth={3} />
                          ) : (
                            <span className="size-[5px] rounded-full bg-background" />
                          )
                        ) : null}
                      </span>
                      <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                        {opt.label}
                      </span>
                      {opt.recommended ? (
                        <span
                          data-testid={`inbox-detail-recommended-${opt.id}`}
                          className="inline-flex h-[18px] shrink-0 items-center rounded-[4px] border border-border bg-secondary px-1.5 text-[10.5px] font-medium text-muted-foreground"
                        >
                          {t('home.recommended')}
                        </span>
                      ) : null}
                      {index < 9 ? (
                        <span
                          aria-hidden
                          className="w-2.5 shrink-0 text-right font-mono text-[10.5px] text-muted-faint tabular-nums"
                        >
                          {index + 1}
                        </span>
                      ) : null}
                    </button>
                  );
                })}
              </div>
            ) : null}

            {allowNote ? (
              <textarea
                rows={2}
                value={note}
                disabled={submitting}
                data-testid="inbox-detail-note"
                aria-label={pick({
                  zh: '补充说明（可选）',
                  en: 'Additional note (optional)',
                })}
                placeholder={pick({
                  zh: '补充说明（可选）',
                  en: 'Additional note (optional)',
                })}
                onChange={(event) => {
                  setNote(event.target.value);
                }}
                onCompositionStart={() => {
                  composingRef.current = true;
                }}
                onCompositionEnd={() => {
                  composingRef.current = false;
                }}
                onKeyDown={(event) => {
                  if (
                    composingRef.current ||
                    event.nativeEvent.isComposing ||
                    event.key === 'Process'
                  ) {
                    return;
                  }
                  if (
                    event.key === 'Enter' &&
                    (event.metaKey || event.ctrlKey)
                  ) {
                    event.preventDefault();
                    void handleSubmit();
                  }
                }}
                className="min-h-[64px] w-full resize-none rounded-[8px] border border-border bg-background px-2.5 py-2 text-[12.5px] leading-[1.45] text-foreground transition-[border-color] duration-[120ms] placeholder:text-muted-faint focus:border-ring focus:outline-none disabled:opacity-60"
              />
            ) : null}

            <div className="flex items-center justify-end gap-2">
              <Button
                type="button"
                size="sm"
                loading={submitting}
                disabled={submitting || !canSubmit || !shell}
                data-testid="inbox-detail-submit"
                onClick={() => {
                  void handleSubmit();
                }}
                className="h-8 rounded-[7px] bg-primary px-3.5 text-[12.5px] font-medium text-primary-foreground transition-[opacity,transform] duration-[120ms] hover:opacity-90 active:scale-[0.97]"
              >
                {t('home.sendAnswer')}
              </Button>
            </div>

            {error ? (
              <p role="alert" className="text-xs text-destructive">
                {pick({
                  zh: `没有提交成功：${error}。可以再试一次。`,
                  en: `Failed to submit: ${error}. Please try again.`,
                })}
              </p>
            ) : null}
          </>
        )}
      </div>
    </div>
  );
}
