import { useQueryClient } from '@tanstack/react-query';
import { ArrowUp, GitFork } from 'lucide-react';
import { toast } from 'sonner';

import { CopyActionButton } from './CopyActionButton';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { queryKeys, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { formatMessageTime } from '@/lib/i18n';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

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
 * 2. Fork from this response（Antigravity `btw` 式右侧栏旁路分支标签页）
 * 3. Scroll to top（平滑滚到该回复顶部）
 * 4. 发送时间（tabular-nums）
 */
export function AssistantActions({ sessionId, stepKey, seq, text, at }: Props) {
  const queryClient = useQueryClient();
  const { data: workbench } = useWorkbench();
  const { locale, t } = useI18n();

  const handleFork = () => {
    const current = queryClient.getQueryData<Session>(
      queryKeys.session(sessionId),
    );
    const baseTitle = current?.title?.trim();
    const meta = workbench?.sessionMeta[sessionId];
    const forkTabId = `fork:${sessionId}:${seq}`;
    getPrefsState().setRightPanelOpen(true);
    getUiState().openPanelTab({
      id: forkTabId,
      kind: 'fork',
      sourceSessionId: sessionId,
      sourceSeq: seq,
      botId: meta?.botId ?? workbench?.bots[0]?.id,
      title: baseTitle || t('panel.tabFork'),
      excerpt: text.slice(0, 320),
    });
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
            onClick={handleFork}
            className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
