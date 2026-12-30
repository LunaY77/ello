import { RotateCcw, X } from 'lucide-react';

import type { RewindReceipt } from './transcript-state';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';

export interface RewindRestoreBannerProps {
  receipt: RewindReceipt;
  restoring?: boolean;
  error?: string | null;
  /** 是否直接嵌入对话截断流内部（内联时取消外层左右 `px-9` 避免双重缩进）。 */
  inline?: boolean;
  /** 仅传递 `rewindId` 触发服务端原子恢复，绝不传回 records 数组。 */
  onRestore: (rewindId: string) => void;
  onDismiss: () => void;
}

/** 对话截断处的服务端持久化 Restore 恢复条：仅持 `rewindId`，切换页面或刷新窗口均可安全撤回。 */
export function RewindRestoreBanner({
  receipt,
  restoring = false,
  error = null,
  inline = false,
  onRestore,
  onDismiss,
}: RewindRestoreBannerProps) {
  const { t, pick } = useI18n();

  const summaryText = pick({
    zh: `已回溯至此节点（暂存了被撤回的 ${receipt.discardedCount} 轮对话）`,
    en: `Rewound to this checkpoint (${receipt.discardedCount} turns stashed)`,
  });

  return (
    <div
      role="region"
      aria-label={t('rewind.restore')}
      data-testid="rewind-restore-banner"
      data-rewind-id={receipt.rewindId}
      className={
        inline
          ? 'mt-4 w-full shrink-0'
          : 'shrink-0 px-9 py-1.5 @max-[440px]:px-3 @max-[401px]:px-2'
      }
    >
      <div
        className={
          inline
            ? 'flex w-full flex-wrap items-center justify-between gap-x-3 gap-y-1.5 rounded-sm border border-border bg-paper-inset px-3.5 py-2 text-xs'
            : 'mx-auto flex w-full max-w-[clamp(760px,64vw,960px)] flex-wrap items-center justify-between gap-x-3 gap-y-1.5 rounded-sm border border-border bg-paper-inset px-3.5 py-2 text-xs'
        }
      >
        <div className="flex min-w-0 flex-1 items-center gap-2 text-muted-foreground">
          <RotateCcw
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">{summaryText}</span>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="xs"
            data-testid="rewind-restore-btn"
            disabled={restoring}
            onClick={() => {
              onRestore(receipt.rewindId);
            }}
            className="h-6 gap-1 px-2 text-xs"
          >
            <RotateCcw aria-hidden className="size-3" />
            <span>
              {restoring
                ? t('rewind.restoring')
                : pick({ zh: '恢复对话', en: 'Restore' })}
            </span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="rewind-dismiss-btn"
            aria-label={t('rewind.dismissBanner')}
            disabled={restoring}
            onClick={onDismiss}
            className="h-6 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
          >
            <X aria-hidden className="size-3" />
            <span>{pick({ zh: '确认丢弃', en: 'Discard' })}</span>
          </Button>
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
