import { RotateCcw, X } from 'lucide-react';

import type { RewindReceipt } from './transcript-state';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';

export interface RewindRestoreBannerProps {
  receipt: RewindReceipt;
  restoring?: boolean;
  error?: string | null;
  /** 仅传递 `rewindId` 触发服务端原子恢复，绝不传回 records 数组。 */
  onRestore: (rewindId: string) => void;
  onDismiss: () => void;
}

/** 对话顶部的服务端原子 Restore 撤销条：仅持 `rewindId`，刷新与重进也可安全撤回。 */
export function RewindRestoreBanner({
  receipt,
  restoring = false,
  error = null,
  onRestore,
  onDismiss,
}: RewindRestoreBannerProps) {
  const { t } = useI18n();

  return (
    <div
      role="region"
      aria-label={t('rewind.restore')}
      data-rewind-id={receipt.rewindId}
      className="shrink-0 border-b border-border bg-secondary/50 px-6 py-2"
    >
      <div className="mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-wrap items-center gap-x-3 gap-y-1.5 text-xs">
        <div className="flex min-w-0 flex-1 items-center gap-2 text-foreground">
          <RotateCcw
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate font-medium">
            {receipt.diskChangesKept
              ? t('rewind.bannerKept', { count: receipt.discardedCount })
              : t('rewind.bannerReverted', { count: receipt.discardedCount })}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={restoring}
            onClick={() => {
              onRestore(receipt.rewindId);
            }}
            className="h-6 gap-1 px-2 text-xs"
          >
            <RotateCcw aria-hidden className="size-3" />
            <span>
              {restoring ? t('rewind.restoring') : t('rewind.restore')}
            </span>
          </Button>
          <button
            type="button"
            aria-label={t('rewind.dismissBanner')}
            disabled={restoring}
            onClick={onDismiss}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <X aria-hidden className="size-3.5" />
          </button>
        </div>

        {error && (
          <p role="alert" className="w-full text-2xs text-destructive">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}
