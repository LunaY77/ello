import { AlertCircle, ArrowRightLeft } from 'lucide-react';
import { useId, useState } from 'react';

import type { HandoffStrategy } from './transcript-state';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { cn } from '@/utils/cn';

export interface HandoffDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  sourceLabel: string;
  currentBotId: string | null;
  bots: readonly Bot[];
  submitting?: boolean;
  error?: string | null;
  onConfirm: (payload: {
    targetBotId: string;
    strategy: HandoffStrategy;
    note: string;
  }) => void | Promise<void>;
}

const STRATEGIES: readonly {
  id: HandoffStrategy;
  titleKey:
    | 'handoff.strategyLatest'
    | 'handoff.strategyRecent'
    | 'handoff.strategyFull';
  descKey:
    | 'handoff.strategyLatestDesc'
    | 'handoff.strategyRecentDesc'
    | 'handoff.strategyFullDesc';
}[] = [
  {
    id: 'latest_status',
    titleKey: 'handoff.strategyLatest',
    descKey: 'handoff.strategyLatestDesc',
  },
  {
    id: 'recent_turns',
    titleKey: 'handoff.strategyRecent',
    descKey: 'handoff.strategyRecentDesc',
  },
  {
    id: 'full_transcript',
    titleKey: 'handoff.strategyFull',
    descKey: 'handoff.strategyFullDesc',
  },
];

/**
 * 跨 Harness `Hand off to agent` 弹窗：
 * 原会话保持不变，选择目标 Bot/Harness 与 3 档交接策略，开启关联新会话。
 */
export function HandoffDialog({
  open,
  onOpenChange,
  sourceLabel,
  currentBotId,
  bots,
  submitting = false,
  error = null,
  onConfirm,
}: HandoffDialogProps) {
  const { t } = useI18n();
  const noteId = useId();
  const strategyPrefix = useId();
  const defaultBot =
    bots.find((bot) => bot.id !== currentBotId)?.id ?? bots[0]?.id ?? '';
  const [targetBotId, setTargetBotId] = useState(defaultBot);
  const [strategy, setStrategy] = useState<HandoffStrategy>('latest_status');
  const [note, setNote] = useState('');

  const resolvedTargetBotId = bots.some((bot) => bot.id === targetBotId)
    ? targetBotId
    : defaultBot;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] grid-cols-1 overflow-x-hidden overflow-y-auto sm:max-w-[520px]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base font-semibold">
            <ArrowRightLeft
              aria-hidden
              className="size-4 text-muted-foreground"
            />
            <span>{t('handoff.title')}</span>
          </DialogTitle>
          <DialogDescription className="text-xs leading-relaxed">
            {t('handoff.subtitle', { source: sourceLabel })}
          </DialogDescription>
        </DialogHeader>

        {error && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          >
            <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span className="break-words">{error}</span>
          </div>
        )}

        {/* Target Bot / Harness selection */}
        <div className="space-y-1.5">
          <div className="text-xs font-medium text-foreground">
            {t('handoff.targetBot')}
          </div>
          <div
            role="radiogroup"
            aria-label={t('handoff.targetBot')}
            className="grid gap-1.5 sm:grid-cols-2"
          >
            {bots.map((bot) => {
              const selected = bot.id === resolvedTargetBotId;
              return (
                <button
                  key={bot.id}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={submitting}
                  onClick={() => {
                    setTargetBotId(bot.id);
                  }}
                  className={cn(
                    'flex items-center gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors duration-[150ms] focus-visible:outline-2 focus-visible:outline-ring',
                    selected
                      ? 'border-ring bg-secondary/60'
                      : 'border-border hover:bg-secondary/35',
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
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-xs font-medium text-foreground">
                      {bot.name}
                    </div>
                    <div className="truncate text-2xs text-muted-foreground">
                      {harnessText(bot.default_harness_id)}
                      {bot.default_model ? ` · ${bot.default_model}` : ''}
                    </div>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* 3 Handoff strategies */}
        <div className="space-y-1.5">
          <div className="text-xs font-medium text-foreground">
            {t('handoff.strategyLabel')}
          </div>
          <RadioGroup
            value={strategy}
            onValueChange={(value) => {
              if (
                value === 'latest_status' ||
                value === 'recent_turns' ||
                value === 'full_transcript'
              ) {
                setStrategy(value);
              }
            }}
            className="gap-1.5"
          >
            {STRATEGIES.map((item) => {
              const itemId = `${strategyPrefix}-${item.id}`;
              const selected = strategy === item.id;
              return (
                <label
                  key={item.id}
                  htmlFor={itemId}
                  className={cn(
                    'flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 text-xs transition-colors duration-[150ms]',
                    selected
                      ? 'border-ring bg-secondary/55'
                      : 'border-border hover:bg-secondary/30',
                  )}
                >
                  <RadioGroupItem
                    id={itemId}
                    value={item.id}
                    className="mt-0.5"
                  />
                  <span className="min-w-0">
                    <span className="block font-medium text-foreground">
                      {t(item.titleKey)}
                    </span>
                    <span className="mt-0.5 block text-2xs leading-relaxed text-muted-foreground">
                      {t(item.descKey)}
                    </span>
                  </span>
                </label>
              );
            })}
          </RadioGroup>
        </div>

        {/* Optional note */}
        <div className="space-y-1.5">
          <label
            htmlFor={noteId}
            className="block text-xs font-medium text-foreground"
          >
            {t('handoff.noteLabel')}
          </label>
          <Textarea
            id={noteId}
            rows={2}
            value={note}
            disabled={submitting}
            placeholder={t('handoff.notePlaceholder')}
            onChange={(event) => {
              setNote(event.target.value);
            }}
            className="min-h-14 resize-none text-xs"
          />
        </div>

        <div className="flex flex-col-reverse gap-2 pt-1 sm:flex-row sm:justify-end">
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
          <Button
            type="button"
            variant="default"
            disabled={submitting || !resolvedTargetBotId}
            onClick={() => {
              void onConfirm({
                targetBotId: resolvedTargetBotId,
                strategy,
                note: note.trim(),
              });
            }}
          >
            <ArrowRightLeft aria-hidden className="size-3.5" />
            <span>
              {submitting ? t('handoff.submitting') : t('handoff.confirm')}
            </span>
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
