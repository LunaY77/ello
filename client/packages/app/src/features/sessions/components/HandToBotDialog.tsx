import { ArrowRightLeft, Check, Info, Loader2 } from 'lucide-react';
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
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { isMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

const HARNESS_SHORT: Record<string, string> = {
  native: 'Native',
  claude: 'Claude',
  codex: 'Codex',
  agy: 'AGY',
};

export interface HandToBotDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 被移交的工作树或会话展示名。 */
  targetName: string;
  /** 当前负责的 Bot ID（在列表中置灰标注“当前负责”）。 */
  currentBotId: string | null;
  bots: readonly Bot[];
  /** 提交回调；抛错时留在弹窗内展示错误且保留用户输入的交接说明。 */
  onHandOver: (targetBotId: string, instruction: string) => Promise<void>;
  /** 外部注入加载态（供 Storybook / 受控场景使用）。 */
  loadingOverride?: boolean;
  /** 外部注入错误态（供 Storybook / 受控场景使用）。 */
  errorOverride?: string | null;
}

/** 零中断移交弹窗：明确说明运行中的 Agent 不会中断，支持选择目标 Bot（传不可变 `bot.id`，UI 展示 `@handle`）与可选交接指令（⌘↵）。 */
export function HandToBotDialog({
  open,
  onOpenChange,
  targetName,
  currentBotId,
  bots,
  onHandOver,
  loadingOverride = false,
  errorOverride = null,
}: HandToBotDialogProps) {
  const { t } = useI18n();
  const instructionId = useId();
  const eligibleBots = useMemo(
    () =>
      bots.filter(
        (bot) => bot.enabled && !bot.archived_at && bot.id !== currentBotId,
      ),
    [bots, currentBotId],
  );
  const [selectedBotId, setSelectedBotId] = useState<string>('');
  const [instruction, setInstruction] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const busyRef = useRef(false);

  useEffect(() => {
    if (!open) return;
    setSelectedBotId(eligibleBots[0]?.id ?? '');
    setInstruction('');
    setError(null);
  }, [open, eligibleBots]);

  const effectiveSubmitting = submitting || loadingOverride;
  const effectiveError = error ?? errorOverride;
  const submitShortcut = isMac() ? '⌘↵' : 'Ctrl+↵';

  const handleSubmit = async () => {
    if (!selectedBotId || busyRef.current || effectiveSubmitting) return;
    busyRef.current = true;
    setSubmitting(true);
    setError(null);
    try {
      await onHandOver(selectedBotId, instruction.trim());
      onOpenChange(false);
    } catch (reason: unknown) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      busyRef.current = false;
      setSubmitting(false);
    }
  };

  const titleText = t('bot.handToBotTitle', { name: targetName });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[460px]">
        <DialogHeader className="min-w-0">
          <DialogTitle
            title={titleText}
            className="flex min-w-0 items-center gap-2 pr-6 text-base"
          >
            <ArrowRightLeft
              aria-hidden
              className="size-4 shrink-0 text-primary"
            />
            <span className="min-w-0 flex-1 truncate">{titleText}</span>
          </DialogTitle>
          <DialogDescription asChild>
            <div
              role="note"
              className="mt-1 flex min-w-0 items-start gap-2.5 rounded-lg border border-border bg-muted/50 px-3 py-2.5 text-left text-xs text-foreground"
            >
              <Info
                aria-hidden
                className="mt-0.5 size-3.5 shrink-0 text-primary"
              />
              <span className="min-w-0 flex-1 leading-relaxed">
                {t('bot.handToBotDesc')}
              </span>
            </div>
          </DialogDescription>
        </DialogHeader>

        {/* Target bot radio list */}
        {bots.length === 0 || eligibleBots.length === 0 ? (
          <div className="flex min-w-0 flex-col items-center justify-center gap-1.5 rounded-lg border border-border bg-card px-4 py-8 text-center">
            <p className="text-sm font-medium text-foreground">
              {t('bot.handToBotNoTarget')}
            </p>
            <p className="text-xs text-muted-foreground">
              {t('bot.noOtherBots')}
            </p>
          </div>
        ) : (
          <div
            role="radiogroup"
            aria-label={t('bot.handToBot')}
            className="max-h-56 min-w-0 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-card"
          >
            {bots.map((bot) => {
              const isCurrent = bot.id === currentBotId;
              const disabled =
                isCurrent ||
                !bot.enabled ||
                Boolean(bot.archived_at) ||
                effectiveSubmitting;
              const selected = selectedBotId === bot.id && !disabled;
              const harnessShort =
                HARNESS_SHORT[bot.default_harness_id] ?? bot.default_harness_id;
              return (
                <button
                  key={bot.id}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={disabled}
                  onClick={() => {
                    setSelectedBotId(bot.id);
                  }}
                  className={cn(
                    'flex w-full items-center gap-2.5 px-3 py-2 text-left transition-colors focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
                    disabled
                      ? 'cursor-not-allowed opacity-55'
                      : selected
                        ? 'bg-accent text-accent-foreground'
                        : 'hover:bg-accent/50',
                  )}
                >
                  <BotAvatar
                    botId={bot.id}
                    icon={bot.icon}
                    color={bot.color}
                    avatar={bot.avatar_ref}
                    name={bot.name}
                    size="sm"
                  />
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="flex items-center gap-1.5">
                      <span className="truncate font-sans text-sm font-medium text-foreground">
                        {bot.name}
                      </span>
                      <span className="shrink-0 text-2xs text-muted-foreground">
                        {harnessShort}
                      </span>
                    </span>
                    <span className="truncate text-xs text-muted-foreground">
                      {bot.role}
                    </span>
                  </span>
                  {isCurrent ? (
                    <span className="shrink-0 rounded-full bg-secondary px-2 py-0.5 text-2xs text-muted-foreground">
                      {t('bot.handToBotHasIt')}
                    </span>
                  ) : !bot.enabled ? (
                    <span className="shrink-0 text-2xs text-muted-foreground">
                      {t('status.disabled')}
                    </span>
                  ) : (
                    <Check
                      aria-hidden
                      className={cn(
                        'size-4 shrink-0 text-primary',
                        !selected && 'invisible',
                      )}
                    />
                  )}
                </button>
              );
            })}
          </div>
        )}

        {/* Optional handoff instruction with Cmd+Enter */}
        <div className="grid min-w-0 gap-1.5">
          <Label htmlFor={instructionId} className="text-xs">
            {t('bot.handToBotInstruction')}
          </Label>
          <Textarea
            id={instructionId}
            value={instruction}
            disabled={effectiveSubmitting || eligibleBots.length === 0}
            onChange={(event) => {
              setInstruction(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                (event.metaKey || event.ctrlKey) &&
                event.key === 'Enter' &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                void handleSubmit();
              }
            }}
            placeholder={t('bot.handToBotInstructionPh')}
            rows={2}
            className="min-h-16 text-sm"
          />
        </div>

        {effectiveError ? (
          <p
            role="alert"
            className="min-w-0 text-xs break-words text-destructive"
          >
            {effectiveError}
          </p>
        ) : null}

        <DialogFooter className="min-w-0">
          <Button
            type="button"
            variant="outline"
            disabled={effectiveSubmitting}
            onClick={() => {
              onOpenChange(false);
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            disabled={!selectedBotId || effectiveSubmitting}
            onClick={() => {
              void handleSubmit();
            }}
          >
            {effectiveSubmitting ? (
              <Loader2 aria-hidden className="size-3.5 animate-spin" />
            ) : null}
            <span>{t('bot.handToBotSubmit')}</span>
            <span className="ml-1 font-mono text-2xs opacity-80">
              {submitShortcut}
            </span>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
