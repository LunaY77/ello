import { useState, type SyntheticEvent } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, CreateWorkItemInput, WorkItemStatus } from '@/lib/api';
import { describeError } from '@/lib/errors';

export interface CreateWorkItemDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bots: Bot[];
  defaultOwnerBotId: string | null;
  onSubmit: (input: CreateWorkItemInput) => Promise<void>;
}

const INITIAL_STATUS_OPTIONS: WorkItemStatus[] = [
  'planned',
  'in_progress',
  'needs_you',
  'waiting',
];

export function CreateWorkItemDialog({
  open,
  onOpenChange,
  bots,
  defaultOwnerBotId,
  onSubmit,
}: CreateWorkItemDialogProps) {
  const { t } = useI18n();
  const [title, setTitle] = useState('');
  const [ownerBotId, setOwnerBotId] = useState(
    defaultOwnerBotId ?? bots[0]?.id ?? '',
  );
  const [status, setStatus] = useState<WorkItemStatus>('planned');
  const [doneMeans, setDoneMeans] = useState('');
  const [waitingNote, setWaitingNote] = useState('');
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const effectiveOwnerId = ownerBotId || defaultOwnerBotId || bots[0]?.id || '';

  const resetForm = () => {
    setTitle('');
    setStatus('planned');
    setDoneMeans('');
    setWaitingNote('');
    setDescription('');
  };

  const handleSubmit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!title.trim() || !effectiveOwnerId || submitting) return;
    setSubmitting(true);
    try {
      await onSubmit({
        title: title.trim(),
        owner_bot_id: effectiveOwnerId,
        status,
        priority: 'p2',
        description: description.trim(),
        done_means: doneMeans.trim(),
        waiting_note:
          status === 'waiting' && waitingNote.trim()
            ? waitingNote.trim()
            : null,
        depends_on_item_ids: [],
      });
      resetForm();
      onOpenChange(false);
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) resetForm();
        onOpenChange(next);
      }}
    >
      <DialogContent className="sm:max-w-[440px]">
        <DialogHeader>
          <DialogTitle>{t('mc.createTitle')}</DialogTitle>
        </DialogHeader>
        <form
          onSubmit={(event) => {
            void handleSubmit(event);
          }}
          className="flex flex-col gap-3"
        >
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="mc-create-title">{t('mc.createTitleLabel')}</Label>
            <Input
              id="mc-create-title"
              value={title}
              onChange={(event) => {
                setTitle(event.target.value);
              }}
              placeholder={t('mc.createTitlePlaceholder')}
              required
              autoFocus
            />
          </div>

          <div className="grid grid-cols-2 gap-2.5">
            <div className="flex flex-col gap-1.5">
              <Label>{t('mc.createOwnerLabel')}</Label>
              <Select value={effectiveOwnerId} onValueChange={setOwnerBotId}>
                <SelectTrigger className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {bots.map((bot) => (
                    <SelectItem key={bot.id} value={bot.id}>
                      @{bot.handle}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label>{t('mc.createStatusLabel')}</Label>
              <Select
                value={status}
                onValueChange={(val) => {
                  setStatus(val as WorkItemStatus);
                }}
              >
                <SelectTrigger className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {INITIAL_STATUS_OPTIONS.map((opt) => (
                    <SelectItem key={opt} value={opt}>
                      {statusLabel(opt, t)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="mc-create-done-means">
              {t('mc.createDoneMeansLabel')}
            </Label>
            <Input
              id="mc-create-done-means"
              value={doneMeans}
              onChange={(event) => {
                setDoneMeans(event.target.value);
              }}
              placeholder={t('mc.createDoneMeansPlaceholder')}
            />
          </div>

          {status === 'waiting' && (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="mc-create-waiting-note">
                {t('mc.createWaitingNoteLabel')}
              </Label>
              <Input
                id="mc-create-waiting-note"
                value={waitingNote}
                onChange={(event) => {
                  setWaitingNote(event.target.value);
                }}
              />
            </div>
          )}

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="mc-create-desc">
              {t('mc.createDescriptionLabel')}
            </Label>
            <Textarea
              id="mc-create-desc"
              value={description}
              onChange={(event) => {
                setDescription(event.target.value);
              }}
              rows={3}
            />
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={submitting || !title.trim() || !effectiveOwnerId}
            >
              {t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function statusLabel(
  status: WorkItemStatus,
  t: (key: Parameters<ReturnType<typeof useI18n>['t']>[0]) => string,
): string {
  switch (status) {
    case 'planned':
      return t('mc.statusPlanned');
    case 'in_progress':
      return t('mc.statusInProgress');
    case 'needs_you':
      return t('mc.statusNeedsYou');
    case 'waiting':
      return t('mc.statusWaiting');
    case 'done':
      return t('mc.statusDone');
    case 'cancelled':
      return t('mc.statusCancelled');
  }
}
