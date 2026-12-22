import {
  ArrowUpRight,
  Check,
  ChevronRight,
  CircleSlash,
  CornerUpRight,
} from 'lucide-react';
import { useId, useState } from 'react';

import type { ChoiceSemanticState } from '../model/choice';

import { CollapsibleRegion } from '@/components/motion';
import { useI18n } from '@/hooks/use-i18n';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

function resolveWorkItemTarget(
  itemId: string | null | undefined,
  inboxId: string | null | undefined,
): {
  normalizedItemId: string;
  hasValidWorkItemId: boolean;
  normalizedInboxId: string;
  targetId: string | null;
} {
  const normalizedItemId = itemId?.trim() ?? '';
  const hasValidWorkItemId =
    normalizedItemId.length > 0 && !INBOX_ID_PREFIX_RE.test(normalizedItemId);
  const normalizedInboxId = inboxId?.trim() ?? '';
  const targetId = hasValidWorkItemId
    ? normalizedItemId
    : normalizedInboxId || null;
  return {
    normalizedItemId,
    hasValidWorkItemId,
    normalizedInboxId,
    targetId,
  };
}

function openWorkItemDetailInSidebar(
  itemId: string | null | undefined,
  inboxId: string | null | undefined,
  options?: { focusReplyInput?: boolean; onOpen?: (targetId: string) => void },
): void {
  const { normalizedItemId, hasValidWorkItemId, targetId } =
    resolveWorkItemTarget(itemId, inboxId);
  if (!targetId) return;
  getPrefsActions().setRightPanelOpen(true);
  const workbench = getWorkbenchActions();
  workbench.setActiveTab('info');
  workbench.setInspectorTab('home');
  workbench.setBotDrill(null);
  workbench.selectInbox(null);
  if (hasValidWorkItemId) {
    workbench.selectItem(normalizedItemId);
  }
  options?.onOpen?.(targetId);
  if (options?.focusReplyInput && typeof window !== 'undefined') {
    window.requestAnimationFrame(() => {
      window.requestAnimationFrame(() => {
        const replyInput = document.querySelector<HTMLTextAreaElement>(
          '[data-testid="item-reply-textarea"]',
        );
        replyInput?.focus();
      });
    });
  }
}

export interface NeedsYouInlinePromptProps {
  /** 关联的真实 WorkItem ID（`witem_...` / `item-...`）；点击 100% 打开右栏 `ItemDetailView`。 */
  itemId?: string | null;
  /** 关联的收件箱项 ID（`inb_...`，仅用于 DOM 属性与回调追溯，绝不打开独立 Inbox 详情）。 */
  inboxId?: string | null;
  title: string;
  /** 已答复态：永久原位收敛为安静单行记录，绝不凭空消失。 */
  resolvedAnswer?: string | null;
  /** 四态互斥语义（`pending` / `answered` / `superseded` / `voided`），严禁将取代/作废误标为已答复。 */
  semanticState?: ChoiceSemanticState;
  /** 当前右栏是否正聚焦该项。 */
  active?: boolean;
  /** 点击整行打开右栏工作项详情后的回调，参数为打开的 WorkItem ID（或兜底 inboxId）。 */
  onOpen?: (targetId: string) => void;
}

/**
 * 对话流 `Needs you` 极简单行提示条（四态解耦，严格遵循视觉规范 §2）：
 * - `pending`：`36–38px` 轻中性底色整行可点按钮，左 `7px` 暖琥珀实心圆点 + 无胶囊暖琥珀粗体 `Needs you`
 *   + 单行截断标题 + 右 `ArrowUpRight`；严禁大面积琥珀铺底；
 * - `answered`：`32–34px` 安静中性底色整行可点按钮，`✓ 已答复 · <标题> → <答案>` + 右 `ArrowUpRight`；
 * - `superseded`：收敛为无框弱化单行折叠条 `▸ 1 条旧提问已被取代`；
 * - `voided`：无框极弱单行 `⊘ 已作废 · <标题>`，点击仍可在右栏查看详情。
 */
export function NeedsYouInlinePrompt({
  itemId = null,
  inboxId = null,
  title,
  resolvedAnswer = null,
  semanticState,
  active = false,
  onOpen,
}: NeedsYouInlinePromptProps) {
  const { pick } = useI18n();
  const { normalizedItemId, hasValidWorkItemId, normalizedInboxId, targetId } =
    resolveWorkItemTarget(itemId, inboxId);

  const effectiveState: ChoiceSemanticState =
    semanticState ?? (resolvedAnswer ? 'answered' : 'pending');

  const handleOpen = () => {
    openWorkItemDetailInSidebar(itemId, inboxId, { onOpen });
  };

  if (effectiveState === 'superseded') {
    return (
      <SupersededChoicesFoldRow
        items={[
          {
            id: normalizedInboxId || normalizedItemId || title,
            itemId,
            inboxId,
            title,
            state: 'superseded',
          },
        ]}
        onOpen={onOpen}
      />
    );
  }

  if (effectiveState === 'voided') {
    const voidedLabel = pick({ zh: '已作废', en: 'Voided' });
    return (
      <button
        type="button"
        disabled={!targetId}
        data-testid="needs-you-inline-voided"
        data-item-id={hasValidWorkItemId ? normalizedItemId : undefined}
        data-inbox-id={normalizedInboxId || undefined}
        onClick={handleOpen}
        className="ello-press-subtle -ml-1 inline-flex h-[26px] max-w-full cursor-pointer items-center gap-1.5 rounded-[6px] px-1.5 text-left text-[12px] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default"
      >
        <CircleSlash aria-hidden className="size-[13px] shrink-0" />
        <span title={`${voidedLabel} · ${title}`} className="min-w-0 truncate">
          {voidedLabel} · {title}
        </span>
      </button>
    );
  }

  if (effectiveState === 'answered' && resolvedAnswer) {
    const answeredLabel = pick({ zh: '已答复', en: 'Answered' });
    return (
      <button
        type="button"
        disabled={!targetId}
        data-testid="needs-you-inline-resolved"
        data-item-id={hasValidWorkItemId ? normalizedItemId : undefined}
        data-inbox-id={normalizedInboxId || undefined}
        data-active={active ? 'true' : undefined}
        aria-current={active ? 'true' : undefined}
        onClick={handleOpen}
        className={cn(
          'group ello-enter-morph flex h-[32px] w-full cursor-pointer items-center gap-2 rounded-[8px] border px-3 text-left transition-[background-color,border-color,transform] duration-[140ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.992] disabled:cursor-default',
          active
            ? 'border-foreground/15 bg-foreground/[0.05]'
            : 'border-transparent bg-foreground/[0.025] hover:bg-foreground/[0.05]',
        )}
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-[var(--success)]"
          strokeWidth={2.4}
        />
        <span
          title={`${answeredLabel} · ${title} → ${resolvedAnswer}`}
          className="min-w-0 flex-1 truncate text-[12.5px] text-muted-foreground"
        >
          {answeredLabel} · {title} →{' '}
          <span className="font-medium text-foreground">{resolvedAnswer}</span>
        </span>
        <ArrowUpRight
          aria-hidden
          className={cn(
            'size-3.5 shrink-0 transition-colors duration-[140ms]',
            active
              ? 'text-foreground'
              : 'text-muted-foreground/65 group-hover:text-foreground',
          )}
        />
      </button>
    );
  }

  return (
    <button
      type="button"
      disabled={!targetId}
      data-testid="needs-you-inline-prompt"
      data-item-id={hasValidWorkItemId ? normalizedItemId : undefined}
      data-inbox-id={normalizedInboxId || undefined}
      data-active={active ? 'true' : undefined}
      aria-current={active ? 'true' : undefined}
      onClick={handleOpen}
      className={cn(
        'group flex h-[36px] w-full cursor-pointer items-center gap-2.5 rounded-[8px] border px-3.5 text-left transition-[background-color,border-color,transform] duration-[140ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.992] disabled:cursor-default',
        active
          ? 'border-foreground/20 bg-accent dark:border-foreground/16'
          : 'border-border/80 bg-muted hover:bg-accent dark:border-transparent dark:bg-secondary dark:hover:bg-accent',
      )}
    >
      <span
        aria-hidden
        className="size-[7px] shrink-0 rounded-full bg-[var(--warning-dot)]"
      />
      <span
        data-testid="needs-you-inline-label"
        className="shrink-0 text-[13px] font-semibold tracking-[-0.005em] whitespace-nowrap text-[var(--warning)]"
      >
        Needs you
      </span>
      <span
        title={title}
        className="min-w-0 flex-1 truncate text-[13px] font-[450] text-foreground/90"
      >
        {title}
      </span>
      <ArrowUpRight
        aria-hidden
        className={cn(
          'size-3.5 shrink-0 transition-colors duration-[140ms]',
          active
            ? 'text-foreground'
            : 'text-muted-foreground/75 group-hover:text-foreground',
        )}
      />
    </button>
  );
}

export interface SupersededChoiceEntry {
  id: string;
  itemId?: string | null;
  inboxId?: string | null;
  title: string;
  state: 'superseded' | 'voided';
}

export interface SupersededChoicesFoldRowProps {
  items: readonly SupersededChoiceEntry[];
  defaultOpen?: boolean;
  onOpen?: (targetId: string) => void;
}

/**
 * 主对话流连续 `superseded` / `voided` 历史旧提问折叠摘要行：
 * - 单条 `voided` 直出无框弱化单行 `⊘ 已作废 · <问题>`；
 * - 单条或多条 `superseded`（或混合取代/作废）收敛为 1 行无框极弱折叠按钮，
 *   点击经 `CollapsibleRegion`（CSS Grid `0fr -> 1fr`）原地展开无卡片边框的 `24px` 紧凑明细列表。
 */
export function SupersededChoicesFoldRow({
  items,
  defaultOpen = false,
  onOpen,
}: SupersededChoicesFoldRowProps) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const regionId = useId();

  if (items.length === 0) return null;

  if (items.length === 1 && items[0]?.state === 'voided') {
    const entry = items[0];
    return (
      <NeedsYouInlinePrompt
        itemId={entry.itemId}
        inboxId={entry.inboxId ?? entry.id}
        title={entry.title}
        semanticState="voided"
        onOpen={onOpen}
      />
    );
  }

  const count = items.length;
  const hasVoided = items.some((entry) => entry.state === 'voided');
  const hasSuperseded = items.some((entry) => entry.state === 'superseded');
  const summaryLabel =
    hasVoided && hasSuperseded
      ? pick({
          zh: `${String(count)} 条旧提问已取代或作废`,
          en: `${String(count)} superseded or voided questions`,
        })
      : hasVoided
        ? pick({
            zh: `${String(count)} 条旧提问已作废`,
            en: `${String(count)} voided questions`,
          })
        : pick({
            zh: `${String(count)} 条旧提问已被取代`,
            en:
              count === 1
                ? '1 superseded question'
                : `${String(count)} superseded questions`,
          });

  return (
    <div data-testid="needs-you-superseded-group" className="flex flex-col">
      <button
        type="button"
        data-testid="needs-you-superseded-fold"
        aria-expanded={open}
        aria-controls={regionId}
        onClick={() => {
          setOpen((prev) => !prev);
        }}
        className="ello-press-subtle -ml-1 inline-flex h-[26px] w-fit max-w-full cursor-pointer items-center gap-1.5 rounded-[6px] px-1.5 text-left text-[12px] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-[12px] shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
            open && 'rotate-90',
          )}
        />
        <span className="truncate">{summaryLabel}</span>
      </button>

      <CollapsibleRegion id={regionId} open={open} slot="superseded-choices">
        <div
          data-testid="needs-you-superseded-list"
          className="mt-0.5 ml-3 flex flex-col gap-0.5 border-l border-border pl-2.5"
        >
          {items.map((entry) => {
            const { targetId } = resolveWorkItemTarget(
              entry.itemId,
              entry.inboxId ?? entry.id,
            );
            const prefix =
              entry.state === 'voided'
                ? pick({ zh: '已作废', en: 'Voided' })
                : pick({ zh: '已取代', en: 'Superseded' });
            return (
              <button
                key={entry.id}
                type="button"
                disabled={!targetId}
                onClick={() => {
                  openWorkItemDetailInSidebar(
                    entry.itemId,
                    entry.inboxId ?? entry.id,
                    { onOpen },
                  );
                }}
                className="flex min-h-[24px] w-full cursor-pointer items-center gap-1.5 rounded-[5px] px-1.5 text-left text-[12px] text-muted-foreground transition-colors hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default"
              >
                {entry.state === 'voided' ? (
                  <CircleSlash aria-hidden className="size-3 shrink-0" />
                ) : (
                  <CornerUpRight aria-hidden className="size-3 shrink-0" />
                )}
                <span className="shrink-0">{prefix} ·</span>
                <span className="min-w-0 flex-1 truncate">{entry.title}</span>
              </button>
            );
          })}
        </div>
      </CollapsibleRegion>
    </div>
  );
}

export interface DockedNeedsYouItem {
  id: string;
  itemId: string | null;
  title: string;
}

export interface NeedsYouComposerDockStripProps {
  items: readonly DockedNeedsYouItem[];
  onOpen?: (targetId: string) => void;
}

/**
 * 会话执行中（`running === true`）专属低干扰吸底 `Needs you` 轻提示条：
 * - 固定挂载在 Composer 顶部（`ComposerQueueBar` 上方），高度 `34px`，纯中性 `bg-card` + `border-b border-border/80`，严禁大面积琥珀铺底；
 * - 点击整条一键打开右栏 `ItemDetailView` 并自动聚焦底部回复输入框。
 */
export function NeedsYouComposerDockStrip({
  items,
  onOpen,
}: NeedsYouComposerDockStripProps) {
  const { pick } = useI18n();
  const primary = items[0];
  if (!primary) return null;

  const extraCount = items.length - 1;
  const { targetId } = resolveWorkItemTarget(primary.itemId, primary.id);

  return (
    <button
      type="button"
      disabled={!targetId}
      data-testid="needs-you-composer-dock-strip"
      data-item-id={primary.itemId ?? undefined}
      data-inbox-id={primary.id}
      onClick={() => {
        openWorkItemDetailInSidebar(primary.itemId, primary.id, {
          focusReplyInput: true,
          onOpen,
        });
      }}
      className="group flex h-[34px] w-full cursor-pointer items-center gap-2 border-b border-border/80 bg-card px-3 text-left transition-colors duration-[140ms] hover:bg-accent/45 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring disabled:cursor-default"
    >
      <span
        aria-hidden
        className="size-[7px] shrink-0 rounded-full bg-[var(--warning-dot)]"
      />
      <span className="shrink-0 text-[12.5px] font-semibold tracking-[-0.005em] whitespace-nowrap text-[var(--warning)]">
        Needs you
      </span>
      <span
        title={primary.title}
        className="min-w-0 flex-1 truncate text-[12.5px] font-[450] text-foreground/90"
      >
        {primary.title}
      </span>
      {extraCount > 0 && (
        <span
          data-testid="needs-you-dock-extra-count"
          className="shrink-0 font-mono text-[11px] font-medium text-muted-foreground tabular-nums"
        >
          +{extraCount}
        </span>
      )}
      <span className="inline-flex shrink-0 items-center gap-1 text-[12px] text-muted-foreground transition-colors group-hover:text-foreground">
        <span>{pick({ zh: '去作答', en: 'Answer' })}</span>
        <ArrowUpRight aria-hidden className="size-3 shrink-0" />
      </span>
    </button>
  );
}
