import { SlidersHorizontal } from 'lucide-react';
import { useEffect, useId, useState } from 'react';

import type {
  SidebarWorktree,
  WorktreeDetailsPatch,
  WorktreeStatus,
} from '../model/workbench-worktrees';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';

const STATUS_OPTIONS: readonly {
  id: WorktreeStatus;
  labelKey:
    | 'wt.statusTodo'
    | 'wt.statusInProgress'
    | 'wt.statusInReview'
    | 'wt.statusDone';
}[] = [
  { id: 'todo', labelKey: 'wt.statusTodo' },
  { id: 'in_progress', labelKey: 'wt.statusInProgress' },
  { id: 'in_review', labelKey: 'wt.statusInReview' },
  { id: 'done', labelKey: 'wt.statusDone' },
];

export interface WorktreeDetailsDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  worktree: SidebarWorktree | null;
  onSave: (
    worktree: SidebarWorktree,
    patch: WorktreeDetailsPatch,
  ) => Promise<void> | void;
}

/** 工作树富元数据编辑弹窗：对应 `PATCH /v1/worktrees/{wid}`（带 `expected_revision` 乐观锁）。 */
export function WorktreeDetailsDialog({
  open,
  onOpenChange,
  worktree,
  onSave,
}: WorktreeDetailsDialogProps) {
  const { t } = useI18n();
  const baseId = useId();
  const nameId = `${baseId}-name`;
  const tagId = `${baseId}-tag`;
  const prId = `${baseId}-pr`;
  const statusId = `${baseId}-status`;
  const notesId = `${baseId}-notes`;
  const [displayName, setDisplayName] = useState('');
  const [emoji, setEmoji] = useState('');
  const [prUrl, setPrUrl] = useState('');
  const [status, setStatus] = useState<WorktreeStatus>('in_progress');
  const [notes, setNotes] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open || !worktree) return;
    setDisplayName(worktree.display_name ?? '');
    setEmoji(worktree.emoji ?? '');
    setPrUrl(worktree.pr_url ?? '');
    setStatus(worktree.kanban_status);
    setNotes(worktree.notes_md ?? '');
    setSubmitting(false);
  }, [open, worktree]);

  if (!worktree) return null;

  const handleSubmit = async (event: React.SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;
    setSubmitting(true);
    try {
      await onSave(worktree, {
        display_name: displayName.trim() || null,
        emoji: emoji.trim() || null,
        pr_url: prUrl.trim() || null,
        kanban_status: status,
        notes_md: notes.trim() || null,
      });
      onOpenChange(false);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[460px]">
        <DialogHeader className="min-w-0">
          <DialogTitle className="flex min-w-0 items-center gap-2 pr-6 text-base">
            <SlidersHorizontal
              aria-hidden
              className="size-4 shrink-0 text-primary"
            />
            <span className="min-w-0 flex-1 truncate">
              {t('wt.detailsTitle')}
            </span>
          </DialogTitle>
          <DialogDescription className="min-w-0 break-words">
            <span className="font-mono text-xs text-foreground">
              {worktree.name || worktree.branch}
            </span>{' '}
            · {t('wt.detailsHint')}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(event) => {
            void handleSubmit(event);
          }}
          className="grid min-w-0 gap-3"
        >
          <div className="grid min-w-0 gap-3 sm:grid-cols-3">
            <div className="grid min-w-0 gap-1.5 sm:col-span-2">
              <Label htmlFor={nameId} className="text-xs">
                {t('wt.displayName')}
              </Label>
              <Input
                id={nameId}
                value={displayName}
                onChange={(event) => {
                  setDisplayName(event.target.value);
                }}
                placeholder={worktree.name || worktree.branch}
              />
            </div>
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor={tagId} className="text-xs">
                {t('wt.tagEmoji')}
              </Label>
              <Input
                id={tagId}
                value={emoji}
                maxLength={8}
                onChange={(event) => {
                  setEmoji(event.target.value);
                }}
                placeholder="PR / feat"
              />
            </div>
          </div>

          <div className="grid min-w-0 gap-3 sm:grid-cols-2">
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor={prId} className="text-xs">
                {t('wt.linkedPr')}
              </Label>
              <Input
                id={prId}
                value={prUrl}
                onChange={(event) => {
                  setPrUrl(event.target.value);
                }}
                placeholder="https://github.com/..."
                className="font-mono text-xs"
              />
            </div>
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor={statusId} className="text-xs">
                {t('wt.status')}
              </Label>
              <select
                id={statusId}
                value={status}
                onChange={(event) => {
                  const next = event.target.value;
                  if (
                    next === 'todo' ||
                    next === 'in_progress' ||
                    next === 'in_review' ||
                    next === 'done'
                  ) {
                    setStatus(next);
                  }
                }}
                className="h-9 w-full rounded-md border border-border bg-background px-2.5 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {STATUS_OPTIONS.map((opt) => (
                  <option key={opt.id} value={opt.id}>
                    {t(opt.labelKey)}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid min-w-0 gap-1.5">
            <Label htmlFor={notesId} className="text-xs">
              {t('wt.notes')}
            </Label>
            <Textarea
              id={notesId}
              value={notes}
              onChange={(event) => {
                setNotes(event.target.value);
              }}
              placeholder={t('wt.notesPh')}
              rows={3}
              className="min-h-20 text-sm"
            />
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={submitting}
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={submitting}>
              {t('common.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
