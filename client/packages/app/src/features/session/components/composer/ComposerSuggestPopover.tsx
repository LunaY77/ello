import {
  BookOpen,
  FileCode2,
  GitCompareArrows,
  GitFork,
  ListChecks,
  Minimize2,
  SearchCheck,
  Terminal,
} from 'lucide-react';
import type { ReactNode } from 'react';

import type {
  InlineSlashCommand,
  SuggestItem,
} from '../../model/composer-suggest';
import { baseName } from '../../model/session-meta';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

function commandIcon(command: InlineSlashCommand): ReactNode {
  switch (command) {
    case '/compact':
      return <Minimize2 aria-hidden className="size-3.5" />;
    case '/review':
      return <SearchCheck aria-hidden className="size-3.5" />;
    case '/plan':
      return <ListChecks aria-hidden className="size-3.5" />;
    case '/btw':
      return <GitFork aria-hidden className="size-3.5" />;
    case '/diff':
      return <GitCompareArrows aria-hidden className="size-3.5" />;
    case '/terminal':
      return <Terminal aria-hidden className="size-3.5" />;
    case '/soul':
      return <BookOpen aria-hidden className="size-3.5" />;
  }
}

export function ComposerSuggestPopover({
  kind,
  items,
  activeIndex,
  placement = 'top',
  onHover,
  onSelect,
}: {
  kind: 'mention' | 'slash';
  items: readonly SuggestItem[];
  activeIndex: number;
  placement?: 'top' | 'bottom';
  onHover: (index: number) => void;
  onSelect: (item: SuggestItem) => void;
}) {
  const { t, pick } = useI18n();

  const botItems = items
    .map((item, idx) => ({ item, idx }))
    .filter((entry) => entry.item.kind === 'bot');
  const fileItems = items
    .map((item, idx) => ({ item, idx }))
    .filter((entry) => entry.item.kind === 'file');

  return (
    <div
      role="listbox"
      aria-label={
        kind === 'slash' ? t('composer.slashCommands') : t('composer.pickBot')
      }
      className={cn(
        'absolute left-3 z-40 max-h-72 w-80 max-w-[calc(100%-24px)] overflow-y-auto rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg',
        placement === 'top' ? 'bottom-full mb-2' : 'top-full mt-1.5',
      )}
    >
      {items.length === 0 ? (
        <div className="px-2.5 py-2 text-xs text-muted-foreground">
          {t('composer.noMatches')}
        </div>
      ) : kind === 'slash' ? (
        <>
          <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
            {t('composer.slashCommands')}
          </div>
          {items.map((item, idx) => {
            if (item.kind !== 'command') return null;
            const highlighted = idx === activeIndex;
            return (
              <button
                key={item.id}
                type="button"
                role="option"
                aria-selected={highlighted}
                onMouseEnter={() => {
                  onHover(idx);
                }}
                onMouseDown={(event) => {
                  event.preventDefault();
                  onSelect(item);
                }}
                className={cn(
                  'flex w-full items-center gap-2.5 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                  highlighted
                    ? 'bg-accent text-accent-foreground'
                    : 'hover:bg-accent/60',
                )}
              >
                <span className="inline-flex shrink-0 text-muted-foreground">
                  {commandIcon(item.command)}
                </span>
                <span className="shrink-0 font-mono text-xs font-medium">
                  {item.command}
                </span>
                <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                  {t(item.descKey)}
                </span>
              </button>
            );
          })}
        </>
      ) : (
        <>
          {botItems.length > 0 && (
            <div>
              <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                {t('composer.mentionBots')}
              </div>
              {botItems.map(({ item, idx }) => {
                if (item.kind !== 'bot') return null;
                const highlighted = idx === activeIndex;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="option"
                    aria-selected={highlighted}
                    onMouseEnter={() => {
                      onHover(idx);
                    }}
                    onMouseDown={(event) => {
                      event.preventDefault();
                      onSelect(item);
                    }}
                    className={cn(
                      'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                      highlighted
                        ? 'bg-accent text-accent-foreground'
                        : 'hover:bg-accent/60',
                    )}
                  >
                    <BotAvatar
                      icon={item.bot.icon}
                      color={item.bot.color}
                      avatar={item.bot.avatar}
                      size="sm"
                    />
                    <span className="shrink-0 font-mono text-xs font-medium">
                      @{item.bot.id}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                      {pick(item.bot.role)}
                    </span>
                  </button>
                );
              })}
            </div>
          )}

          {fileItems.length > 0 && (
            <div
              className={cn(
                botItems.length > 0 && 'mt-1 border-t border-border pt-1',
              )}
            >
              <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                {t('composer.mentionFiles')}
              </div>
              {fileItems.map(({ item, idx }) => {
                if (item.kind !== 'file') return null;
                const highlighted = idx === activeIndex;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="option"
                    aria-selected={highlighted}
                    onMouseEnter={() => {
                      onHover(idx);
                    }}
                    onMouseDown={(event) => {
                      event.preventDefault();
                      onSelect(item);
                    }}
                    className={cn(
                      'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                      highlighted
                        ? 'bg-accent text-accent-foreground'
                        : 'hover:bg-accent/60',
                    )}
                  >
                    <FileCode2
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="shrink-0 font-mono text-xs font-medium">
                      {baseName(item.path)}
                    </span>
                    <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
                      {item.path}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </>
      )}
    </div>
  );
}
