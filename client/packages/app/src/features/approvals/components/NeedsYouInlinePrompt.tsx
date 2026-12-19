import { Check } from 'lucide-react';

import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface NeedsYouInlinePromptProps {
  itemId: string;
  title: string;
  /** 已答复态：永久内联收拢为安静单行记录，绝不凭空消失。 */
  resolvedAnswer?: string | null;
  /** 当前右栏是否正聚焦该 item。 */
  active?: boolean;
  /** 点击 Open / View 定位右栏对应 ItemDetail（宽屏打开右栏，窄屏 <768px 唤起右滑 Sheet）。 */
  onOpen?: (itemId: string) => void;
}

/**
 * C20 R5.6：对话流 `NeedsYou` 极简单行提示条（`NeedsYouInlinePrompt`）。
 * - 待决态：`[Needs you]`（`h-[20px]` 暖琥珀微标）+ 单行截断问题标题 + 极简中性 `Open` 钮；
 * - 点击 `Open` 联动右栏 `items` Tab 并选中该 `itemId`（`< 768px` 自动唤起右滑 Sheet 抽屉）；
 * - 已答复态：永久内联收敛为安静单行记录（`✓ 已答复 · <问题标题> → <所选答案>` + 右侧 `View` 轻钮）。
 */
export function NeedsYouInlinePrompt({
  itemId,
  title,
  resolvedAnswer = null,
  active = false,
  onOpen,
}: NeedsYouInlinePromptProps) {
  const normalizedItemId = itemId.trim();
  const hasValidWorkItemId =
    normalizedItemId.length > 0 && !/^inb[_-]/i.test(normalizedItemId);

  const handleOpen = () => {
    if (!hasValidWorkItemId) return;
    getPrefsActions().setRightPanelOpen(true);
    getWorkbenchActions().setActiveTab('items');
    getWorkbenchActions().selectItem(normalizedItemId);
    onOpen?.(normalizedItemId);
  };

  if (resolvedAnswer) {
    return (
      <div
        data-testid="needs-you-inline-resolved"
        data-item-id={itemId}
        className="ello-enter-morph flex min-h-[30px] items-center gap-2 rounded-[7px] px-2 py-1 text-[12.5px] text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.03]"
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-[var(--success)]"
          strokeWidth={2.2}
        />
        <span className="min-w-0 flex-1 truncate">
          已答复 · {title} →{' '}
          <span className="font-medium text-foreground">{resolvedAnswer}</span>
        </span>
        <button
          type="button"
          data-testid="needs-you-inline-view-btn"
          onClick={handleOpen}
          className="ello-press ml-auto inline-flex h-[22px] shrink-0 items-center rounded-[6px] border border-border bg-secondary px-2 text-[11px] font-medium text-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
        >
          View
        </button>
      </div>
    );
  }

  return (
    <div
      data-testid="needs-you-inline-prompt"
      data-item-id={itemId}
      className={cn(
        'flex min-h-[34px] items-center gap-2.5 rounded-[8px] border border-transparent bg-transparent px-2.5 py-1.5 transition-colors duration-[120ms] hover:bg-foreground/[0.03]',
        active && 'border-border bg-foreground/[0.03]',
      )}
    >
      <span
        data-testid="needs-you-inline-pill"
        className="inline-flex h-[20px] shrink-0 items-center rounded-full bg-[var(--warning-surface)] px-2 text-[11.5px] font-semibold whitespace-nowrap text-[var(--warning)]"
      >
        Needs you
      </span>
      <span
        title={title}
        className="min-w-0 flex-1 truncate text-[13px] text-foreground/90"
      >
        {title}
      </span>
      <button
        type="button"
        data-testid="needs-you-inline-open-btn"
        onClick={handleOpen}
        className="ello-press inline-flex h-[24px] shrink-0 items-center rounded-[6px] border border-border bg-secondary px-2.5 text-[12px] font-medium text-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
      >
        Open
      </button>
    </div>
  );
}
