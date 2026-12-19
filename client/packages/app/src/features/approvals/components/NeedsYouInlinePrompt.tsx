import { ArrowUpRight, Check } from 'lucide-react';

import { useI18n } from '@/hooks/use-i18n';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

export interface NeedsYouInlinePromptProps {
  /** 关联的真实 WorkItem ID（`witem_...` / `item-...`）；存在时打开右栏 `ItemDetailView`。 */
  itemId?: string | null;
  /** 独立 `ello ask` 收件箱项 ID（`inb_...`）；无有效 WorkItem ID 时打开右栏 `InboxDecisionDetail`。 */
  inboxId?: string | null;
  title: string;
  /** 已答复态：永久原位收敛为安静单行记录，绝不凭空消失。 */
  resolvedAnswer?: string | null;
  /** 当前右栏是否正聚焦该项。 */
  active?: boolean;
  /** 点击整行打开右栏详情后的回调，参数为打开的目标 ID（`linkedItemId` 或 `inboxId`）。 */
  onOpen?: (targetId: string) => void;
}

/**
 * 对话流 `Needs you` 极简单行提示条（1:1 复原设计稿图 9）：
 * - 待决态：`38px` 轻中性底色整行可点按钮，左 `7px` 暖琥珀实心圆点 + 无胶囊暖琥珀粗体 `Needs you`
 *   + 单行截断标题 + 右 `ArrowUpRight`；严禁大面积琥珀铺底与内联单选表单；
 * - 已答复态：`34px` 安静中性底色整行可点按钮，`✓ 已答复 · <标题> → <答案>` + 右 `ArrowUpRight`，
 *   永久锚定于产生它的 Turn 位置，点击仍可在右栏回看决策记录。
 */
export function NeedsYouInlinePrompt({
  itemId = null,
  inboxId = null,
  title,
  resolvedAnswer = null,
  active = false,
  onOpen,
}: NeedsYouInlinePromptProps) {
  const { pick } = useI18n();
  const normalizedItemId = itemId?.trim() ?? '';
  const hasValidWorkItemId =
    normalizedItemId.length > 0 && !INBOX_ID_PREFIX_RE.test(normalizedItemId);
  const normalizedInboxId = inboxId?.trim() ?? '';
  const targetId = hasValidWorkItemId
    ? normalizedItemId
    : normalizedInboxId || null;

  const handleOpen = () => {
    if (!targetId) return;
    getPrefsActions().setRightPanelOpen(true);
    const workbench = getWorkbenchActions();
    workbench.setActiveTab('info');
    if (hasValidWorkItemId) {
      workbench.selectInbox(null);
      workbench.selectItem(normalizedItemId);
    } else {
      workbench.selectItem(null);
      workbench.selectInbox(normalizedInboxId);
    }
    onOpen?.(targetId);
  };

  if (resolvedAnswer) {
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
          'group ello-enter-morph flex h-[34px] w-full cursor-pointer items-center gap-2 rounded-[8px] border px-3 text-left transition-[background-color,border-color,transform] duration-[140ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.992] disabled:cursor-default',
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
        'group flex h-[38px] w-full cursor-pointer items-center gap-2.5 rounded-[8px] border px-3.5 text-left transition-[background-color,border-color,transform] duration-[140ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.992] disabled:cursor-default',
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
