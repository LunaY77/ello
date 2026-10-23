import type { ElloClient, SessionState } from '@ello/client';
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

import { activityPhase, buildBlocks, type Block } from '../../model/blocks';
import { ToolRound } from '../tools/ToolRound';

import {
  CompactionPill,
  DeliveredInput,
  NoticePill,
  ParamsPill,
  Pill,
  RunEnd,
  ShellBlock,
} from './Blocks';
import { Markdown } from './Markdown';
import { Thinking } from './Thinking';
import { UserMessage } from './UserMessage';

import { Breathing } from '@/components/status';
import { useNow } from '@/hooks/use-now';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

const FOLLOW_EPSILON = 4;
const JUMP_THRESHOLD = 100;
const LOAD_THRESHOLD = 160;
const PROGRAMMATIC_MS = 150;

interface Props {
  connectionId: string;
  client: ElloClient;
  state: SessionState;
  onRewind(seq: number): void;
}

/** 会话的 transcript：贴底跟随、向上分页（以第一条可见内容为锚点）、切回时恢复滚动位置。 */
export function Transcript({ connectionId, client, state, onRewind }: Props) {
  const scroller = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const programmaticAt = useRef(0);
  const anchor = useRef<{ height: number; top: number } | null>(null);
  const loadingOlder = useRef(false);
  const [showJump, setShowJump] = useState(false);
  const scrollKey = `${connectionId}/${state.sessionId}`;
  const blocks = useMemo(() => buildBlocks(state), [state]);
  const running = state.status.state !== 'idle';

  const toBottom = useCallback((smooth = false) => {
    const node = scroller.current;
    if (!node) return;
    programmaticAt.current = Date.now();
    node.scrollTo({
      top: node.scrollHeight,
      behavior: smooth ? 'smooth' : 'auto',
    });
  }, []);

  // 打开时：恢复看过的位置，否则到底部。
  useLayoutEffect(() => {
    const node = scroller.current;
    if (!node) return;
    const saved = getUiState().scroll[scrollKey];
    programmaticAt.current = Date.now();
    if (saved !== undefined) {
      node.scrollTop = saved;
      following.current =
        node.scrollHeight - node.clientHeight - saved <= FOLLOW_EPSILON;
    } else {
      node.scrollTop = node.scrollHeight;
      following.current = true;
    }
    return () => getUiState().setScroll(scrollKey, node.scrollTop);
  }, [scrollKey]);

  // 内容高度变化：向上补页时补偿 scrollTop；贴底时保持贴底。
  useEffect(() => {
    const node = scroller.current;
    const inner = content.current;
    if (!node || !inner) return;
    const observer = new ResizeObserver(() => {
      if (anchor.current) {
        const { height, top } = anchor.current;
        anchor.current = null;
        programmaticAt.current = Date.now();
        node.scrollTop = node.scrollHeight - height + top;
        return;
      }
      if (following.current) toBottom();
    });
    observer.observe(inner);
    return () => observer.disconnect();
  }, [toBottom]);

  const onScroll = () => {
    const node = scroller.current;
    if (!node) return;
    const distance = node.scrollHeight - node.clientHeight - node.scrollTop;
    setShowJump(distance > JUMP_THRESHOLD);
    if (Date.now() - programmaticAt.current > PROGRAMMATIC_MS)
      following.current = distance <= FOLLOW_EPSILON;
    else if (distance <= FOLLOW_EPSILON) following.current = true;
    if (
      node.scrollTop < LOAD_THRESHOLD &&
      !state.history.complete &&
      !loadingOlder.current
    ) {
      loadingOlder.current = true;
      anchor.current = { height: node.scrollHeight, top: node.scrollTop };
      client
        .loadHistory(state.sessionId)
        .catch(() => {
          anchor.current = null;
        })
        .finally(() => {
          loadingOlder.current = false;
        });
    }
  };

  // 打开时最近一页太短、填不满视口：继续向上补页。
  useEffect(() => {
    const node = scroller.current;
    if (!node || state.history.complete || loadingOlder.current) return;
    if (node.scrollHeight <= node.clientHeight + LOAD_THRESHOLD) {
      loadingOlder.current = true;
      client
        .loadHistory(state.sessionId)
        .catch(() => undefined)
        .finally(() => {
          loadingOlder.current = false;
        });
    }
  }, [
    client,
    state.sessionId,
    state.history.complete,
    state.history.earliestSeq,
  ]);

  const turns = groupTurns(blocks);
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
          {!state.history.complete && (
            <div className="pb-4 text-center text-2xs text-muted-foreground">
              向上滚动加载更早的消息
            </div>
          )}
          {turns.map((turn) => (
            <div
              key={turn[0]!.key}
              className="group/turn flex flex-col [&+&]:mt-8"
            >
              {turn.map((block, index) => (
                <div
                  key={block.key}
                  className={cn(
                    index > 0 &&
                      (block.kind === 'tools' &&
                      turn[index - 1]!.kind === 'tools'
                        ? 'mt-0.5'
                        : 'mt-3'),
                  )}
                >
                  <BlockView
                    block={block}
                    sessionId={state.sessionId}
                    onRewind={onRewind}
                  />
                </div>
              ))}
            </div>
          ))}
          {state.compacting && (
            <div className="mt-3">
              <Pill busy>正在压缩上下文…</Pill>
            </div>
          )}
          {running && <ActivityLine state={state} />}
        </div>
      </div>
      {showJump && (
        <button
          type="button"
          aria-label="滚动到最新消息"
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

/** 把显示块切成轮：每轮从 `turn` 为 true 的块开始。 */
function groupTurns(blocks: readonly Block[]): Block[][] {
  const turns: Block[][] = [];
  for (const block of blocks) {
    if (block.turn || turns.length === 0) turns.push([block]);
    else turns[turns.length - 1]!.push(block);
  }
  return turns;
}

const BlockView = memo(
  function BlockView({
    block,
    sessionId,
    onRewind,
  }: {
    block: Block;
    sessionId: string;
    onRewind(seq: number): void;
  }) {
    switch (block.kind) {
      case 'user':
        return <UserMessage entry={block.entry} onRewind={onRewind} />;
      case 'delivered':
        return <DeliveredInput entry={block.entry} />;
      case 'thinking':
        return (
          <Thinking
            sessionId={sessionId}
            blockKey={block.key}
            text={block.text}
            timing={block.timing}
            active={block.active}
          />
        );
      case 'text':
        return (
          <div className="text-base leading-[1.6]">
            <Markdown text={block.text} streaming={block.streaming} />
          </div>
        );
      case 'tools':
        return (
          <ToolRound
            sessionId={sessionId}
            roundKey={block.key}
            calls={block.calls}
          />
        );
      case 'shell':
        return <ShellBlock sessionId={sessionId} entry={block.entry} />;
      case 'run':
        return <RunEnd entry={block.entry} runText={block.runText} />;
      case 'params':
        return <ParamsPill entry={block.entry} />;
      case 'compaction':
        return <CompactionPill entry={block.entry} />;
      case 'notice':
        return <NoticePill notice={block.notice} />;
    }
  },
  (previous, next) =>
    previous.sessionId === next.sessionId &&
    previous.onRewind === next.onRewind &&
    sameBlock(previous.block, next.block),
);

/** 块的字段逐一按引用比较（calls 逐元素）：流式期间只有变化的块重渲染。 */
function sameBlock(a: Block, b: Block): boolean {
  if (a.kind !== b.kind) return false;
  const left = a as Record<string, unknown>;
  const right = b as Record<string, unknown>;
  for (const key of Object.keys(left)) {
    const x = left[key];
    const y = right[key];
    if (Array.isArray(x) && Array.isArray(y)) {
      if (x.length !== y.length || x.some((value, index) => value !== y[index]))
        return false;
    } else if (x !== y) return false;
  }
  return true;
}

/** 活动行：呼吸点、阶段文字与本次运行的计时。状态由全局状态区播报，这一行对读屏隐藏。 */
function ActivityLine({ state }: { state: SessionState }) {
  const now = useNow();
  const startedAt = state.run?.startedAt
    ? Date.parse(state.run.startedAt)
    : null;
  return (
    <div
      aria-hidden
      className="mt-3 flex items-center gap-2 text-xs text-muted-foreground"
    >
      <Breathing />
      <span>{activityPhase(state)}</span>
      {startedAt !== null && (
        <>
          <span>·</span>
          <span className="tabular-nums">{clock(now - startedAt)}</span>
        </>
      )}
    </div>
  );
}
