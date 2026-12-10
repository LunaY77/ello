import { AlertTriangle, Archive, Loader2, Trash2 } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, BotDeleteMode } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface DeleteBotDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot: Bot | null;
  allBots: readonly Bot[];
  ownedWorktreeCount: number;
  onArchive: (botId: string) => Promise<void>;
  onHardDelete: (botId: string, reassignToBotId: string) => Promise<void>;
}

/** 两步 Bot 删除弹窗（缺陷 #14）：第一步默认推荐 `mode=archive` 软停用归档，或显式指定 `reassign_to_bot_id` 彻底删除；第二步默认聚焦取消按钮。 */
export function DeleteBotDialog({
  open,
  onOpenChange,
  bot,
  allBots,
  ownedWorktreeCount,
  onArchive,
  onHardDelete,
}: DeleteBotDialogProps) {
  const { t } = useI18n();
  const baseId = useId();
  const archiveId = `${baseId}-archive`;
  const hardId = `${baseId}-hard`;
  const reassignId = `${baseId}-reassign`;
  const [step, setStep] = useState<1 | 2>(1);
  const [mode, setMode] = useState<BotDeleteMode>('archive');
  const [reassignToBotId, setReassignToBotId] = useState('');
  const [reassignTouched, setReassignTouched] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const cancelStep2Ref = useRef<HTMLButtonElement>(null);

  const candidates = useMemo(
    () =>
      bot
        ? allBots.filter((item) => item.id !== bot.id && !item.archived_at)
        : [],
    [allBots, bot],
  );

  useEffect(() => {
    if (!open) return;
    setStep(1);
    setMode('archive');
    setReassignToBotId(candidates[0]?.id ?? '');
    setReassignTouched(false);
    setError(null);
  }, [open, candidates]);

  useEffect(() => {
    if (open && step === 2) {
      requestAnimationFrame(() => {
        cancelStep2Ref.current?.focus();
      });
    }
  }, [open, step]);

  if (!bot) return null;

  const reassignTarget = candidates.find((c) => c.id === reassignToBotId);
  const hardInvalid = mode === 'hard' && !reassignToBotId;

  const handleNextStep = () => {
    if (mode === 'hard' && !reassignToBotId) {
      setReassignTouched(true);
      return;
    }
    setError(null);
    setStep(2);
  };

  const handleConfirm = async () => {
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      if (mode === 'archive') {
        await onArchive(bot.id);
      } else {
        if (!reassignToBotId) {
          setReassignTouched(true);
          setStep(1);
          return;
        }
        await onHardDelete(bot.id, reassignToBotId);
      }
      onOpenChange(false);
    } catch (reason: unknown) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSubmitting(false);
    }
  };

  const titleText = t('bot.deleteTitle', { id: bot.handle });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[480px]">
        <DialogHeader className="min-w-0">
          <DialogTitle
            title={titleText}
            className="flex min-w-0 items-center gap-2 pr-6 text-base"
          >
            {mode === 'hard' && step === 2 ? (
              <AlertTriangle
                aria-hidden
                className="size-4 shrink-0 text-destructive"
              />
            ) : (
              <Trash2
                aria-hidden
                className="size-4 shrink-0 text-muted-foreground"
              />
            )}
            <span className="min-w-0 flex-1 truncate">{titleText}</span>
          </DialogTitle>
          <DialogDescription className="min-w-0 break-words">
            {step === 1
              ? t('bot.deleteStep1Desc')
              : mode === 'archive'
                ? t('bot.deleteStep2ArchiveDesc', { id: bot.handle })
                : t('bot.deleteStep2HardDesc', {
                    id: bot.handle,
                    worktrees: ownedWorktreeCount,
                    target: reassignTarget?.handle ?? reassignToBotId,
                  })}
          </DialogDescription>
        </DialogHeader>

        {step === 1 ? (
          <div className="grid min-w-0 gap-3">
            <RadioGroup
              value={mode}
              onValueChange={(value) => {
                if (value === 'archive' || value === 'hard') {
                  setMode(value);
                }
                setError(null);
              }}
              aria-label={titleText}
              className="grid min-w-0 gap-2.5"
            >
              {/* Option A: Archive / Deactivate (Recommended) */}
              <label
                htmlFor={archiveId}
                className={cn(
                  'flex min-w-0 cursor-pointer items-start gap-3 rounded-lg border p-3 transition-colors',
                  mode === 'archive'
                    ? 'border-primary bg-accent/50'
                    : 'border-border bg-card hover:bg-accent/30',
                )}
              >
                <RadioGroupItem
                  id={archiveId}
                  value="archive"
                  className="mt-0.5"
                />
                <span className="grid min-w-0 flex-1 gap-1">
                  <span className="flex items-center gap-1.5 text-sm font-medium text-foreground">
                    <Archive aria-hidden className="size-3.5 text-primary" />
                    <span>{t('bot.deleteArchiveTitle')}</span>
                  </span>
                  <span className="text-xs leading-relaxed text-muted-foreground">
                    {t('bot.deleteArchiveDesc')}
                  </span>
                </span>
              </label>

              {/* Option B: Hard Delete with explicit reassign_to_bot_id */}
              <label
                htmlFor={hardId}
                className={cn(
                  'flex min-w-0 cursor-pointer items-start gap-3 rounded-lg border p-3 transition-colors',
                  mode === 'hard'
                    ? 'border-destructive/60 bg-destructive/5'
                    : 'border-border bg-card hover:bg-accent/30',
                )}
              >
                <RadioGroupItem id={hardId} value="hard" className="mt-0.5" />
                <span className="grid min-w-0 flex-1 gap-1">
                  <span className="flex items-center gap-1.5 text-sm font-medium text-destructive">
                    <Trash2 aria-hidden className="size-3.5" />
                    <span>{t('bot.deleteHardTitle')}</span>
                  </span>
                  <span className="text-xs leading-relaxed text-muted-foreground">
                    {t('bot.deleteHardDesc')}
                  </span>
                </span>
              </label>
            </RadioGroup>

            {mode === 'hard' ? (
              <div className="grid min-w-0 gap-1.5 rounded-lg border border-border bg-muted/40 p-3">
                <Label htmlFor={reassignId} className="text-xs">
                  {t('bot.deleteReassignLabel')}
                </Label>
                {candidates.length === 0 ? (
                  <p role="alert" className="text-xs text-destructive">
                    {t('bot.noOtherBots')}
                  </p>
                ) : (
                  <select
                    id={reassignId}
                    value={reassignToBotId}
                    onBlur={() => {
                      setReassignTouched(true);
                    }}
                    onChange={(event) => {
                      setReassignToBotId(event.target.value);
                      if (event.target.value) setReassignTouched(false);
                    }}
                    aria-invalid={reassignTouched && !reassignToBotId}
                    className="h-8 w-full rounded-md border border-border bg-background px-2.5 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <option value="">
                      {t('bot.deleteReassignPlaceholder')}
                    </option>
                    {candidates.map((item) => (
                      <option key={item.id} value={item.id}>
                        @{item.handle} ({item.role})
                      </option>
                    ))}
                  </select>
                )}
                {reassignTouched && !reassignToBotId ? (
                  <p role="alert" className="text-xs text-destructive">
                    {t('bot.deleteReassignReq')}
                  </p>
                ) : null}
              </div>
            ) : null}
          </div>
        ) : (
          <div className="flex min-w-0 items-center gap-3 rounded-lg border border-border bg-card px-3.5 py-3">
            <BotAvatar
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              name={bot.display_name || bot.handle}
              size="md"
            />
            <div className="min-w-0 flex-1">
              <div className="font-mono text-sm font-medium text-foreground">
                @{bot.handle}
              </div>
              <div className="truncate text-xs text-muted-foreground">
                {bot.role}
              </div>
            </div>
            {mode === 'hard' && reassignTarget ? (
              <span className="shrink-0 font-mono text-xs text-muted-foreground">
                → @{reassignTarget.handle}
              </span>
            ) : null}
          </div>
        )}

        {error ? (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        ) : null}

        <DialogFooter>
          {step === 1 ? (
            <>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  onOpenChange(false);
                }}
              >
                {t('common.cancel')}
              </Button>
              <Button
                type="button"
                variant={mode === 'hard' ? 'destructive' : 'default'}
                disabled={
                  hardInvalid || (mode === 'hard' && candidates.length === 0)
                }
                onClick={handleNextStep}
              >
                {t('bot.deleteContinue')}
              </Button>
            </>
          ) : (
            <>
              <Button
                type="button"
                variant="ghost"
                disabled={submitting}
                onClick={() => {
                  setStep(1);
                }}
              >
                {t('bot.deleteBack')}
              </Button>
              <Button
                ref={cancelStep2Ref}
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
                variant={mode === 'hard' ? 'destructive' : 'default'}
                disabled={submitting}
                onClick={() => {
                  void handleConfirm();
                }}
              >
                {submitting ? (
                  <Loader2 aria-hidden className="size-3.5 animate-spin" />
                ) : null}
                <span>
                  {mode === 'archive'
                    ? t('bot.deleteArchiveConfirm')
                    : t('bot.deleteHardConfirm')}
                </span>
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
