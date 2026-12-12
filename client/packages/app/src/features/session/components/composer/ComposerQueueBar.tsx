import {
  BookMarked,
  Bot,
  CornerDownRight,
  FileCode2,
  ImageIcon,
  ListEnd,
  MessageSquare,
  Pencil,
  Send,
  Terminal,
  X,
} from 'lucide-react';

import { isHumanComposerQueueItem } from './queue-filter';

import { BotAvatar } from '@/components/bot-avatar';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot as BotEntity } from '@/lib/api';
import {
  formatSegmentDisplayLabel,
  type ComposerSegment,
  type QueuedComposerItem,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

function queueTokenClass(
  _type: Exclude<ComposerSegment, { type: 'text' }>['type'],
): string {
  return 'ello-composer-token--neutral';
}

export interface ComposerQueueBarProps {
  items: readonly QueuedComposerItem[];
  bots?: readonly BotEntity[];
  onPromoteHead: () => void;
  onRecallItem: (id: string) => void;
  onRemoveItem: (id: string) => void;
}

/** 运行中追问排队条：展示无符号芯片预览、队首即时发射（⇧⌘↩）与末条撤回编辑（⌥↑）。 */
export function ComposerQueueBar({
  items,
  bots = [],
  onPromoteHead,
  onRecallItem,
  onRemoveItem,
}: ComposerQueueBarProps) {
  const { t } = useI18n();
  const visibleItems = items.filter((item) => isHumanComposerQueueItem(item));
  if (visibleItems.length === 0) return null;

  const lastItem = visibleItems[visibleItems.length - 1];
  const recallHint = t('composer.queueRecallHint');
  const recallLabel = recallHint.replace(/^⌥↑\s*/, '');

  return (
    <div
      data-testid="composer-queue-bar"
      className="flex flex-col gap-1 border-b border-border/80 bg-muted/35 px-3 py-2"
    >
      <div className="flex items-center justify-between gap-2 text-2xs">
        <span className="font-medium text-muted-foreground tabular-nums">
          {t('composer.queueCount', { n: visibleItems.length })}
        </span>
        <div className="flex items-center gap-2">
          <button
            type="button"
            data-testid="composer-queue-recall-last"
            aria-label={recallHint}
            onClick={() => {
              if (lastItem) onRecallItem(lastItem.id);
            }}
            className="inline-flex h-5 items-center gap-1 rounded-[5px] px-1.5 text-2xs font-medium text-muted-foreground transition-[transform,background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
          >
            <span className="font-mono">⌥↑</span>
            <span>{recallLabel}</span>
          </button>
          <button
            type="button"
            onClick={onPromoteHead}
            className="inline-flex h-5 items-center gap-1 rounded-[5px] border border-border bg-card px-1.5 text-2xs font-medium text-foreground transition-[transform,background-color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
          >
            <Send aria-hidden className="size-2.5" />
            <span>{t('composer.queuePromoteNow')}</span>
            <span className="font-mono text-muted-foreground">⇧⌘↩</span>
          </button>
        </div>
      </div>

      <div className="flex flex-col gap-1">
        {visibleItems.map((item, idx) => (
          <div
            key={item.id}
            data-testid="composer-queue-item"
            className="ello-enter-chip flex items-center gap-2 rounded-md border border-border/70 bg-card px-2 py-1 text-xs"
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

            <span className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden text-foreground">
              {item.segments.length > 0 ? (
                item.segments.map((segment, segIdx) => {
                  if (segment.type === 'text') {
                    return (
                      <span key={`t-${segIdx}`} className="truncate">
                        {segment.text}
                      </span>
                    );
                  }
                  const label = formatSegmentDisplayLabel(segment);
                  const bot =
                    segment.type === 'bot_mention'
                      ? bots.find((b) => b.id === segment.bot_id)
                      : undefined;
                  return (
                    <span
                      key={`k-${segIdx}-${label}`}
                      data-composer-queue-token="true"
                      data-token-kind={segment.type}
                      className={cn(
                        'inline-flex h-[18px] max-w-[140px] shrink-0 items-center gap-1 rounded-sm border px-1 font-mono text-2xs leading-none font-medium text-foreground',
                        queueTokenClass(segment.type),
                      )}
                    >
                      {segment.type === 'bot_mention' ? (
                        bot ? (
                          <BotAvatar
                            botId={bot.id}
                            icon={bot.icon}
                            color={bot.color}
                            avatar={bot.avatar_ref}
                            name={bot.name}
                            size="xs"
                            className="size-3 shrink-0 [&>svg]:size-2"
                          />
                        ) : (
                          <Bot
                            aria-hidden
                            className="size-2.5 shrink-0 text-muted-foreground"
                          />
                        )
                      ) : segment.type === 'file_mention' ? (
                        <FileCode2
                          aria-hidden
                          className="size-2.5 shrink-0 text-muted-foreground"
                        />
                      ) : segment.type === 'chat_mention' ? (
                        <MessageSquare
                          aria-hidden
                          className="size-2.5 shrink-0 text-muted-foreground"
                        />
                      ) : segment.type === 'slash_command' ? (
                        <Terminal
                          aria-hidden
                          className="size-2.5 shrink-0 text-muted-foreground"
                        />
                      ) : segment.type === 'image_ref' ? (
                        <ImageIcon
                          aria-hidden
                          className="size-2.5 shrink-0 text-muted-foreground"
                        />
                      ) : (
                        <BookMarked
                          aria-hidden
                          className="size-2.5 shrink-0 text-muted-foreground"
                        />
                      )}
                      <span className="truncate">{label}</span>
                      {segment.type === 'bot_mention' &&
                        segment.session_title && (
                          <span className="max-w-[72px] truncate font-sans text-2xs font-normal text-muted-foreground">
                            · {segment.session_title}
                          </span>
                        )}
                    </span>
                  );
                })
              ) : (
                <span className="truncate">
                  {item.plainText || `#${idx + 1}`}
                </span>
              )}
            </span>

            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('composer.queueEditItem')}
                  onClick={() => {
                    onRecallItem(item.id);
                  }}
                  className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-[transform,background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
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
                  className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-[transform,background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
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
