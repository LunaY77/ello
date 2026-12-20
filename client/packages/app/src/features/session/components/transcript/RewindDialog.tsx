import {
  AlertCircle,
  FileText,
  History,
  Paperclip,
  RotateCcw,
} from 'lucide-react';
import { useId, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface RewindDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 将要回退并填回输入框的原消息正文。 */
  messageText: string;
  /** 原消息携带的附件数（图片 + 文件），用于向用户确认会一并回填。 */
  attachmentCount?: number;
  /** 此消息之后将被收起的对话步骤数。 */
  discardedCount: number;
  /** 服务端 / 活跃链计算的 `has_file_changes_after`；为 false 时智能禁用“同时还原文件”。 */
  hasFileChangesAfter: boolean;
  /** 当前会话是否正在运行；运行中禁止回退。 */
  running?: boolean;
  /** 正在提交回退请求，防连点重入。 */
  submitting?: boolean;
  /** 失败提示，保留弹窗与上下文供重试。 */
  error?: string | null;
  /** 用户确认回退：`revertFiles` 为 true 表示同时还原磁盘检查点，false 表示保留磁盘改动。 */
  onConfirm: (revertFiles: boolean) => void;
}

/**
 * 双模式安全 Rewind 弹窗（D4 / FE-P0-6）：
 * - 打开时键盘默认聚焦在 `Cancel`，防误操作；
 * - 提供三选一：`Cancel` / `Revert files too`（`hasFileChangesAfter === false` 时智能禁用并说明原因）
 *   / `Revert and keep changes`（回填原提示词与附件）；
 * - 明确提示时光倒流仅回退当前对话与（可选）工作区文件，不撤销已派发的跨 Bot 任务或已创建的工作项。
 */
export function RewindDialog({
  open,
  onOpenChange,
  messageText,
  attachmentCount = 0,
  discardedCount,
  hasFileChangesAfter,
  running = false,
  submitting = false,
  error = null,
  onConfirm,
}: RewindDialogProps) {
  const { t, pick } = useI18n();
  const cancelRef = useRef<HTMLButtonElement>(null);
  const revertHintId = useId();
  const [activeAction, setActiveAction] = useState<'revert' | 'keep' | null>(
    null,
  );

  const preview = messageText.trim();
  const actionsDisabled = submitting || running;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
        className="grid-cols-1 overflow-x-hidden sm:max-w-[460px]"
      >
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base font-semibold">
            <History aria-hidden className="size-4 text-muted-foreground" />
            <span>{t('rewind.title')}</span>
          </DialogTitle>
          <DialogDescription className="text-sm leading-relaxed">
            {t('rewind.desc', { count: Math.max(0, discardedCount) })}
          </DialogDescription>
        </DialogHeader>

        {(preview || attachmentCount > 0) && (
          <div className="rounded-lg border border-border bg-secondary/50 px-3 py-2.5 text-xs">
            {preview && (
              <p className="line-clamp-3 break-words whitespace-pre-wrap text-foreground">
                {preview}
              </p>
            )}
            {attachmentCount > 0 && (
              <div
                className={cn(
                  'flex items-center gap-1.5 text-2xs text-muted-foreground',
                  preview && 'mt-1.5 border-t border-border/70 pt-1.5',
                )}
              >
                <Paperclip aria-hidden className="size-3 shrink-0" />
                <span>
                  {t('rewind.attachmentsCount', { n: attachmentCount })}
                </span>
              </div>
            )}
          </div>
        )}

        {running && (
          <div
            role="status"
            className="flex items-start gap-2 rounded-lg border border-border bg-muted/60 px-3 py-2 text-xs text-muted-foreground"
          >
            <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span>{t('rewind.runningGuard')}</span>
          </div>
        )}

        {error && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          >
            <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span className="break-words">{error}</span>
          </div>
        )}

        <div className="space-y-2 text-xs text-muted-foreground">
          <div className="flex items-start gap-2">
            <FileText aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span>{t('rewind.keepChangesHint')}</span>
          </div>
          <div className="flex items-start gap-2">
            <RotateCcw aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span
              id={revertHintId}
              className={cn(!hasFileChangesAfter && 'text-muted-foreground/80')}
            >
              {hasFileChangesAfter
                ? t('rewind.revertFilesHint')
                : t('rewind.noFileChanges')}
            </span>
          </div>
          <div className="flex items-start gap-2">
            <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span data-testid="rewind-scope-boundary-hint">
              {pick({
                zh: '时光倒流仅回退当前对话与（可选）工作区文件，不会撤销已发出的跨 Bot 任务或已创建的工作项。',
                en: 'Rewind only rolls back this conversation and (optionally) workspace files; it does not undo already-dispatched cross-Bot tasks or created work items.',
              })}
            </span>
          </div>
        </div>

        <div className="flex flex-col-reverse gap-2 pt-1 sm:flex-row sm:items-center sm:justify-end">
          <Button
            ref={cancelRef}
            type="button"
            variant="outline"
            disabled={submitting}
            onClick={() => {
              onOpenChange(false);
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="outline"
            loading={submitting && activeAction === 'revert'}
            disabled={actionsDisabled || !hasFileChangesAfter}
            title={!hasFileChangesAfter ? t('rewind.noFileChanges') : undefined}
            aria-describedby={revertHintId}
            onClick={() => {
              setActiveAction('revert');
              onConfirm(true);
            }}
            className={cn(
              hasFileChangesAfter &&
                'border-destructive/45 text-destructive hover:bg-destructive/10 hover:text-destructive',
            )}
          >
            {t('rewind.revertFiles')}
          </Button>
          <Button
            type="button"
            variant="default"
            loading={submitting && activeAction !== 'revert'}
            disabled={actionsDisabled}
            onClick={() => {
              setActiveAction('keep');
              onConfirm(false);
            }}
          >
            {t('rewind.keepChanges')}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
