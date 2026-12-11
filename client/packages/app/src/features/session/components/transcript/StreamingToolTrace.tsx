import {
  BookOpen,
  Check,
  ChevronRight,
  CircleAlert,
  CircleSlash,
  Clock,
  FileText,
  PenLine,
  Search,
  SquareTerminal,
  Wrench,
  X,
} from 'lucide-react';
import { memo, useState } from 'react';

import { Breathing } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import type { StreamToolItem } from '@/store/stream-buffer';
import { cn } from '@/utils/cn';

const RECENT_VISIBLE_LIMIT = 6;

function resolveToolIcon(name: string) {
  const lowered = name.toLowerCase();
  if (
    lowered.includes('bash') ||
    lowered.includes('shell') ||
    lowered.includes('command') ||
    lowered.includes('exec') ||
    lowered.includes('terminal')
  ) {
    return SquareTerminal;
  }
  if (lowered === 'read' || lowered.includes('read_file')) return FileText;
  if (
    lowered === 'edit' ||
    lowered === 'write' ||
    lowered.includes('file_change') ||
    lowered.includes('patch')
  ) {
    return PenLine;
  }
  if (
    lowered.includes('glob') ||
    lowered.includes('grep') ||
    lowered.includes('search') ||
    lowered.includes('find')
  ) {
    return Search;
  }
  if (lowered.includes('skill')) return BookOpen;
  if (lowered.includes('task') || lowered.includes('wait')) return Clock;
  return Wrench;
}

export interface StreamingToolTraceProps {
  tools: readonly StreamToolItem[];
  live: boolean;
}

/**
 * 运行中实时工具调用活动轨迹（兼容 Claude / AGY / Codex / Native 四大引擎 SSE 工具事件）：
 * 无外框左竖线层级，超过 6 条时默认展示最近 6 条（且始终保留所有运行中/失败项），
 * 支持一键展开全部历史调用，兼顾 68+ 长耗时工具调用的可观测性与页面简洁度。
 */
export const StreamingToolTrace = memo(function StreamingToolTrace({
  tools,
  live,
}: StreamingToolTraceProps) {
  const { pick } = useI18n();
  const [showAll, setShowAll] = useState(false);

  if (tools.length === 0) return null;

  const runningCount = tools.filter((t) => t.outcome === 'running').length;
  const failedCount = tools.filter((t) => t.outcome === 'failed').length;
  const visibleTools = (() => {
    if (showAll || tools.length <= RECENT_VISIBLE_LIMIT) return tools;
    // 始终保留所有正在运行或失败的调用，再用最近的其余调用按时间序补齐至上限。
    const pinnedIndices = new Set<number>();
    for (let i = 0; i < tools.length; i += 1) {
      const item = tools[i];
      if (item && (item.outcome === 'running' || item.outcome === 'failed')) {
        pinnedIndices.add(i);
      }
    }
    for (
      let i = tools.length - 1;
      i >= 0 && pinnedIndices.size < RECENT_VISIBLE_LIMIT;
      i -= 1
    ) {
      pinnedIndices.add(i);
    }
    return tools.filter((_, idx) => pinnedIndices.has(idx));
  })();
  const hiddenCount = tools.length - visibleTools.length;

  return (
    <div
      data-testid="streaming-tool-trace"
      className="flex flex-col gap-1 text-xs text-muted-foreground"
    >
      <div className="flex items-center gap-1.5">
        {live && runningCount > 0 ? (
          <Breathing
            label={pick({ zh: '正在执行工具', en: 'Running tools' })}
          />
        ) : null}
        <span className="font-medium tabular-nums">
          {runningCount > 0
            ? pick({
                zh: `正在执行工具 · 共 ${tools.length} 次`,
                en: `Running tools · ${tools.length} calls`,
              })
            : pick({
                zh: `已执行 ${tools.length} 次工具调用`,
                en: `${tools.length} tool ${tools.length === 1 ? 'call' : 'calls'}`,
              })}
        </span>
        {failedCount > 0 && (
          <span className="text-2xs text-destructive tabular-nums">
            {pick({
              zh: `${failedCount} 项失败`,
              en: `${failedCount} failed`,
            })}
          </span>
        )}
      </div>

      <div className="ml-1.5 space-y-0.5 border-l border-border pl-3">
        {hiddenCount > 0 && (
          <button
            type="button"
            onClick={() => {
              setShowAll(true);
            }}
            className="flex h-6 items-center gap-1 rounded-sm text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight aria-hidden className="size-2.5 shrink-0" />
            <span>
              {pick({
                zh: `展开更早的 ${hiddenCount} 次调用`,
                en: `Show ${hiddenCount} earlier calls`,
              })}
            </span>
          </button>
        )}

        {visibleTools.map((tool) => {
          const Icon = resolveToolIcon(tool.name);
          const subtitle = tool.argumentsSummary || tool.outputSummary;
          return (
            <div
              key={tool.callId}
              data-testid="streaming-tool-row"
              data-tool-outcome={tool.outcome}
              className="flex h-6 min-w-0 items-center gap-1.5 text-xs"
            >
              <Icon
                aria-hidden
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="shrink-0 font-medium text-foreground">
                {tool.displayTitle}
              </span>
              {subtitle && (
                <span className="min-w-0 truncate font-mono text-muted-foreground">
                  {subtitle}
                </span>
              )}
              <span className="ml-auto flex shrink-0 items-center pl-2">
                <StreamingToolOutcomeBadge outcome={tool.outcome} />
              </span>
            </div>
          );
        })}

        {showAll && tools.length > RECENT_VISIBLE_LIMIT && (
          <button
            type="button"
            onClick={() => {
              setShowAll(false);
            }}
            className="flex h-6 items-center gap-1 rounded-sm text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden
              className="size-2.5 shrink-0 -rotate-90"
            />
            <span>{pick({ zh: '仅看最近 6 条', en: 'Show recent 6' })}</span>
          </button>
        )}
      </div>
    </div>
  );
});

function StreamingToolOutcomeBadge({
  outcome,
}: {
  outcome: StreamToolItem['outcome'];
}) {
  const { pick } = useI18n();
  switch (outcome) {
    case 'running':
      return <Breathing label={pick({ zh: '执行中', en: 'Running' })} />;
    case 'ok':
      return (
        <Check
          aria-label={pick({ zh: '完成', en: 'Done' })}
          className="size-3 text-muted-foreground/65"
        />
      );
    case 'failed':
      return (
        <span className="inline-flex items-center gap-0.5 text-2xs text-destructive">
          <X aria-hidden className="size-3 text-destructive" />
          {pick({ zh: '失败', en: 'Failed' })}
        </span>
      );
    case 'cancelled':
      return (
        <CircleSlash
          aria-label={pick({ zh: '已取消', en: 'Cancelled' })}
          className="size-3 text-muted-foreground"
        />
      );
    case 'interrupted':
      return (
        <span
          className={cn(
            'inline-flex items-center gap-0.5 text-2xs text-warning',
          )}
        >
          <CircleAlert aria-hidden className="size-3" />
          {pick({ zh: '已打断', en: 'Interrupted' })}
        </span>
      );
  }
}
