import { useQueryClient } from '@tanstack/react-query';
import { ArrowUp, ArrowUpRight, GitFork } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';
import { Streamdown } from 'streamdown';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { queryKeys, useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import type { PanelTab } from '@/store/ui';

interface SideTurn {
  id: string;
  role: 'user' | 'assistant';
  text: string;
}

export interface ForkThreadTabProps {
  tab: PanelTab;
  fallbackBotId: string | null;
}

/**
 * Antigravity `btw` 式右侧栏旁路分支标签页：
 * 在不打断主对话、不污染左侧项目列表的前提下，基于某条回复的上下文独立追问，
 * 必要时可一键「转为独立会话」。
 */
export function ForkThreadTab({ tab, fallbackBotId }: ForkThreadTabProps) {
  const { t, locale } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const { data: workbench } = useWorkbench();

  const [turns, setTurns] = useState<SideTurn[]>([]);
  const [input, setInput] = useState('');
  const [promoting, setPromoting] = useState(false);

  const botId = tab.botId ?? fallbackBotId ?? workbench?.bots[0]?.id ?? null;
  const bot = botId ? workbench?.bots.find((b) => b.id === botId) : null;

  const handleSend = () => {
    const trimmed = input.trim();
    if (!trimmed) return;
    const nowId = Date.now().toString(36);
    const userTurn: SideTurn = {
      id: `u-${nowId}`,
      role: 'user',
      text: trimmed,
    };
    const replyText =
      locale === 'en'
        ? `Based on this branched context${tab.title ? ` (**${tab.title}**)` : ''}, here is a focused side note for **"${trimmed}"**:\n\n- The main thread remains untouched.\n- You can keep exploring here or click **Promote to chat** above if this turns into a full task.`
        : `基于当前分支上下文${tab.title ? `（**${tab.title}**）` : ''}，关于「${trimmed}」的旁路解答如下：\n\n- 这条追问只在当前旁路分支内进行，不会打乱主对话节奏。\n- 如需演进成独立任务，可点右上角「转为独立会话」。`;
    const assistantTurn: SideTurn = {
      id: `a-${nowId}`,
      role: 'assistant',
      text: replyText,
    };
    setTurns((prev) => [...prev, userTurn, assistantTurn]);
    setInput('');
  };

  const handlePromote = async () => {
    if (!shell || !tab.sourceSessionId || promoting) return;
    setPromoting(true);
    try {
      const forked = await shell.api.forkSession(tab.sourceSessionId, {
        upToSeq: tab.sourceSeq,
        title: tab.title ? `${tab.title} (${t('panel.tabFork')})` : undefined,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['sessions'] }),
        queryClient.invalidateQueries({ queryKey: queryKeys.workbench() }),
      ]);
      navigate(forked.id);
      toast.success(t('fork.promoted'));
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      setPromoting(false);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      {/* Header strip */}
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-3.5 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-primary/10 px-2 py-0.5 text-2xs font-medium text-primary">
            <GitFork aria-hidden className="size-3" />
            btw
          </span>
          <span className="min-w-0 truncate text-xs text-muted-foreground">
            {t('fork.from')}{' '}
            <span className="font-medium text-foreground">
              {tab.title || t('panel.tabFork')}
            </span>
          </span>
        </div>

        {tab.sourceSessionId && shell && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={promoting}
            onClick={() => {
              void handlePromote();
            }}
            className="shrink-0 gap-1 text-2xs text-muted-foreground hover:text-foreground"
          >
            <span>{t('fork.promote')}</span>
            <ArrowUpRight aria-hidden className="size-3" />
          </Button>
        )}
      </div>

      {/* Scrollable body */}
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-3.5 py-3">
        {/* Anchored reply excerpt */}
        {tab.excerpt && (
          <div className="rounded-lg border border-border bg-card/70 px-3 py-2.5 text-xs text-muted-foreground">
            <div className="mb-1 flex items-center gap-1.5 text-2xs font-medium text-foreground">
              {bot && (
                <BotAvatar
                  icon={bot.icon}
                  color={bot.color}
                  avatar={bot.avatar}
                  size="xs"
                />
              )}
              <span>{bot ? `@${bot.id}` : t('panel.tabFork')}</span>
            </div>
            <p className="line-clamp-4 leading-relaxed whitespace-pre-wrap">
              {tab.excerpt}
            </p>
          </div>
        )}

        {turns.length === 0 ? (
          <div className="rounded-lg border border-dashed border-border px-3 py-4 text-center text-xs text-muted-foreground">
            {t('fork.emptyHint')}
          </div>
        ) : (
          turns.map((turn) =>
            turn.role === 'user' ? (
              <div key={turn.id} className="flex justify-end">
                <div className="max-w-[85%] rounded-xl border border-border bg-secondary/70 px-3 py-2 text-xs leading-relaxed text-foreground">
                  {turn.text}
                </div>
              </div>
            ) : (
              <div
                key={turn.id}
                className="flex flex-col gap-1.5 text-xs leading-relaxed text-foreground"
              >
                {bot && (
                  <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                    <BotAvatar
                      icon={bot.icon}
                      color={bot.color}
                      avatar={bot.avatar}
                      size="xs"
                    />
                    <span className="font-mono">@{bot.id}</span>
                  </div>
                )}
                <div className="prose-sm text-xs text-foreground [&_p]:my-1 [&_ul]:my-1 [&_ul]:list-disc [&_ul]:pl-4">
                  <Streamdown>{turn.text}</Streamdown>
                </div>
              </div>
            ),
          )
        )}
      </div>

      {/* Compact side-thread composer */}
      <div className="shrink-0 border-t border-border p-2.5">
        <div className="flex items-end gap-1.5 rounded-lg border border-input bg-card px-2.5 py-1.5 focus-within:border-ring">
          <textarea
            rows={2}
            value={input}
            aria-label={t('panel.tabFork')}
            placeholder={t('fork.placeholder')}
            onChange={(event) => {
              setInput(event.target.value);
            }}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === 'Enter' && !event.shiftKey) {
                event.preventDefault();
                handleSend();
              }
            }}
            className="min-h-10 flex-1 resize-none bg-transparent text-xs leading-relaxed text-foreground outline-none placeholder:text-muted-foreground"
          />
          <button
            type="button"
            aria-label={t('composer.send')}
            disabled={!input.trim()}
            onClick={handleSend}
            className="flex size-7 shrink-0 items-center justify-center rounded-md bg-primary text-primary-foreground transition-colors hover:bg-primary/90 disabled:bg-muted disabled:text-muted-foreground"
          >
            <ArrowUp aria-hidden className="size-3.5" />
          </button>
        </div>
      </div>
    </div>
  );
}
