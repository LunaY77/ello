import { ArrowUpRight, GitFork, Trash2 } from 'lucide-react';
import { useState } from 'react';

import type { SideChatThread } from './side-chat-store';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { formatMessageTime } from '@/lib/i18n';
import { cn } from '@/utils/cn';

export interface SideChatsPopoverProps {
  sideChats: readonly SideChatThread[];
  onOpenSideChat: (thread: SideChatThread) => void;
  onOpenPromoted?: (sessionId: string) => void;
  onDeleteSideChat?: (sideChatId: string) => void;
}

/**
 * 会话详情里的 `side_chats` 索引条弹窗（FE-P0-7）：
 * 汇总当前主会话派生的全部 `btw` 旁路对话，展示轮次数与状态（进行中 / 待审批 / 已回并 / 已转正），
 * 支持一键唤回、跳转已转正会话或移除记录。
 */
export function SideChatsPopover({
  sideChats,
  onOpenSideChat,
  onOpenPromoted,
  onDeleteSideChat,
}: SideChatsPopoverProps) {
  const { locale, t } = useI18n();
  const [open, setOpen] = useState(false);

  if (sideChats.length === 0) return null;

  const statusLabel = (status: SideChatThread['status']): string => {
    switch (status) {
      case 'streaming':
        return t('fork.statusStreaming');
      case 'awaiting_approval':
        return t('fork.statusApproval');
      case 'merged':
        return t('fork.statusMerged');
      case 'promoted':
        return t('fork.statusPromoted');
      default:
        return t('fork.statusActive');
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={`${t('fork.sideChatsLabel')} (${sideChats.length})`}
          data-testid="side-chats-trigger"
          className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-1.5 text-xs text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring @[560px]:px-2"
        >
          <GitFork aria-hidden className="size-3.5 shrink-0" />
          <span className="hidden @[560px]:inline">
            {t('fork.sideChatsLabel')}
          </span>
          <span className="font-mono text-2xs tabular-nums">
            {sideChats.length}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-[320px] p-2">
        <div className="mb-1.5 flex items-center justify-between px-1.5 text-xs font-medium text-foreground">
          <span>{t('fork.sideChatsLabel')}</span>
          <span className="font-mono text-2xs text-muted-foreground tabular-nums">
            {sideChats.length}
          </span>
        </div>

        <ul className="max-h-64 space-y-1 overflow-y-auto">
          {sideChats.map((thread) => {
            const turnCount = Math.ceil(thread.turns.length / 2);
            return (
              <li
                key={thread.id}
                className="group flex items-center gap-1 rounded-md px-1.5 py-1.5 transition-colors duration-[150ms] hover:bg-accent/60"
              >
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    onOpenSideChat(thread);
                  }}
                  className="min-w-0 flex-1 text-left focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-xs font-medium text-foreground">
                      {thread.title || t('panel.tabFork')}
                    </span>
                    <span
                      className={cn(
                        'shrink-0 text-2xs',
                        thread.status === 'awaiting_approval'
                          ? 'text-destructive'
                          : thread.status === 'merged' ||
                              thread.status === 'promoted'
                            ? 'text-success'
                            : 'text-muted-foreground',
                      )}
                    >
                      {statusLabel(thread.status)}
                    </span>
                  </div>
                  <div className="mt-0.5 flex items-center gap-2 text-2xs text-muted-foreground tabular-nums">
                    <span>{t('fork.sideChatTurns', { n: turnCount })}</span>
                    <span>·</span>
                    <span>{formatMessageTime(locale, thread.updatedAt)}</span>
                  </div>
                </button>

                {thread.promotedSessionId && onOpenPromoted && (
                  <button
                    type="button"
                    aria-label={t('fork.openPromoted')}
                    onClick={() => {
                      const sid = thread.promotedSessionId;
                      setOpen(false);
                      if (sid) onOpenPromoted(sid);
                    }}
                    className="flex size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-background hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <ArrowUpRight aria-hidden className="size-3.5" />
                  </button>
                )}

                {onDeleteSideChat && (
                  <button
                    type="button"
                    aria-label={`${t('fork.deleteSideChat')} ${thread.title}`}
                    onClick={() => {
                      onDeleteSideChat(thread.id);
                    }}
                    className="flex size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground opacity-0 transition-opacity duration-[150ms] group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-background hover:text-destructive focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <Trash2 aria-hidden className="size-3" />
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
