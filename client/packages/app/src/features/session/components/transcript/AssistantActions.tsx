import { useQueryClient } from '@tanstack/react-query';
import { ArrowUp, GitFork, Reply } from 'lucide-react';
import { toast } from 'sonner';

import { CopyActionButton } from './CopyActionButton';
import { getSideChatState } from './side-chat-store';
import { getTranscriptState, type ReplyQuote } from './transcript-state';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { queryKeys, useBots, useSession } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { formatMessageTime } from '@/lib/i18n';
import { getWorkbenchActions } from '@/store/workbench';

interface Props {
  sessionId: string;
  stepKey: string;
  seq: number;
  nodeId?: string;
  text: string;
  at?: string;
  onReply?: (quote: ReplyQuote) => void;
}

function focusComposerInput(): void {
  requestAnimationFrame(() => {
    const node = document.getElementById('composer');
    if (node instanceof HTMLTextAreaElement) {
      node.focus();
      node.setSelectionRange(node.value.length, node.value.length);
      return;
    }
    if (node instanceof HTMLElement) {
      node.focus();
    }
  });
}

/**
 * AI 回复底部操作条：
 * 1. Copy（短暂绿色 Check + toast）
 * 2. Reply（在输入区顶部吸附可回跳引用条 `reply_to_node_id`）
 * 3. Fork from this response（`btw` 旁路对话并登记至 `side_chats` 索引）
 * 4. Scroll to top（平滑滚到该回复顶部）
 * 5. 发送时间（tabular-nums）
 */
export function AssistantActions({
  sessionId,
  stepKey,
  seq,
  nodeId,
  text,
  at,
  onReply,
}: Props) {
  const queryClient = useQueryClient();
  const { data: session } = useSession(sessionId);
  const { bots } = useBots({ include_paused: true });
  const { locale, t } = useI18n();

  const resolvedNodeId = nodeId ?? `nd_seq_${seq}`;
  const currentBot =
    (session?.bot_id
      ? bots.find((item) => item.id === session.bot_id)
      : null) ?? null;

  const handleReply = () => {
    const clean = text.replace(/\s+/g, ' ').trim();
    const authorName = currentBot?.name ?? session?.bot_name ?? null;
    const quote: ReplyQuote = {
      nodeId: resolvedNodeId,
      stepKey,
      seq,
      excerpt: clean.length > 120 ? `${clean.slice(0, 117)}…` : clean,
      fullText: text,
      authorLabel: authorName || undefined,
    };
    if (onReply) {
      onReply(quote);
    } else {
      getTranscriptState().setReplyQuote(sessionId, quote);
    }
    focusComposerInput();
  };

  const handleFork = () => {
    const current =
      session ??
      queryClient.getQueryData<Session>(queryKeys.session(sessionId));
    const baseTitle = current?.title.trim();
    const forkTabId = `fork:${sessionId}:${seq}`;
    const resolvedTitle = baseTitle || t('panel.tabFork');
    const resolvedBotId = current?.bot_id ?? bots[0]?.id ?? null;
    const excerpt = text.slice(0, 320);

    getSideChatState().ensureThread({
      id: forkTabId,
      sourceSessionId: sessionId,
      sourceSeq: seq,
      sourceNodeId: resolvedNodeId,
      botId: resolvedBotId,
      title: resolvedTitle,
      excerpt,
    });

    const forkTab = {
      id: forkTabId,
      kind: 'fork' as const,
      sourceSessionId: sessionId,
      sourceSeq: seq,
      sourceNodeId: resolvedNodeId,
      botId: resolvedBotId ?? undefined,
      title: resolvedTitle,
      excerpt,
    };
    if (resolvedBotId) {
      getWorkbenchActions().openToolTab(
        resolvedBotId,
        {
          kind: 'fork',
          id: forkTabId,
          title: resolvedTitle,
          sessionId,
          forkTab,
        },
        'secondary',
      );
    } else {
      getWorkbenchActions().openPanelTab(forkTab);
    }
    toast.success(t('msg.forked'));
  };

  const handleScrollTop = () => {
    const escaped =
      typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
        ? CSS.escape(stepKey)
        : stepKey.replaceAll('"', '\\"');
    const target = document.querySelector<HTMLElement>(
      `[data-step-key="${escaped}"]`,
    );
    if (!target) return;
    try {
      const reduced =
        typeof window !== 'undefined' &&
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      target.scrollIntoView({
        behavior: reduced ? 'auto' : 'smooth',
        block: 'start',
      });
    } catch {
      // jsdom 环境未实现 scrollIntoView
    }
  };

  return (
    <div className="mt-1.5 flex items-center gap-1 text-muted-foreground">
      <CopyActionButton text={text} />
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            aria-label={t('msg.reply')}
            onClick={handleReply}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <Reply aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('msg.reply')}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            aria-label={t('msg.fork')}
            onClick={handleFork}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <GitFork aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('msg.fork')}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            aria-label={t('msg.scrollTop')}
            onClick={handleScrollTop}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ArrowUp aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('msg.scrollTop')}</TooltipContent>
      </Tooltip>
      {at && (
        <span className="px-1 text-xs text-muted-foreground tabular-nums">
          {formatMessageTime(locale, at)}
        </span>
      )}
    </div>
  );
}
