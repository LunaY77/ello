import { useQueryClient } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { cleanBotName } from './command-stage-helpers';

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  invalidateWorkItemQueries,
  useBots,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';

export interface NewWorkItemDialogProps {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly onCreated?: (itemId: string) => void;
}

/**
 * 全局指挥舞台顶栏「+ 新建任务」弹窗：
 * - 直连 `POST /v1/items` 创建扁平 `WorkItem`；
 * - 标题为空时提交按钮置灰禁用，主责 Bot 下拉仅展示纯名（零 `@` 前缀）。
 */
export function NewWorkItemDialog({
  open,
  onOpenChange,
  onCreated,
}: NewWorkItemDialogProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots } = useBots({ include_paused: false });

  const activeBots = useMemo(
    () => bots.filter((b) => !b.archived_at && !b.paused),
    [bots],
  );
  const defaultOwnerId = activeBots[0]?.id ?? '';

  const [title, setTitle] = useState('');
  const [ownerBotId, setOwnerBotId] = useState(defaultOwnerId);
  const [doneMeans, setDoneMeans] = useState('');
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const titleInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    setTitle('');
    setDoneMeans('');
    setDescription('');
    setOwnerBotId((prev) =>
      prev && activeBots.some((b) => b.id === prev) ? prev : defaultOwnerId,
    );
    requestAnimationFrame(() => {
      titleInputRef.current?.focus();
    });
  }, [activeBots, defaultOwnerId, open]);

  const effectiveOwnerId = ownerBotId || defaultOwnerId;
  const canSubmit =
    Boolean(shell) &&
    !submitting &&
    title.trim().length > 0 &&
    effectiveOwnerId.length > 0;

  const handleSubmit = async () => {
    if (!canSubmit || !shell) return;
    setSubmitting(true);
    try {
      const created = await shell.api.createWorkItem({
        title: title.trim(),
        owner_bot_id: effectiveOwnerId,
        done_means: doneMeans.trim(),
        description: description.trim(),
        status: 'in_progress',
      });
      invalidateWorkItemQueries(queryClient, created.id);
      toast.success(
        pick({
          zh: `已创建任务：${created.title}`,
          en: `Created task: ${created.title}`,
        }),
      );
      onOpenChange(false);
      onCreated?.(created.id);
    } catch (err: unknown) {
      toast.error(describeError(err, locale).text);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        data-testid="new-work-item-dialog"
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault();
            void handleSubmit();
          }
        }}
        className="flex w-full max-w-[520px] flex-col gap-0 overflow-hidden rounded-[var(--radius-paper)] border-border bg-popover p-0 text-popover-foreground shadow-lg"
      >
        <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-border/75 pr-3.5 pl-5">
          <DialogTitle className="m-0 text-base font-semibold text-foreground">
            {pick({ zh: '新建任务', en: 'New task' })}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {pick({
              zh: '创建一个新的协同任务并指定主责 Bot',
              en: 'Create a new collaborative work item and assign an owner Bot',
            })}
          </DialogDescription>
          <button
            type="button"
            aria-label={pick({ zh: '关闭', en: 'Close' })}
            onClick={() => {
              onOpenChange(false);
            }}
            className="ello-press inline-flex size-7 items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <X aria-hidden="true" className="size-4" />
          </button>
        </header>

        <div className="flex flex-col gap-3.5 px-5 py-4">
          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="new-work-item-title"
              className="text-xs font-medium text-muted-foreground"
            >
              {pick({ zh: '任务标题', en: 'Title' })}
            </label>
            <input
              ref={titleInputRef}
              id="new-work-item-title"
              type="text"
              value={title}
              onChange={(event) => {
                setTitle(event.target.value);
              }}
              placeholder={pick({
                zh: '例如：订单履约看板核验与线上发布准备',
                en: 'e.g. Verify order board metrics and prepare release',
              })}
              className="h-9 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-3 text-sm text-foreground outline-none placeholder:text-muted-foreground/75 focus:border-ring"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="new-work-item-owner"
              className="text-xs font-medium text-muted-foreground"
            >
              {pick({ zh: '主责 Bot', en: 'Owner Bot' })}
            </label>
            <select
              id="new-work-item-owner"
              value={effectiveOwnerId}
              onChange={(event) => {
                setOwnerBotId(event.target.value);
              }}
              className="h-9 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-sm text-foreground outline-none focus:border-ring"
            >
              {activeBots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {cleanBotName(bot.name) || bot.id}
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="new-work-item-done-means"
              className="text-xs font-medium text-muted-foreground"
            >
              {pick({ zh: '完成标准', en: 'Done means' })}
            </label>
            <input
              id="new-work-item-done-means"
              type="text"
              value={doneMeans}
              onChange={(event) => {
                setDoneMeans(event.target.value);
              }}
              placeholder={pick({
                zh: '可选：明确交付与验收条件',
                en: 'Optional: clear acceptance criteria',
              })}
              className="h-9 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-3 text-sm text-foreground outline-none placeholder:text-muted-foreground/75 focus:border-ring"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="new-work-item-desc"
              className="text-xs font-medium text-muted-foreground"
            >
              {pick({ zh: '任务说明', en: 'Description' })}
            </label>
            <textarea
              id="new-work-item-desc"
              rows={3}
              value={description}
              onChange={(event) => {
                setDescription(event.target.value);
              }}
              placeholder={pick({
                zh: '可选：补充背景、分支或关联目标',
                en: 'Optional: context, branch, or linked target',
              })}
              className="w-full resize-none rounded-[var(--radius-sm)] border border-border bg-paper px-3 py-2 text-sm leading-relaxed text-foreground outline-none placeholder:text-muted-foreground/75 focus:border-ring"
            />
          </div>
        </div>

        <footer className="flex h-13 shrink-0 items-center justify-end gap-2 border-t border-border/75 px-5">
          <button
            type="button"
            onClick={() => {
              onOpenChange(false);
            }}
            className="ello-press h-8 rounded-[var(--radius-sm)] px-3 text-sm font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            {pick({ zh: '取消', en: 'Cancel' })}
          </button>
          <button
            type="button"
            data-testid="new-work-item-submit"
            disabled={!canSubmit}
            onClick={() => {
              void handleSubmit();
            }}
            className="ello-press inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-sm)] bg-primary px-3.5 text-sm font-medium text-primary-foreground transition-opacity hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-45"
          >
            <span>
              {submitting
                ? pick({ zh: '创建中…', en: 'Creating…' })
                : pick({ zh: '创建任务', en: 'Create task' })}
            </span>
          </button>
        </footer>
      </DialogContent>
    </Dialog>
  );
}
