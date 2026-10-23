import type {
  CompactionEntry,
  Entry,
  InputEntry,
  Notice,
  ParamsEntry,
  PartTiming,
  RunEntry,
  SessionState,
  ShellEntry,
  ToolCallState,
} from '@ello/client';

/** transcript 中的一个显示块；`turn` 为 true 的块开始新的一轮（之前留出轮间距）。 */
export type Block =
  | { kind: 'user'; key: string; turn: boolean; entry: InputEntry }
  | { kind: 'delivered'; key: string; turn: boolean; entry: InputEntry }
  | {
      kind: 'thinking';
      key: string;
      turn: boolean;
      text: string;
      timing: PartTiming | null;
      active: boolean;
    }
  | {
      kind: 'text';
      key: string;
      turn: boolean;
      text: string;
      streaming: boolean;
    }
  | {
      kind: 'tools';
      key: string;
      turn: boolean;
      calls: readonly ToolCallState[];
    }
  | { kind: 'shell'; key: string; turn: boolean; entry: ShellEntry }
  | {
      kind: 'run';
      key: string;
      turn: boolean;
      entry: RunEntry;
      runText: string;
    }
  | { kind: 'params'; key: string; turn: boolean; entry: ParamsEntry }
  | { kind: 'compaction'; key: string; turn: boolean; entry: CompactionEntry }
  | { kind: 'notice'; key: string; turn: boolean; notice: Notice };

const EMPTY_TOOL = (id: string): ToolCallState => ({
  id,
  call: null,
  display: null,
  parent: null,
  children: [],
  result: null,
  summary: null,
});

/**
 * 会话状态 -> 显示块：已定稿的条目、按 afterSeq 插入的提示，最后是正在生成的 live 响应。
 * 一轮从一条用户输入（或 `!` 命令）开始；同一轮内的思考、正文与工具紧凑排列。
 */
export function buildBlocks(state: SessionState): Block[] {
  const blocks: Block[] = [];
  const notices = [...state.notices].sort((a, b) => a.afterSeq - b.afterSeq);
  let noticeIndex = 0;
  let runTexts: string[] = [];
  const flushNotices = (seq: number) => {
    while (
      noticeIndex < notices.length &&
      notices[noticeIndex]!.afterSeq < seq
    ) {
      const notice = notices[noticeIndex]!;
      blocks.push({
        kind: 'notice',
        key: `notice:${notice.kind}:${notice.at}:${noticeIndex}`,
        turn: false,
        notice,
      });
      noticeIndex++;
    }
  };
  // 第一次得到标题（自动标题）不是“重命名”，不显示提示。
  let titled = false;
  for (const entry of state.entries) {
    flushNotices(entry.seq);
    if (entry.kind === 'params') {
      const changed = titled
        ? entry.changed
        : entry.changed.filter((change) => change !== 'title');
      if (entry.params.title) titled = true;
      // 没有过滤掉任何项时沿用原对象：块按引用 memo。
      const shown =
        changed.length === entry.changed.length ? entry : { ...entry, changed };
      if (changed.length)
        blocks.push({
          kind: 'params',
          key: entry.key,
          turn: false,
          entry: shown,
        });
      continue;
    }
    pushEntry(blocks, entry, state, runTexts);
    if (entry.kind === 'input' && entry.source === 'user') runTexts = [];
    if (entry.kind === 'run') runTexts = [];
  }
  flushNotices(Number.POSITIVE_INFINITY);
  const live = state.live;
  if (live) {
    live.parts.forEach((part, index) => {
      const key = `live:${live.id}:${index}`;
      const ended =
        live.timings[index]?.endedAt != null || index < live.parts.length - 1;
      if (part.kind === 'thinking') {
        blocks.push({
          kind: 'thinking',
          key,
          turn: false,
          text: part.text,
          timing: live.timings[index] ?? null,
          active: !ended,
        });
      } else if (part.kind === 'text') {
        blocks.push({
          kind: 'text',
          key,
          turn: false,
          text: part.text,
          streaming: true,
        });
      }
    });
    const calls = live.parts.flatMap((part) =>
      part.kind === 'tool-call' ? [part.call] : [],
    );
    if (calls.length) {
      blocks.push({
        kind: 'tools',
        key: `live:${live.id}:tools`,
        turn: false,
        calls: calls.map((call, index) => {
          const id = call.id ?? '';
          const known = id ? state.tools[id] : undefined;
          return known ?? { ...EMPTY_TOOL(id || `live-${index}`), call };
        }),
      });
    }
  }
  return blocks;
}

function pushEntry(
  blocks: Block[],
  entry: Entry,
  state: SessionState,
  runTexts: string[],
): void {
  switch (entry.kind) {
    case 'input':
      if (entry.source === 'user')
        blocks.push({ kind: 'user', key: entry.key, turn: true, entry });
      else
        blocks.push({ kind: 'delivered', key: entry.key, turn: true, entry });
      return;
    case 'shell':
      blocks.push({ kind: 'shell', key: entry.key, turn: true, entry });
      return;
    case 'response': {
      // 由 live 响应定稿而来的条目沿用 live 的 key：同一个组件从流式转为静态，不重新挂载。
      const base = entry.liveId === null ? entry.key : `live:${entry.liveId}`;
      entry.parts.forEach((part, index) => {
        const key = `${base}:${index}`;
        if (part.kind === 'thinking') {
          blocks.push({
            kind: 'thinking',
            key,
            turn: false,
            text: part.text,
            timing: entry.timings?.[index] ?? null,
            active: false,
          });
        } else if (part.kind === 'text') {
          runTexts.push(part.text);
          blocks.push({
            kind: 'text',
            key,
            turn: false,
            text: part.text,
            streaming: false,
          });
        }
      });
      if (entry.toolCallIds.length) {
        blocks.push({
          kind: 'tools',
          key: `${base}:tools`,
          turn: false,
          calls: entry.toolCallIds.map(
            (id) => state.tools[id] ?? EMPTY_TOOL(id),
          ),
        });
      }
      return;
    }
    case 'run':
      blocks.push({
        kind: 'run',
        key: entry.key,
        turn: false,
        entry,
        runText: runTexts.join('\n\n'),
      });
      return;
    case 'params':
      return;
    case 'compaction':
      blocks.push({ kind: 'compaction', key: entry.key, turn: false, entry });
      return;
  }
}

/** 活动行的阶段：最后一个未结束的片段；没有时为“等待模型”。 */
export function activityPhase(state: SessionState): string {
  if (state.compacting) return '正在压缩上下文';
  const live = state.live;
  if (live?.retry) return '等待重试';
  const running = Object.values(state.tools).filter(
    (tool) => tool.call && tool.result === null,
  );
  if (running.length) {
    const last = running[running.length - 1]!;
    return `运行 ${last.display?.title ?? last.call?.function.name ?? '工具'}`;
  }
  const part = live?.parts[live.parts.length - 1];
  if (part?.kind === 'thinking') return '思考中';
  if (part?.kind === 'text') return '回答中';
  if (part?.kind === 'tool-call') return '准备工具调用';
  return '等待模型';
}
