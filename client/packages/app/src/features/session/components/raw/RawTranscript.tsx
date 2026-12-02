import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown } from 'lucide-react';
import { useMemo, useRef } from 'react';

import type { ChildTask } from '../../model/child';
import {
  buildRawSteps,
  type RawEnvelope,
  type RawStep,
} from '../../model/claude-code';
import {
  observeVirtualRect,
  useStickyScroll,
} from '../../model/use-sticky-scroll';
import { EventCard } from '../transcript/Blocks';

import { RawStepView } from './RawStepView';

import { Breathing } from '@/components/status';
import { harnessText } from '@/lib/delegation';

interface Props {
  sessionId: string;
  harness?: string;
  /** 已经结束的运行：其中没有结果的工具调用显示成被打断。 */
  endedRuns: ReadonlySet<string>;
  running: boolean;
  /** Ello 交代的任务（来自会话记录），放在它叫起的那次运行的过程前面。 */
  tasks?: readonly ChildTask[];
  /** 可选原始记录（v2 统一流式架构下默认由 Transcript 直接渲染，此组件仅保留兼容展示）。 */
  lines?: readonly RawEnvelope[];
}

const NO_TASKS: readonly ChildTask[] = [];
const NO_LINES: readonly RawEnvelope[] = [];
const INITIAL_RECT = { width: 800, height: 600 };

type Entry =
  | { kind: 'task'; key: string; task: ChildTask }
  | { kind: 'step'; key: string; step: RawStep };

/** 任务与过程按运行排好：每件任务后面接它那次运行的过程；对不上任务的运行接在最后。 */
function arrange(
  tasks: readonly ChildTask[],
  steps: readonly RawStep[],
): Entry[] {
  const byRun = new Map<string, RawStep[]>();
  for (const step of steps) {
    const list = byRun.get(step.runId) ?? [];
    list.push(step);
    byRun.set(step.runId, list);
  }
  const entries: Entry[] = [];
  const placed = new Set<string>();
  for (const task of tasks) {
    entries.push({ kind: 'task', key: `task:${task.key}`, task });
    if (task.runId && !placed.has(task.runId)) {
      placed.add(task.runId);
      for (const step of byRun.get(task.runId) ?? [])
        entries.push({ kind: 'step', key: step.key, step });
    }
  }
  for (const step of steps)
    if (!placed.has(step.runId))
      entries.push({ kind: 'step', key: step.key, step });
  return entries;
}

/**
 * 外部 Harness（Claude Code / Antigravity）子会话原始过程渲染视图（虚拟列表 + 统一贴底跟随）。
 */
export function RawTranscript({
  sessionId,
  harness = 'claude',
  endedRuns,
  running,
  tasks = NO_TASKS,
  lines = NO_LINES,
}: Props) {
  const label = harnessText(harness);
  const { steps } = useMemo(
    () => buildRawSteps(lines, endedRuns),
    [lines, endedRuns],
  );
  const entries = useMemo(() => arrange(tasks, steps), [tasks, steps]);
  const scrollerRef = useRef<HTMLDivElement>(null);

  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollerRef.current,
    estimateSize: () => 56,
    overscan: 8,
    initialRect: INITIAL_RECT,
    observeElementRect: observeVirtualRect,
    getItemKey: (index) => entries[index]?.key ?? index,
  });

  const { showJump, toBottom, onScroll } = useStickyScroll({
    scrollerRef,
    sessionId: `raw:${sessionId}`,
    itemCount: entries.length,
    firstKey: entries[0]?.key ?? null,
    contentVersion: `${virtualizer.getTotalSize()}:${running}`,
  });

  return (
    <div className="relative min-h-0 flex-1">
      <div
        ref={scrollerRef}
        onScroll={onScroll}
        role="log"
        aria-live="off"
        aria-label={`${label} 的过程`}
        className="h-full overflow-y-auto"
      >
        <div className="mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-col gap-3 px-6 pt-6 pb-8">
          {entries.length === 0 && (
            <p className="py-16 text-center text-sm text-muted-foreground">
              {running ? `${label} 正在启动…` : '这个任务没有留下过程记录。'}
            </p>
          )}
          {entries.length > 0 && (
            <div
              style={{
                height: `${virtualizer.getTotalSize()}px`,
                position: 'relative',
                width: '100%',
              }}
            >
              {virtualizer.getVirtualItems().map((virtualItem) => {
                const entry = entries[virtualItem.index];
                if (!entry) return null;
                return (
                  <div
                    key={virtualItem.key}
                    data-index={virtualItem.index}
                    ref={virtualizer.measureElement}
                    className={virtualItem.index > 0 ? 'pt-3' : undefined}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      transform: `translateY(${virtualItem.start}px)`,
                    }}
                  >
                    {entry.kind === 'task' ? (
                      <EventCard
                        sessionId={sessionId}
                        stepKey={entry.task.key}
                        input={entry.task.input}
                        at={entry.task.at}
                      />
                    ) : (
                      <RawStepView
                        sessionId={sessionId}
                        step={entry.step}
                        harness={harness}
                      />
                    )}
                  </div>
                );
              })}
            </div>
          )}
          {steps.length === 0 && entries.length > 0 && (
            <p className="text-xs text-muted-foreground">
              {running ? `${label} 正在启动…` : '这个任务没有留下过程记录。'}
            </p>
          )}
          {running && (
            <div
              aria-hidden
              className="flex items-center gap-2 text-xs text-muted-foreground"
            >
              <Breathing />
              <span>{label} 运行中</span>
            </div>
          )}
        </div>
      </div>
      {showJump && (
        <button
          type="button"
          aria-label="滚动到最新内容"
          onClick={() => {
            toBottom(true);
          }}
          className="absolute right-6 bottom-4 flex size-8 items-center justify-center rounded-full border border-border bg-popover text-muted-foreground shadow-lg transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ArrowDown className="size-4" />
          {running && <Breathing className="absolute -top-0.5 -right-0.5" />}
        </button>
      )}
    </div>
  );
}
