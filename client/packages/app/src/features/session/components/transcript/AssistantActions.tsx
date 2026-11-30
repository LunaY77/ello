import { useQueryClient } from '@tanstack/react-query';
import { ArrowUp, GitFork } from 'lucide-react';
import { useRef, useState } from 'react';
import { toast } from 'sonner';

import { CopyActionButton } from './CopyActionButton';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { queryKeys, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { formatMessageTime } from '@/lib/i18n';
import { navigate } from '@/lib/navigation';

interface Props {
  sessionId: string;
  stepKey: string;
  seq: number;
  text: string;
  at?: string;
}

/**
 * AI 回复底部操作条（精确对齐 Orca 顺序）：
 * 1. Copy（短暂绿色 Check + toast）
 * 2. Fork from this response（从此回复分支并跳转）
 * 3. Scroll to top（平滑滚到该回复顶部）
 * 4. 发送时间（tabular-nums）
 */
export function AssistantActions({ sessionId, stepKey, seq, text, at }: Props) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, t } = useI18n();
  const [forking, setForking] = useState(false);
  const forkingRef = useRef(false);

  const handleFork = async () => {
    if (!shell || forkingRef.current) return;
    forkingRef.current = true;
    setForking(true);
    try {
      const current = queryClient.getQueryData<Session>(
        queryKeys.session(sessionId),
      );
      const baseTitle = current?.title?.trim();
      const forked = await shell.api.forkSession(sessionId, {
        upToSeq: seq,
        title: baseTitle ? `${baseTitle} (${t('msg.fork')})` : undefined,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['sessions'] }),
        queryClient.invalidateQueries({ queryKey: queryKeys.workbench() }),
      ]);
      navigate(forked.id);
      toast.success(t('msg.forked'));
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      forkingRef.current = false;
      setForking(false);
    }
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
      target.scrollIntoView({ behavior: 'smooth', block: 'start' });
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
            aria-label={t('msg.fork')}
            disabled={!shell || forking}
            onClick={() => {
              void handleFork();
            }}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40"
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
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
