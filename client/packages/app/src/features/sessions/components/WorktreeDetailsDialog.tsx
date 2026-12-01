import { SlidersHorizontal } from 'lucide-react';
import { useEffect, useState } from 'react';

import type {
  WorktreeDetailsPatch,
  WorktreeItem,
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
  worktree: WorktreeItem | null;
  onSave: (worktreeId: string, patch: WorktreeDetailsPatch) => void;
}

/** 工作树富元数据编辑弹窗：支持自定义展示名、标签/Emoji、PR 关联、看板状态与 Markdown 备注。 */
export function WorktreeDetailsDialog({
  open,
  onOpenChange,
  worktree,
  onSave,
}: WorktreeDetailsDialogProps) {
  const { t } = useI18n();
  const [displayName, setDisplayName] = useState('');
  const [tag, setTag] = useState('');
  const [linkedPr, setLinkedPr] = useState('');
  const [status, setStatus] = useState<WorktreeStatus>('in_progress');
  const [notes, setNotes] = useState('');

  useEffect(() => {
    if (!open || !worktree) return;
    setDisplayName(worktree.displayName ?? '');
    setTag(worktree.tag ?? '');
    setLinkedPr(worktree.linkedPr ?? '');
    setStatus(worktree.status);
    setNotes(worktree.notes ?? '');
  }, [open, worktree]);

  if (!worktree) return null;

  const handleSubmit = (event: React.SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    onSave(worktree.id, { displayName, tag, linkedPr, status, notes });
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[460px]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base">
            <SlidersHorizontal aria-hidden className="size-4 text-primary" />
            <span>{t('wt.detailsTitle')}</span>
          </DialogTitle>
          <DialogDescription>
            <span className="font-mono text-xs text-foreground">
              {worktree.name}
            </span>{' '}
            · {t('wt.detailsHint')}
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="grid gap-3">
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="grid gap-1.5 sm:col-span-2">
              <Label htmlFor="wt-edit-name" className="text-xs">
                {t('wt.displayName')}
              </Label>
              <Input
                id="wt-edit-name"
                value={displayName}
                onChange={(event) => {
                  setDisplayName(event.target.value);
                }}
                placeholder={worktree.name}
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="wt-edit-tag" className="text-xs">
                {t('wt.tagEmoji')}
              </Label>
              <Input
                id="wt-edit-tag"
                value={tag}
                maxLength={8}
                onChange={(event) => {
                  setTag(event.target.value);
                }}
                placeholder="PR / v2"
              />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="wt-edit-pr" className="text-xs">
                {t('wt.linkedPr')}
              </Label>
              <Input
                id="wt-edit-pr"
                value={linkedPr}
                onChange={(event) => {
                  setLinkedPr(event.target.value);
                }}
                placeholder="128"
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="wt-edit-status" className="text-xs">
                {t('wt.status')}
              </Label>
              <select
                id="wt-edit-status"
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

          <div className="grid gap-1.5">
            <Label htmlFor="wt-edit-notes" className="text-xs">
              {t('wt.notes')}
            </Label>
            <Textarea
              id="wt-edit-notes"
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
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button type="submit">{t('common.save')}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
