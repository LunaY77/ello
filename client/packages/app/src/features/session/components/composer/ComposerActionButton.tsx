import { ArrowUp, CornerDownRight, ListEnd, Square } from 'lucide-react';
import { type MouseEvent, useEffect, useRef } from 'react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { FollowUpDeliveryMode } from '@/lib/composer';
import type { SendKeyMode } from '@/store/prefs';
import { cn } from '@/utils/cn';

/** C13: `running` 从 `false` 跃迁为 `true` 后的防双击/误停保护窗（ms）。 */
export const STOP_GUARD_WINDOW_MS = 280;

export interface ComposerActionButtonProps {
  running: boolean;
  hasContent: boolean;
  canSend: boolean;
  followUpMode: FollowUpDeliveryMode;
  /** 引擎是否支持运行中热注入；为 `false` 时锁定为中性排队发送钮。 */
  supportsLiveSteer?: boolean;
  sendKeyMode?: SendKeyMode;
  onSend: () => void;
  onStop: () => void;
}

/**
 * 主动作按钮：空闲时为发送；运行中空输入为红色停止按钮（带双击与 280ms 跃迁防误停保护），
 * 键入任意字符或插入原子块即平滑变形为 `Steer (↱)` / `Queue` 按钮。
 */
export function ComposerActionButton({
  running,
  hasContent,
  canSend,
  followUpMode,
  supportsLiveSteer = true,
  sendKeyMode = 'enter',
  onSend,
  onStop,
}: ComposerActionButtonProps) {
  const { t, pick } = useI18n();
  const prevRunningRef = useRef(running);
  const runningTransitionAtRef = useRef<number | null>(null);

  useEffect(() => {
    if (!prevRunningRef.current && running) {
      runningTransitionAtRef.current = Date.now();
    } else if (!running) {
      runningTransitionAtRef.current = null;
    }
    prevRunningRef.current = running;
  }, [running]);

  const handleStopClick = (event: MouseEvent<HTMLButtonElement>) => {
    if (event.detail > 1) return;
    const startedAt = runningTransitionAtRef.current;
    if (startedAt !== null && Date.now() - startedAt < STOP_GUARD_WINDOW_MS) {
      return;
    }
    onStop();
  };

  if (running && !hasContent) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-action-mode="stop"
            aria-label={t('composer.stop')}
            onClick={handleStopClick}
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
    const effectiveMode: FollowUpDeliveryMode = supportsLiveSteer
      ? followUpMode
      : 'queue';
    const isSteer = effectiveMode === 'steer';
    const actionLabel = isSteer ? t('composer.steer') : t('composer.queue');
    const hint = isSteer
      ? t('composer.steerHint')
      : supportsLiveSteer
        ? t('composer.queueHint')
        : pick({
            zh:
              sendKeyMode === 'cmd-enter'
                ? '加入下一轮排队 (⌘↩)'
                : '加入下一轮排队 (↩)',
            en:
              sendKeyMode === 'cmd-enter'
                ? 'Queue for next turn (⌘↩)'
                : 'Queue for next turn (↩)',
          });
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-action-mode={effectiveMode}
            aria-label={actionLabel}
            disabled={!canSend}
            onClick={onSend}
            className={cn(
              'ello-composer-action-btn inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-xs font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-50',
              isSteer
                ? 'ello-composer-steer-btn'
                : 'border border-border bg-secondary text-foreground hover:bg-accent',
            )}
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
      <TooltipContent>
        {sendKeyMode === 'cmd-enter'
          ? t('composer.sendHintCmdEnter')
          : `${t('composer.send')} ↩`}
      </TooltipContent>
    </Tooltip>
  );
}
