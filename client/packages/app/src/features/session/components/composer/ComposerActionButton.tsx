import { ArrowUp, CornerDownRight, ListEnd, Square } from 'lucide-react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { FollowUpDeliveryMode } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface ComposerActionButtonProps {
  running: boolean;
  hasContent: boolean;
  canSend: boolean;
  followUpMode: FollowUpDeliveryMode;
  onSend: () => void;
  onStop: () => void;
}

/**
 * 主动作按钮：空闲时为发送；运行中空输入为红色停止按钮，键入任意字符或插入原子块即平滑变形为钴蓝 `Steer (↱)` / `Queue` 按钮。
 */
export function ComposerActionButton({
  running,
  hasContent,
  canSend,
  followUpMode,
  onSend,
  onStop,
}: ComposerActionButtonProps) {
  const { t } = useI18n();

  if (running && !hasContent) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-action-mode="stop"
            aria-label={t('composer.stop')}
            onClick={onStop}
            className="ello-composer-action-btn flex size-7 shrink-0 items-center justify-center rounded-md bg-destructive text-destructive-foreground hover:bg-destructive/90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            <Square aria-hidden className="size-3 fill-current" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('composer.stop')}</TooltipContent>
      </Tooltip>
    );
  }

  if (running && hasContent) {
    const isSteer = followUpMode === 'steer';
    const actionLabel = isSteer ? t('composer.steer') : t('composer.queue');
    const hint = isSteer ? t('composer.steerHint') : t('composer.queueHint');
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-action-mode={followUpMode}
            aria-label={actionLabel}
            disabled={!canSend}
            onClick={onSend}
            className="ello-composer-action-btn ello-composer-steer-btn inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-xs font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-50"
          >
            {isSteer ? (
              <CornerDownRight aria-hidden className="size-3.5 shrink-0" />
            ) : (
              <ListEnd aria-hidden className="size-3.5 shrink-0" />
            )}
            <span>{actionLabel}</span>
          </button>
        </TooltipTrigger>
        <TooltipContent>{hint}</TooltipContent>
      </Tooltip>
    );
  }

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          data-action-mode="send"
          aria-label={t('composer.send')}
          disabled={!canSend}
          onClick={onSend}
          className={cn(
            'ello-composer-action-btn flex size-7 shrink-0 items-center justify-center rounded-md focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring',
            canSend
              ? 'bg-primary text-primary-foreground hover:bg-primary/90'
              : 'bg-muted text-muted-foreground',
          )}
        >
          <ArrowUp aria-hidden className="size-4" />
        </button>
      </TooltipTrigger>
      <TooltipContent>{t('composer.send')} ↩</TooltipContent>
    </Tooltip>
  );
}
