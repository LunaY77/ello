import { Check, ChevronDown, MessageSquare } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES, type WorkbenchBot } from '@/lib/api';
import { describeError } from '@/lib/errors';

interface Props {
  sessionId: string;
  bot: WorkbenchBot;
  bots: readonly WorkbenchBot[];
  onUpdated: () => Promise<void> | void;
}

/** 新建空白项目会话的空态与负责 Bot 快捷切换器。 */
export function EmptySessionOwnerPicker({
  sessionId,
  bot,
  bots,
  onUpdated,
}: Props) {
  const shell = useShell();
  const { t, pick } = useI18n();
  const [updating, setUpdating] = useState(false);

  const enabledBots = bots.filter((item) => item.enabled);

  const handleSelectBot = async (nextBot: WorkbenchBot) => {
    if (!shell || updating || nextBot.id === bot.id) return;
    setUpdating(true);
    try {
      await shell.api.updateSessionMeta(sessionId, {
        botId: nextBot.id,
        model: nextBot.model,
        effort: nextBot.effort,
        fast: nextBot.fast,
      });
      await onUpdated();
      toast.success(`${t('session.ownerSet')} @${nextBot.id}`);
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      setUpdating(false);
    }
  };

  return (
    <div className="flex flex-col items-center justify-center gap-3 py-16 text-center">
      <div className="flex size-10 items-center justify-center rounded-xl border border-border bg-muted/60 text-muted-foreground">
        <MessageSquare aria-hidden className="size-4" />
      </div>
      <div className="flex flex-col gap-1">
        <p className="text-sm font-medium text-foreground">
          {t('session.emptyTitle')}
        </p>
        <p className="text-xs text-muted-foreground">
          {t('session.emptyHint')}
        </p>
      </div>
      <div className="mt-1 flex items-center gap-2 text-xs">
        <span className="text-muted-foreground">{t('session.owner')}</span>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              disabled={updating}
              aria-label={`${t('session.owner')} @${bot.id}`}
              className="inline-flex h-7 items-center gap-1.5 rounded-full border border-border bg-card px-2.5 text-xs font-medium text-foreground shadow-sm transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
            >
              <BotAvatar
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar}
                size="xs"
              />
              <span>@{bot.id}</span>
              <span className="text-2xs font-normal text-muted-foreground">
                {HARNESSES[bot.engine].short}
              </span>
              <ChevronDown
                aria-hidden
                className="size-3 text-muted-foreground"
              />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="center" className="w-64">
            {enabledBots.map((candidate) => {
              const selected = candidate.id === bot.id;
              return (
                <DropdownMenuItem
                  key={candidate.id}
                  onSelect={() => {
                    void handleSelectBot(candidate);
                  }}
                  className="flex items-center gap-2 py-2"
                >
                  <BotAvatar
                    icon={candidate.icon}
                    color={candidate.color}
                    avatar={candidate.avatar}
                    size="xs"
                  />
                  <div className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate text-xs font-medium">
                      @{candidate.id}
                    </span>
                    <span className="truncate text-2xs text-muted-foreground">
                      {pick(candidate.role)}
                    </span>
                  </div>
                  <span className="shrink-0 text-2xs text-muted-foreground">
                    {HARNESSES[candidate.engine].short}
                  </span>
                  {selected && (
                    <Check
                      aria-hidden
                      className="size-3.5 shrink-0 text-primary"
                    />
                  )}
                </DropdownMenuItem>
              );
            })}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  );
}
