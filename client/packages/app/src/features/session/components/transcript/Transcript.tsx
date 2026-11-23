import { ArrowDown } from 'lucide-react';
import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import { visibleDrafts } from '../../model/drafts';
import { placeOutbox } from '../../model/outbox-placement';
import { buildSteps, type Step } from '../../model/steps';
import { ToolRound } from '../tools/ToolRound';

import { ApprovalReceipt } from './ApprovalReceipt';
import {
  CompactionPill,
  EventCard,
  PrunePill,
  ResumeNote,
  RunEnd,
  RunStart,
  TitlePill,
} from './Blocks';
import {
  DelegationCancel,
  DelegationCard,
  DelegationMore,
  DelegationReceipt,
} from './Delegation';
import { DraftView } from './DraftView';
import { Markdown } from './Markdown';
import { OutboxItem } from './OutboxItem';
import { PendingMessage } from './PendingMessage';
import { Thinking } from './Thinking';
import { UserMessage } from './UserMessage';

import { Breathing } from '@/components/status';
import { useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { OutboxRow } from '@/lib/api';
import type {
  Draft,
  Outgoing,
  Transcript as TranscriptData,
} from '@/store/shell';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

const NO_DRAFTS: readonly Draft[] = [];
const NO_OUTBOX: readonly OutboxRow[] = [];
const FOLLOW_EPSILON = 4;
const JUMP_THRESHOLD = 100;
const LOAD_THRESHOLD = 160;

interface Props {
  sessionId: string;
  transcript: TranscriptData;
  /** 发往这个会话、记录里还没出现的消息，按发出顺序。 */
  outgoing: readonly Outgoing[];
  /** 会话对象上的 `running_run_id`：外壳说它在跑。 */
  runningRunId: string | null;
  /** 逐字流的草稿，接在记录后面显示；只用于显示。 */
  drafts?: readonly Draft[];
  /** 这个会话产生的发件箱行（主动消息、投递状态），按时间穿插进对话。 */
  outbox?: readonly OutboxRow[];
}

/** 会话的对话视图：贴底跟随、向上分页（保持第一条可见内容不动）、切回时恢复滚动位置。 */
export function Transcript({
  sessionId,
  transcript,
  outgoing,
  runningRunId,
  drafts = NO_DRAFTS,
  outbox = NO_OUTBOX,
}: Props) {
  const shell = useShell();
  const scroller = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const lastTop = useRef(0);
  const anchor = useRef<{ height: number; top: number } | null>(null);
  const [showJump, setShowJump] = useState(false);
  const { steps, openRun } = useMemo(
    () => buildSteps(transcript.records),
    [transcript.records],
  );
  const shownDrafts = useMemo(
    () => visibleDrafts(drafts, transcript.records),
    [drafts, transcript.records],
  );
  const placement = useMemo(() => placeOutbox(steps, outbox), [steps, outbox]);
  const clockNow = useNow(outbox.length > 0, 30_000);
  const streaming = shownDrafts.some((draft) => !draft.ended);
  const running = runningRunId !== null;
  const canLoadOlder = transcript.hasMoreBefore && !transcript.loadingOlder;

  const toBottom = useCallback((smooth = false) => {
    const node = scroller.current;
    if (!node) return;
    if (smooth) node.scrollTo({ top: node.scrollHeight, behavior: 'smooth' });
    else node.scrollTop = node.scrollHeight;
  }, []);

  // 打开时：恢复看过的位置，否则到底部。
  useLayoutEffect(() => {
    const node = scroller.current;
    if (!node) return;
    const saved = getUiState().scroll[sessionId];
    if (saved !== undefined) {
      node.scrollTop = saved;
      following.current =
        node.scrollHeight - node.clientHeight - saved <= FOLLOW_EPSILON;
    } else {
      node.scrollTop = node.scrollHeight;
      following.current = true;
    }
    lastTop.current = node.scrollTop;
    return () => getUiState().setScroll(sessionId, node.scrollTop);
  }, [sessionId]);

  // 内容或视口高度变化：向上补页时补偿 scrollTop；贴底时保持贴底。
  useEffect(() => {
    const node = scroller.current;
    const inner = content.current;
    if (!node || !inner || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      if (anchor.current) {
        const { height, top } = anchor.current;
        anchor.current = null;
        node.scrollTop = node.scrollHeight - height + top;
        return;
      }
      if (following.current) toBottom();
    });
    observer.observe(inner);
    observer.observe(node);
    return () => observer.disconnect();
  }, [toBottom]);

  const loadOlder = useCallback(() => {
    const node = scroller.current;
    if (!node || !shell) return;
    anchor.current = { height: node.scrollHeight, top: node.scrollTop };
    void shell.loadOlder(sessionId);
  }, [shell, sessionId]);

  const onScroll = () => {
    const node = scroller.current;
    if (!node) return;
    const distance = node.scrollHeight - node.clientHeight - node.scrollTop;
    setShowJump(distance > JUMP_THRESHOLD);
    // 只有往上滚才算离开底部：内容变长、浏览器滚动锚定产生的滚动事件不改变跟随状态。
    if (distance <= FOLLOW_EPSILON) following.current = true;
    else if (node.scrollTop < lastTop.current) following.current = false;
    lastTop.current = node.scrollTop;
    if (node.scrollTop < LOAD_THRESHOLD && canLoadOlder) loadOlder();
  };

  // 最近一页太短、填不满视口：继续向上补页。
  useEffect(() => {
    const node = scroller.current;
    if (!node || !canLoadOlder || !shell) return;
    if (node.scrollHeight <= node.clientHeight + LOAD_THRESHOLD)
      void shell.loadOlder(sessionId);
  }, [canLoadOlder, shell, sessionId, transcript.firstSeq]);

  const turns = groupTurns(steps);
  const empty =
    steps.length === 0 &&
    outbox.length === 0 &&
    outgoing.length === 0 &&
    shownDrafts.length === 0;
  return (
    <div className="relative min-h-0 flex-1">
      <div
        ref={scroller}
        onScroll={onScroll}
        role="log"
        aria-live="off"
        aria-label="对话"
        className="h-full overflow-y-auto"
      >
        <div
          ref={content}
          className="mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-col px-6 pt-6 pb-8"
        >
          {transcript.hasMoreBefore && (
            <div className="pb-4 text-center text-2xs text-muted-foreground">
              {transcript.loadingOlder ? (
                '正在加载更早的记录…'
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
          {empty && (
            <p className="py-16 text-center text-sm text-muted-foreground">
              {running ? 'Ello 正在处理…' : '这个会话还没有记录。'}
            </p>
          )}
          {placement.leading.map((row) => (
            <div key={`outbox:${row.id}`} className="mb-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
          {turns.map((turn) => (
            <div key={turn.key} className="group/turn flex flex-col [&+&]:mt-8">
              {turn.steps.map((step, index) => (
                <div
                  key={step.key}
                  className={cn(
                    index > 0 &&
                      (step.kind === 'tools' &&
                      turn.steps[index - 1]!.kind === 'tools'
                        ? 'mt-0.5'
                        : 'mt-3'),
                  )}
                >
                  <StepView
                    step={step}
                    sessionId={sessionId}
                    open={step.kind === 'run.started' && step.runId === openRun}
                  />
                  {placement.after.get(step.key)?.map((row) => (
                    <div key={`outbox:${row.id}`} className="mt-3">
                      <OutboxItem row={row} now={clockNow} />
                    </div>
                  ))}
                </div>
              ))}
            </div>
          ))}
          {placement.tail.map((row) => (
            <div key={`outbox:${row.id}`} className="mt-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
          {shownDrafts.map((draft) => (
            <div key={`draft:${draft.id}`} className="mt-3">
              <DraftView sessionId={sessionId} draft={draft} />
            </div>
          ))}
          {outgoing.map((item) => (
            <div key={item.clientId} className="mt-8">
              <PendingMessage item={item} />
            </div>
          ))}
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
            following.current = true;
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
 * 把步骤切成段：运行开始，以及主人的话、别的事件、续跑这类输入，各开始一段；紧跟在运行开始后面的输入
 * 留在那一段里，让“运行 · 开始”一行出现在它触发的输入上方。段的 key 是第一步的 key；已加载部分开头
 * 不属于任何一段的步骤归入 `lead`，往前翻页时它的第一步会变，key 不变才不会整段重新挂载。
 */
function groupTurns(steps: readonly Step[]): { key: string; steps: Step[] }[] {
  const turns: { key: string; steps: Step[] }[] = [];
  for (const step of steps) {
    const last = turns[turns.length - 1];
    const afterStart =
      last?.steps.length === 1 && last.steps[0]!.kind === 'run.started';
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
    const step = steps[index]!;
    if (step.kind === 'run.started' && step.runId === runId) return step.at;
  }
  return null;
}

const StepView = memo(function StepView({
  step,
  sessionId,
  open,
}: {
  step: Step;
  sessionId: string;
  open: boolean;
}) {
  switch (step.kind) {
    case 'owner':
      return (
        <UserMessage
          text={step.input.body}
          images={step.images.map((image) => ({
            kind: 'record',
            sessionId,
            image,
          }))}
          files={step.input.files.map((file) => file.name)}
          channel={step.input.attrs.channel}
          carried={step.input.carried}
        />
      );
    case 'event':
      if (step.input.kind === 'approval.answered')
        return (
          <ApprovalReceipt
            sessionId={sessionId}
            stepKey={step.key}
            input={step.input}
            at={step.at}
          />
        );
      if (step.input.kind === 'delegation.done' && step.input.delegation)
        return (
          <DelegationReceipt
            sessionId={sessionId}
            stepKey={step.key}
            input={step.input}
            at={step.at}
          />
        );
      return (
        <EventCard
          sessionId={sessionId}
          stepKey={step.key}
          input={step.input}
          at={step.at}
        />
      );
    case 'resume':
      return <ResumeNote text={step.text} />;
    case 'reasoning':
      return (
        <Thinking sessionId={sessionId} stepKey={step.key} text={step.text} />
      );
    case 'text':
      return (
        <div
          className={cn(
            'text-base leading-[1.6]',
            step.refusal && 'text-muted-foreground italic',
          )}
        >
          <Markdown text={step.text} streaming={false} />
        </div>
      );
    case 'tools':
      return (
        <ToolRound
          sessionId={sessionId}
          roundKey={step.key}
          calls={step.calls}
        />
      );
    case 'run.started':
      return <RunStart at={step.at} open={open} />;
    case 'run.ended':
      return <RunEnd step={step} />;
    case 'compaction':
      return (
        <CompactionPill
          tokensBefore={step.tokensBefore}
          summary={step.summary}
        />
      );
    case 'prune':
      return <PrunePill />;
    case 'title':
      return <TitlePill title={step.title} />;
    case 'delegation':
      return <DelegationCard step={step} />;
    case 'delegation.more':
      return (
        <DelegationMore
          agent={step.agent}
          task={step.task}
          childSessionId={step.childSessionId}
          error={step.error}
          approval={step.approval}
          args={step.args}
        />
      );
    case 'delegation.cancel':
      return (
        <DelegationCancel
          cancelled={step.cancelled}
          withdrawn={step.withdrawn}
          approval={step.approval}
          args={step.args}
        />
      );
  }
});

/**
 * 运行中的一行：呼吸点与计时。`waiting` 为 true 时外壳已开始运行、记录里还没有 run.started；
 * `streaming` 为 true 时上方有正在逐字输出的草稿。
 */
function ActivityLine({
  startedAt,
  waiting,
  streaming,
}: {
  startedAt: string | null;
  waiting: boolean;
  streaming: boolean;
}) {
  const now = useNow();
  const started = startedAt ? Date.parse(startedAt) : null;
  return (
    <div
      aria-hidden
      className="mt-3 flex items-center gap-2 text-xs text-muted-foreground"
    >
      <Breathing />
      <span>{streaming ? '正在输出' : waiting ? '准备运行' : '运行中'}</span>
      {started !== null && Number.isFinite(started) && (
        <>
          <span>·</span>
          <span className="tabular-nums">{clock(now - started)}</span>
        </>
      )}
    </div>
  );
}
