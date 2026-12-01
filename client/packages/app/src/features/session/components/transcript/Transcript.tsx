import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown } from 'lucide-react';
import { useCallback, useMemo, useRef, type ReactNode } from 'react';

import { visibleDrafts } from '../../model/drafts';
import { placeOutbox } from '../../model/outbox-placement';
import { buildSteps, type Step, type StepsResult } from '../../model/steps';
import {
  observeVirtualRect,
  useStickyScroll,
} from '../../model/use-sticky-scroll';
import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { DraftView } from './DraftView';
import { OutboxItem } from './OutboxItem';
import { PendingMessage } from './PendingMessage';
import { ActivityLine, StepView } from './StepView';

import { Breathing } from '@/components/status';
import { useNow } from '@/hooks/use-now';
import type { OutboxRow } from '@/lib/api';
import type { Draft, Outgoing } from '@/store/shell';
import { cn } from '@/utils/cn';

const NO_DRAFTS: readonly Draft[] = [];
const NO_OUTBOX: readonly OutboxRow[] = [];
const INITIAL_RECT = { width: 800, height: 600 };

interface Props {
  sessionId: string;
  transcript: TranscriptData;
  /** 可选：由父级预先计算好的步骤结果，避免重复计算。 */
  stepsResult?: StepsResult;
  /** 发往这个会话、记录里还没出现的消息，按发出顺序。 */
  outgoing: readonly Outgoing[];
  /** 会话对象上的 `running_run_id`：服务说它在跑。 */
  runningRunId: string | null;
  /** 流式输出的实时响应，接在记录后面显示；只用于显示。 */
  drafts?: readonly Draft[];
  /** 这个会话产生的待发送队列行（主动消息、投递状态），按时间穿插进对话。 */
  outbox?: readonly OutboxRow[];
  /** 可选自定义空态内容（例如新建项目对话的负责 Bot 切换器）。 */
  emptyState?: ReactNode;
}

interface Turn {
  key: string;
  steps: Step[];
}

type VirtualEntry =
  | { kind: 'leading-outbox'; key: string; row: OutboxRow }
  | { kind: 'turn'; key: string; turn: Turn; hasPrevTurn: boolean }
  | { kind: 'tail-outbox'; key: string; row: OutboxRow }
  | { kind: 'draft'; key: string; draft: Draft }
  | { kind: 'outgoing'; key: string; item: Outgoing };

/** 会话的对话视图：虚拟列表、贴底跟随、向上分页与切回恢复滚动位置。 */
export function Transcript({
  sessionId,
  transcript,
  stepsResult,
  outgoing,
  runningRunId,
  drafts = NO_DRAFTS,
  outbox = NO_OUTBOX,
  emptyState,
}: Props) {
  const computedSteps = useMemo(
    () => stepsResult ?? buildSteps(transcript.records),
    [stepsResult, transcript.records],
  );
  const { steps, openRun } = computedSteps;
  const shownDrafts = useMemo(
    () => visibleDrafts(drafts, transcript.records),
    [drafts, transcript.records],
  );
  const placement = useMemo(() => placeOutbox(steps, outbox), [steps, outbox]);
  const clockNow = useNow(outbox.length > 0, 30_000);
  const streaming = shownDrafts.some((draft) => !draft.ended);
  const running = runningRunId !== null;
  const canLoadOlder =
    transcript.hasMoreBefore &&
    !transcript.loadingOlder &&
    transcript.olderError === null;

  const turns = useMemo(() => groupTurns(steps), [steps]);
  const entries = useMemo<VirtualEntry[]>(() => {
    const list: VirtualEntry[] = [];
    for (const row of placement.leading) {
      list.push({ kind: 'leading-outbox', key: `outbox:${row.id}`, row });
    }
    turns.forEach((turn, idx) => {
      list.push({
        kind: 'turn',
        key: turn.key,
        turn,
        hasPrevTurn: idx > 0,
      });
    });
    for (const row of placement.tail) {
      list.push({ kind: 'tail-outbox', key: `outbox:${row.id}`, row });
    }
    for (const draft of shownDrafts) {
      list.push({ kind: 'draft', key: `draft:${draft.id}`, draft });
    }
    for (const item of outgoing) {
      list.push({ kind: 'outgoing', key: item.clientId, item });
    }
    return list;
  }, [placement.leading, placement.tail, turns, shownDrafts, outgoing]);

  const loadOlder = useCallback(() => {
    void transcript.loadOlder();
  }, [transcript]);

  const scrollerRef = useRef<HTMLDivElement>(null);

  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollerRef.current,
    estimateSize: () => 120,
    overscan: 6,
    initialRect: INITIAL_RECT,
    observeElementRect: observeVirtualRect,
    getItemKey: (index) => entries[index]?.key ?? index,
  });

  const { showJump, toBottom, onScroll } = useStickyScroll({
    scrollerRef,
    sessionId,
    itemCount: entries.length,
    firstKey: entries[0]?.key ?? null,
    contentVersion: `${virtualizer.getTotalSize()}:${running}`,
    canLoadOlder,
    onLoadOlder: loadOlder,
  });

  const empty = entries.length === 0;
  return (
    <div className="relative min-h-0 flex-1">
      <div
        ref={scrollerRef}
        onScroll={onScroll}
        role="log"
        aria-live="off"
        aria-label="对话"
        className="h-full overflow-y-auto"
      >
        <div className="mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-col px-6 pt-6 pb-8">
          {transcript.hasMoreBefore && (
            <div className="pb-4 text-center text-2xs text-muted-foreground">
              {transcript.loadingOlder ? (
                '正在加载更早的记录…'
              ) : transcript.olderError ? (
                <span className="inline-flex items-center gap-2 text-destructive">
                  <span>加载更早的记录失败：{transcript.olderError.text}</span>
                  <button
                    type="button"
                    onClick={loadOlder}
                    className="underline underline-offset-2 hover:text-foreground"
                  >
                    重试
                  </button>
                </span>
              ) : (
                <button
                  type="button"
                  onClick={loadOlder}
                  className="underline underline-offset-2 hover:text-foreground"
                >
                  加载更早的记录
                </button>
              )}
            </div>
          )}
          {empty &&
            (emptyState ?? (
              <p className="py-16 text-center text-sm text-muted-foreground">
                {running ? 'Ello 正在处理…' : '这个会话还没有记录。'}
              </p>
            ))}
          {!empty && (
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
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      transform: `translateY(${virtualItem.start}px)`,
                    }}
                  >
                    {entry.kind === 'leading-outbox' && (
                      <div className="mb-3">
                        <OutboxItem row={entry.row} now={clockNow} />
                      </div>
                    )}
                    {entry.kind === 'turn' && (
                      <div
                        className={cn(
                          'group/turn flex flex-col',
                          entry.hasPrevTurn && 'mt-8',
                        )}
                      >
                        {entry.turn.steps.map((step, index) => (
                          <div
                            key={step.key}
                            className={cn(
                              index > 0 &&
                                (step.kind === 'tools' &&
                                entry.turn.steps[index - 1]?.kind === 'tools'
                                  ? 'mt-0.5'
                                  : 'mt-3'),
                            )}
                          >
                            <StepView
                              step={step}
                              sessionId={sessionId}
                              open={
                                step.kind === 'run.started' &&
                                step.runId === openRun
                              }
                            />
                            {placement.after.get(step.key)?.map((row) => (
                              <div key={`outbox:${row.id}`} className="mt-3">
                                <OutboxItem row={row} now={clockNow} />
                              </div>
                            ))}
                          </div>
                        ))}
                      </div>
                    )}
                    {entry.kind === 'tail-outbox' && (
                      <div className="mt-3">
                        <OutboxItem row={entry.row} now={clockNow} />
                      </div>
                    )}
                    {entry.kind === 'draft' && (
                      <div className="mt-3">
                        <DraftView sessionId={sessionId} draft={entry.draft} />
                      </div>
                    )}
                    {entry.kind === 'outgoing' && (
                      <div className="mt-8">
                        <PendingMessage item={entry.item} />
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          {running && (
            <ActivityLine
              startedAt={runStartedAt(steps, runningRunId)}
              waiting={openRun !== runningRunId}
              streaming={streaming}
            />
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

/**
 * 把步骤切成段：任务开始，以及你的话、别的事件、续跑这类输入，各开始一段；紧跟在任务开始后面的输入
 * 留在那一段里，让“运行 · 开始”一行出现在它触发的输入上方。
 */
function groupTurns(steps: readonly Step[]): Turn[] {
  const turns: Turn[] = [];
  for (const step of steps) {
    const last = turns[turns.length - 1];
    const afterStart =
      last?.steps.length === 1 && last.steps[0]?.kind === 'run.started';
    if (step.kind === 'run.started' || (step.turn && !afterStart))
      turns.push({ key: step.key, steps: [step] });
    else if (!last) turns.push({ key: 'lead', steps: [step] });
    else last.steps.push(step);
  }
  return turns;
}

function runStartedAt(
  steps: readonly Step[],
  runId: string | null,
): string | null {
  for (let index = steps.length - 1; index >= 0; index--) {
    const step = steps[index];
    if (step?.kind === 'run.started' && step.runId === runId) return step.at;
  }
  return null;
}
