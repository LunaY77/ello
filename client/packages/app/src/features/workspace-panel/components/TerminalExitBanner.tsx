import { RefreshCw } from 'lucide-react';

import type { PtyExitInfo } from '../model/pty-transport';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TerminalExitBannerProps {
  exitInfo: PtyExitInfo;
  onRestart: () => void;
  className?: string;
}

/**
 * PTY 进程退出或断连时的底部安静单行恢复条：
 * 展示退出码（`tabular-nums`）并提供 `Button variant="outline" size="xs"` 一键重启。
 */
export function TerminalExitBanner({
  exitInfo,
  onRestart,
  className,
}: TerminalExitBannerProps) {
  const { t } = useI18n();
  const isError =
    exitInfo.reason === 'disconnect' ||
    (exitInfo.code !== null && exitInfo.code !== 0);

  const label =
    exitInfo.reason === 'disconnect' || exitInfo.code === null
      ? t('term.disconnectedBanner')
      : t('term.exitedWithCode', { code: String(exitInfo.code) });

  const actionLabel =
    exitInfo.reason === 'disconnect' ? t('term.reconnect') : t('term.restart');

  return (
    <div
      role={isError ? 'alert' : 'status'}
      data-testid="terminal-exit-banner"
      className={cn(
        'flex min-w-0 items-center justify-between gap-2 overflow-hidden border-t border-border bg-sidebar px-2.5 py-1.5 text-xs',
        className,
      )}
    >
      <span
        className={cn(
          'min-w-0 flex-1 truncate tabular-nums',
          isError ? 'text-destructive' : 'text-muted-foreground',
        )}
      >
        {label}
      </span>
      <Button
        type="button"
        variant="outline"
        size="xs"
        onClick={onRestart}
        className="shrink-0"
      >
        <RefreshCw aria-hidden className="size-3" />
        <span>{actionLabel}</span>
      </Button>
    </div>
  );
}
