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
import type { Bot } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';

interface Props {
  sessionId: string;
  sessionRevision?: number;
  bot: Bot;
  bots: readonly Bot[];
  onUpdated: () => Promise<void> | void;
}

/** 新建空白项目会话的空态与负责 Bot 快捷切换器（走 `POST /v1/sessions/{sid}/handover`）。 */
export function EmptySessionOwnerPicker({
  sessionId,
  sessionRevision,
  bot,
  bots,
  onUpdated,
}: Props) {
  const shell = useShell();
  const { locale, t } = useI18n();
  const [updating, setUpdating] = useState(false);

  const enabledBots = bots.filter((item) => item.enabled && !item.archived_at);

  const handleSelectBot = async (nextBot: Bot) => {
    if (!shell || updating || nextBot.id === bot.id) return;
    setUpdating(true);
    try {
      await shell.api.handoverSession(sessionId, {
        target_bot_id: nextBot.id,
        handoff_strategy: 'latest_status',
        harness_policy: 'switch_on_next_turn',
        transfer_worktree: true,
        auto_start_run: false,
        expected_revision: sessionRevision,
      });
      await onUpdated();
      toast.success(`${t('session.ownerSet')} ${nextBot.name}`);
    } catch (error: unknown) {
      toast.error(describeError(error, locale).text);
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
              aria-label={`${t('session.owner')} ${bot.name}`}
              className="inline-flex h-7 items-center gap-1.5 rounded-full border border-border bg-card px-2.5 text-xs font-medium text-foreground shadow-sm transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
            >
              <BotAvatar
                botId={bot.id}
                icon={bot.icon}
                color={bot.color}
                avatar={bot.avatar_ref}
                name={bot.name}
                size="xs"
              />
              <span>{bot.name}</span>
              <span className="text-2xs font-normal text-muted-foreground">
                {harnessText(bot.default_harness_id)}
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
                    botId={candidate.id}
                    icon={candidate.icon}
                    color={candidate.color}
                    avatar={candidate.avatar_ref}
                    name={candidate.name}
                    size="xs"
                  />
                  <div className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate text-xs font-medium">
                      {candidate.name}
                    </span>
                    <span className="truncate text-2xs text-muted-foreground">
                      {candidate.role}
                    </span>
                  </div>
                  <span className="shrink-0 text-2xs text-muted-foreground">
                    {harnessText(candidate.default_harness_id)}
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
