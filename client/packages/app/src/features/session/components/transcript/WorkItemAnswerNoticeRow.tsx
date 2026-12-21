import { Check, MessageSquare } from 'lucide-react';
import { memo } from 'react';

import type { WorkItemNoticeStep } from '../../model/step-types';

import { useI18n } from '@/hooks/use-i18n';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

function openWorkItemFromNotice(workItemId: string): void {
  getPrefsActions().setRightPanelOpen(true);
  const wb = getWorkbenchActions();
  wb.setActiveTab('info');
  wb.setInspectorTab('home');
  wb.setBotDrill(null);
  wb.selectInbox(null);
  wb.selectItem(workItemId);
}

/**
 * 会话流工作项唤醒无框单行回执（1:1 对齐 Orca 单行回执风格）：
 * - `ask_answered`：`✓ 已回答 <问题单行截断…>` / `✓ Answered <question…>`，
 *   字号 13px、`text-muted-foreground`（满足 WCAG AA 对比度），悬停 `title` 展示完整「问题 → 回答」，
 *   点击整行若有 `workItemId` 直接打开右栏工作项详情；
 * - `comment`：隐藏底层 `[work_item_comment] item=...` 调试报文头，展示干净紧凑的工作项留言与附件提示。
 */
export const WorkItemAnswerNoticeRow = memo(function WorkItemAnswerNoticeRow({
  step,
}: {
  step: WorkItemNoticeStep;
}) {
  const { pick } = useI18n();
  const workItemId = step.workItemId?.trim() || null;

  if (step.variant === 'ask_answered') {
    const prefix = pick({ zh: '已回答', en: 'Answered' });
    const questionText =
      step.question?.trim() ||
      step.workItemTitle?.trim() ||
      pick({ zh: '工作项提问', en: 'work item question' });
    const hoverTitle = step.answerSummary
      ? `${questionText} → ${step.answerSummary}`
      : questionText;

    const inner = (
      <>
        <Check aria-hidden className="size-3.5 shrink-0" strokeWidth={2.2} />
        <span className="shrink-0">{prefix}</span>
        <span className="min-w-0 truncate">{questionText}</span>
      </>
    );

    const baseClass =
      'inline-flex max-w-full min-w-0 items-center gap-1.5 py-0.5 text-left text-[13px] leading-[1.45] text-muted-foreground';

    if (workItemId) {
      return (
        <div
          data-step-key={step.key}
          data-testid="work-item-ask-answered-notice"
          data-work-item-id={workItemId}
          className="flex min-w-0"
        >
          <button
            type="button"
            title={hoverTitle}
            onClick={() => {
              openWorkItemFromNotice(workItemId);
            }}
            className={cn(
              baseClass,
              'cursor-pointer rounded-[5px] transition-colors duration-[120ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
            )}
          >
            {inner}
          </button>
        </div>
      );
    }

    return (
      <div
        data-step-key={step.key}
        data-testid="work-item-ask-answered-notice"
        title={hoverTitle}
        className={baseClass}
      >
        {inner}
      </div>
    );
  }

  // variant === 'comment'
  const prefix = pick({ zh: '工作项留言', en: 'Work item comment' });
  const bodySingleLine = step.commentBody
    ? step.commentBody.replace(/\s+/g, ' ').trim()
    : '';
  const attachmentHint =
    step.attachments.length > 0
      ? pick({
          zh: `附件 ${String(step.attachments.length)} 个（${step.attachments.join(', ')}）`,
          en: `${String(step.attachments.length)} attachment${step.attachments.length > 1 ? 's' : ''} (${step.attachments.join(', ')})`,
        })
      : '';
  const displayText =
    bodySingleLine && attachmentHint
      ? `${bodySingleLine} · ${attachmentHint}`
      : bodySingleLine ||
        attachmentHint ||
        step.workItemTitle?.trim() ||
        pick({ zh: '收到新留言', en: 'New comment' });

  const hoverParts: string[] = [];
  if (step.workItemTitle) hoverParts.push(step.workItemTitle);
  if (step.commentBody) hoverParts.push(step.commentBody);
  if (attachmentHint) hoverParts.push(attachmentHint);
  const hoverTitle = hoverParts.join(' · ') || displayText;

  const inner = (
    <>
      <MessageSquare
        aria-hidden
        className="size-3.5 shrink-0"
        strokeWidth={1.9}
      />
      <span className="shrink-0">{prefix}</span>
      <span aria-hidden className="shrink-0">
        ·
      </span>
      <span className="min-w-0 truncate">{displayText}</span>
    </>
  );

  const baseClass =
    'inline-flex max-w-full min-w-0 items-center gap-1.5 py-0.5 text-left text-[13px] leading-[1.45] text-muted-foreground';

  if (workItemId) {
    return (
      <div
        data-step-key={step.key}
        data-testid="work-item-comment-notice"
        data-work-item-id={workItemId}
        className="flex min-w-0"
      >
        <button
          type="button"
          title={hoverTitle}
          onClick={() => {
            openWorkItemFromNotice(workItemId);
          }}
          className={cn(
            baseClass,
            'cursor-pointer rounded-[5px] transition-colors duration-[120ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
          )}
        >
          {inner}
        </button>
      </div>
    );
  }

  return (
    <div
      data-step-key={step.key}
      data-testid="work-item-comment-notice"
      title={hoverTitle}
      className={baseClass}
    >
      {inner}
    </div>
  );
});
