import { CornerDownRight, ListEnd, Pencil, Send, X } from 'lucide-react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { QueuedComposerItem } from '@/lib/composer';
import { cn } from '@/utils/cn';

export interface ComposerQueueBarProps {
  items: readonly QueuedComposerItem[];
  onPromoteHead: () => void;
  onRecallItem: (id: string) => void;
  onRemoveItem: (id: string) => void;
}

/** 运行中追问排队条：展示待发送队列、队首即时发射（⇧⌘↩）与末条撤回编辑（⌥↑）。 */
export function ComposerQueueBar({
  items,
  onPromoteHead,
  onRecallItem,
  onRemoveItem,
}: ComposerQueueBarProps) {
  const { t } = useI18n();
  if (items.length === 0) return null;

  return (
    <div
      data-testid="composer-queue-bar"
      className="flex flex-col gap-1 border-b border-border/80 bg-muted/35 px-3 py-2"
    >
      <div className="flex items-center justify-between gap-2 text-2xs">
        <span className="font-medium text-muted-foreground tabular-nums">
          {t('composer.queueCount', { n: items.length })}
        </span>
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">
            {t('composer.queueRecallHint')}
          </span>
          <button
            type="button"
            onClick={onPromoteHead}
            className="inline-flex h-5 items-center gap-1 rounded-sm border border-border bg-card px-1.5 text-2xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
          >
            <Send aria-hidden className="size-2.5" />
            <span>{t('composer.queuePromoteNow')}</span>
            <span className="font-mono text-muted-foreground">⇧⌘↩</span>
          </button>
        </div>
      </div>

      <div className="flex flex-col gap-1">
        {items.map((item, idx) => (
          <div
            key={item.id}
            data-testid="composer-queue-item"
            className="flex items-center gap-2 rounded-md border border-border/70 bg-card px-2 py-1 text-xs"
          >
            <span
              className={cn(
                'inline-flex shrink-0 items-center gap-0.5 rounded-sm px-1 py-0.25 text-2xs font-medium',
                item.deliveryMode === 'steer'
                  ? 'bg-running/15 text-foreground'
                  : 'bg-secondary text-muted-foreground',
              )}
            >
              {item.deliveryMode === 'steer' ? (
                <CornerDownRight aria-hidden className="size-2.5" />
              ) : (
                <ListEnd aria-hidden className="size-2.5" />
              )}
              <span>
                {item.deliveryMode === 'steer'
                  ? t('composer.steer')
                  : t('composer.queue')}
              </span>
            </span>

            <span className="min-w-0 flex-1 truncate text-foreground">
              {item.plainText || `#${idx + 1}`}
            </span>

            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('composer.queueEditItem')}
                  onClick={() => {
                    onRecallItem(item.id);
                  }}
                  className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Pencil aria-hidden className="size-3" />
                </button>
              </TooltipTrigger>
              <TooltipContent>{t('composer.queueEditItem')}</TooltipContent>
            </Tooltip>

            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('composer.queueRemoveItem')}
                  onClick={() => {
                    onRemoveItem(item.id);
                  }}
                  className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <X aria-hidden className="size-3" />
                </button>
              </TooltipTrigger>
              <TooltipContent>{t('composer.queueRemoveItem')}</TooltipContent>
            </Tooltip>
          </div>
        ))}
      </div>
    </div>
  );
}
