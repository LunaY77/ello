/**
 * `/btw` 旁问面板组件（`SideQuestionPane`）。
 *
 * 视觉与行为规范（对齐设计定稿 §3.4 与 `assets/10-side-question-light.png` / `10-side-question-dark.png`）：
 * 1. 使用 `--paper-inset` 轻底色与主会话 `--paper` 形成克制区分，内部顶栏底线与输入框描边采用 `border-foreground/12`
 *    确保明暗双主题清晰分隔；
 * 2. 顶部操作区保持单行紧凑不折行，提供「转成会话」「带回结论」与可选关闭按钮（在分屏标签格承载时通过
 *    `hideCloseButton` 隐藏内部 `×` 避免双重关闭钮）；
 * 3. 当旁问处于回复中（`streaming`）或后端返回 409 冲突（`mergeBlockedReason === 'conflict_409'`）时禁用「带回结论」
 *    并以自然中文/英文同行提示，不向用户暴露 `409` / `merge` 等技术术语；进入 `merged` / `promoted` 终态时自动屏蔽残留冲突提示；
 * 4. 支持就地继续追问（`Enter` 发送、`Shift+Enter` 换行，遵循 IME 组合输入保护）。
 */

import {
  AlertCircle,
  ArrowUp,
  ArrowUpRight,
  Check,
  MessageCircleQuestion,
  RotateCcw,
  Square,
  X,
} from 'lucide-react';
import { useId, useState, type ReactNode } from 'react';

import {
  SPLIT_WORKBENCH_COPY,
  type SideQuestionMergeBlockReason,
  type SideQuestionMessage,
  type SideQuestionStatus,
} from './split-workbench-types';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { LocalizedText } from '@/lib/i18n';
import { cn } from '@/utils/cn';

export interface SideQuestionPaneProps {
  /** 旁问问题标题（可选，供独立渲染或无障碍区域标识使用）。 */
  title?: string | LocalizedText;
  /** 旁问对话消息列表。 */
  messages: readonly SideQuestionMessage[];
  /** 当前旁问状态。 */
  status: SideQuestionStatus;
  /** 显式阻断「带回结论」的原因（如后端 `409 Conflict`）；`status === 'streaming'` 时自动阻断，终态自动忽略。 */
  mergeBlockedReason?: SideQuestionMergeBlockReason | null;
  /** 是否正在执行带回/转会话异步提交。 */
  merging?: boolean;
  promoting?: boolean;
  /** 点击「带回结论」回调。 */
  onMergeConclusion?: () => void;
  /** 点击「转成会话」回调。 */
  onPromote?: () => void;
  /** 已转成会话后，点击打开目标独立会话的回调。 */
  onOpenPromotedSession?: () => void;
  /** 点击顶部操作区关闭按钮回调。 */
  onClose?: () => void;
  /** 在底部输入框发送追问消息回调。 */
  onSendMessage?: (text: string) => void;
  /** 可选内联审批或附加流内节点（如实时命令授权卡）。 */
  inlineSlot?: ReactNode;
  /** 可选错误提示文案与重试回调。 */
  errorMessage?: string | null;
  onRetry?: () => void;
  /** 可选运行中停止回调。 */
  onStop?: () => void;
  /** 隐藏顶部操作区自带关闭钮（分屏标签格承载时传入，保留标签头单一关闭入口）。 */
  hideCloseButton?: boolean;
  className?: string;
}

/**
 * `/btw` 旁问面板主体：独立于主会话运行，提供「转成会话」「带回结论」与关闭三种去处。
 */
export function SideQuestionPane({
  title,
  messages,
  status,
  mergeBlockedReason = null,
  merging = false,
  promoting = false,
  onMergeConclusion,
  onPromote,
  onOpenPromotedSession,
  onClose,
  onSendMessage,
  inlineSlot,
  errorMessage = null,
  onRetry,
  onStop,
  hideCloseButton = false,
  className,
}: SideQuestionPaneProps) {
  const { pick } = useI18n();
  const statusId = useId();
  const [draft, setDraft] = useState('');

  const isStreaming = status === 'streaming';
  const isMerged = status === 'merged';
  const isPromoted = status === 'promoted';
  const hasAssistantAnswer = messages.some((msg) => msg.role === 'assistant');

  // 已进入终态（merged / promoted）时自动屏蔽上层可能残留的冲突提示。
  const effectiveBlockReason: SideQuestionMergeBlockReason | null =
    isMerged || isPromoted
      ? null
      : isStreaming
        ? 'streaming'
        : mergeBlockedReason;

  const mergeDisabled =
    isStreaming ||
    isMerged ||
    isPromoted ||
    merging ||
    promoting ||
    effectiveBlockReason !== null ||
    !hasAssistantAnswer;

  const promoteDisabled =
    isStreaming || isPromoted || promoting || merging || messages.length === 0;

  const mergeDisabledReasonText =
    effectiveBlockReason === 'conflict_409'
      ? pick(SPLIT_WORKBENCH_COPY.sideQuestionConflict409Hint)
      : effectiveBlockReason === 'streaming'
        ? pick(SPLIT_WORKBENCH_COPY.sideQuestionStreamingHint)
        : null;

  const submitDraft = () => {
    const trimmed = draft.trim();
    if (!trimmed || isStreaming || isPromoted || !onSendMessage) return;
    setDraft('');
    onSendMessage(trimmed);
  };

  const regionLabel = title
    ? `${pick(SPLIT_WORKBENCH_COPY.sideQuestionRegion)}: ${pick(title)}`
    : pick(SPLIT_WORKBENCH_COPY.sideQuestionRegion);

  const mergeButton = (
    <Button
      type="button"
      size="sm"
      variant="default"
      disabled={mergeDisabled}
      loading={merging}
      data-testid="side-question-merge-btn"
      aria-describedby={mergeDisabledReasonText ? statusId : undefined}
      onClick={() => {
        onMergeConclusion?.();
      }}
    >
      {pick(SPLIT_WORKBENCH_COPY.sideQuestionMerge)}
    </Button>
  );

  return (
    <section
      aria-label={regionLabel}
      data-testid="side-question-pane"
      data-status={status}
      className={cn(
        'flex h-full min-h-0 flex-col bg-paper-inset text-foreground',
        className,
      )}
    >
      {/* 顶部操作区：单行不折行，左侧克制状态提示，右侧「转成会话」「带回结论」与可选关闭 */}
      <div className="flex flex-nowrap items-center justify-end gap-2 border-b border-foreground/12 px-3.5 py-2">
        <div
          id={statusId}
          role={effectiveBlockReason === 'conflict_409' ? 'alert' : 'status'}
          className="mr-auto flex min-w-0 items-center gap-1.5 text-xs"
        >
          {effectiveBlockReason === 'streaming' ? (
            <span
              data-testid="side-question-streaming-hint"
              className="inline-flex min-w-0 items-center gap-1.5 text-running"
            >
              <Breathing />
              <span className="truncate">
                {pick(SPLIT_WORKBENCH_COPY.sideQuestionStreamingHint)}
              </span>
            </span>
          ) : effectiveBlockReason === 'conflict_409' ? (
            <span
              data-testid="side-question-conflict-hint"
              className="inline-flex min-w-0 items-center gap-1.5 text-destructive"
            >
              <AlertCircle aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="truncate">
                {pick(SPLIT_WORKBENCH_COPY.sideQuestionConflict409Hint)}
              </span>
            </span>
          ) : isMerged ? (
            <span
              data-testid="side-question-merged-notice"
              className="inline-flex min-w-0 items-center gap-1.5 text-success"
            >
              <Check aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="truncate">
                {pick(SPLIT_WORKBENCH_COPY.sideQuestionMergedNotice)}
              </span>
            </span>
          ) : isPromoted ? (
            <span
              data-testid="side-question-promoted-notice"
              className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground"
            >
              <ArrowUpRight aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="truncate">
                {pick(SPLIT_WORKBENCH_COPY.sideQuestionPromotedNotice)}
              </span>
            </span>
          ) : null}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {isPromoted && onOpenPromotedSession ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              data-testid="side-question-open-promoted-btn"
              onClick={onOpenPromotedSession}
            >
              <span>{pick(SPLIT_WORKBENCH_COPY.sideQuestionOpenPromoted)}</span>
              <ArrowUpRight aria-hidden="true" className="size-3.5" />
            </Button>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={promoteDisabled}
              loading={promoting}
              data-testid="side-question-promote-btn"
              onClick={() => {
                onPromote?.();
              }}
            >
              {pick(SPLIT_WORKBENCH_COPY.sideQuestionPromote)}
            </Button>
          )}

          {mergeDisabledReasonText ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <span className="inline-flex">{mergeButton}</span>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                {mergeDisabledReasonText}
              </TooltipContent>
            </Tooltip>
          ) : (
            mergeButton
          )}

          {!hideCloseButton && onClose ? (
            <Button
              type="button"
              size="icon-sm"
              variant="ghost"
              data-testid="side-question-close-btn"
              aria-label={pick(SPLIT_WORKBENCH_COPY.sideQuestionClose)}
              onClick={onClose}
            >
              <X aria-hidden="true" className="size-3.5" />
            </Button>
          ) : null}
        </div>
      </div>

      {/* 旁问记录流 */}
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        <div className="mx-auto flex w-full max-w-[min(64ch,100%)] flex-col gap-3.5">
          {messages.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-center text-sm text-muted-foreground">
              <MessageCircleQuestion
                aria-hidden="true"
                className="size-5 text-muted-foreground"
              />
              <span>{pick(SPLIT_WORKBENCH_COPY.sideQuestionEmpty)}</span>
            </div>
          ) : (
            messages.map((message) => {
              const body = pick(message.content);
              if (message.role === 'user') {
                return (
                  <div
                    key={message.id}
                    className="ml-auto max-w-[85%] rounded-xl rounded-br-xs border border-foreground/12 bg-paper px-3.5 py-2 text-sm leading-relaxed text-foreground"
                  >
                    {body}
                  </div>
                );
              }
              return (
                <div
                  key={message.id}
                  className="text-sm leading-relaxed whitespace-pre-wrap text-foreground"
                >
                  {body}
                </div>
              );
            })
          )}

          {inlineSlot}

          {errorMessage ? (
            <div
              role="alert"
              data-testid="side-question-error"
              className="flex items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-paper px-3 py-2 text-xs text-destructive"
            >
              <span className="min-w-0 flex-1 break-words">{errorMessage}</span>
              {onRetry ? (
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={onRetry}
                >
                  <RotateCcw aria-hidden="true" className="size-3" />
                  <span>{pick({ zh: '重试', en: 'Retry' })}</span>
                </Button>
              ) : null}
            </div>
          ) : null}

          {isStreaming ? (
            <div
              role="status"
              aria-label={pick(SPLIT_WORKBENCH_COPY.sideQuestionReplying)}
              className="inline-flex items-center gap-2 py-1 text-xs text-muted-foreground"
            >
              <Breathing />
              <span>{pick(SPLIT_WORKBENCH_COPY.sideQuestionReplying)}</span>
            </div>
          ) : null}
        </div>
      </div>

      {/* 底部轻输入条 */}
      <div className="shrink-0 px-4 pb-3.5">
        <div className="mx-auto flex w-full max-w-[min(64ch,100%)] items-end gap-2 rounded-[var(--radius-paper)] border border-foreground/12 bg-paper px-3 py-2 shadow-[var(--paper-lift)] focus-within:border-ring">
          <textarea
            rows={1}
            value={draft}
            disabled={isStreaming || isPromoted}
            data-testid="side-question-input"
            aria-label={pick(SPLIT_WORKBENCH_COPY.sideQuestionInputLabel)}
            placeholder={pick(SPLIT_WORKBENCH_COPY.sideQuestionPlaceholder)}
            onChange={(event) => {
              setDraft(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                event.key === 'Enter' &&
                !event.shiftKey &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                submitDraft();
              }
            }}
            className="max-h-32 min-w-0 flex-1 resize-none bg-transparent py-1 text-sm leading-5 text-foreground outline-none placeholder:text-muted-faint disabled:opacity-50"
          />
          {isStreaming && onStop ? (
            <Button
              type="button"
              size="icon-sm"
              variant="outline"
              data-testid="side-question-stop-btn"
              aria-label={pick({ zh: '停止回复', en: 'Stop reply' })}
              onClick={onStop}
            >
              <Square aria-hidden="true" className="size-3 fill-current" />
            </Button>
          ) : (
            <Button
              type="button"
              size="icon-sm"
              variant="default"
              disabled={
                !draft.trim() || isStreaming || isPromoted || !onSendMessage
              }
              aria-label={pick(SPLIT_WORKBENCH_COPY.sideQuestionSend)}
              onClick={submitDraft}
            >
              <ArrowUp aria-hidden="true" className="size-3.5" />
            </Button>
          )}
        </div>
      </div>
    </section>
  );
}
