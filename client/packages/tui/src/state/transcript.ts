import { toolView, type Entry, type LiveResponse, type Notice, type SessionState, type ToolCallState, type ToolView } from '@ello/client';
import type { ModelResponse } from '@ello/protocol';
import type { Item } from '../entries/items.js';
import { lexBlocks } from '../markdown/render.js';

type Part = ModelResponse['parts'][number];

interface PartProgress {
  /** 已提交的文本长度（渐进提交的稳定前缀）。 */
  chars: number;
  blocks: number;
  done: boolean;
}

/** 已提交部分之外、显示在 live 区的内容。 */
export interface LiveContent {
  thinking: string | null;
  tail: { markdown: string; first: boolean } | null;
  tools: readonly ToolView[];
}

const EMPTY_LIVE: LiveContent = { thinking: null, tail: null, tools: [] };

/**
 * 把会话状态折叠为只追加的提交序列（scrollback 只写一次）。提交顺序等于 transcript 顺序：
 * 响应中尚无结果的工具调用会挡住它之后的一切；live 响应的文本按顶层 Markdown 块渐进提交。
 */
export class Transcript {
  /** 最后一条已完整提交的条目的 key。 */
  private frontier: string | null = null;
  /** 部分提交的响应条目：下一个待提交的 part。 */
  private responseCursor = new Map<string, number>();
  /** 渐进提交的进度：`<liveId>:<part>`。 */
  private progress = new Map<string, PartProgress>();
  private printedNotices = new WeakSet<Notice>();
  private lastLive: LiveResponse | null = null;

  /** 开始时从已有条目中的哪一条之后提交；undefined 表示全部。 */
  constructor(private readonly options: { skipBefore?: number } = {}) {}

  /** 本次新增、可以提交的条目。 */
  advance(state: SessionState): Item[] {
    const out: Item[] = [];
    const entries = state.entries;
    let index = this.startIndex(entries);
    for (; index < entries.length; index++) {
      const entry = entries[index]!;
      if (!this.emitEntry(entry, index === entries.length - 1, state, out)) return this.withNotices(state, out);
      this.frontier = entry.key;
    }
    this.emitLive(state.live, out);
    return this.withNotices(state, out);
  }

  /** live 区的内容：未提交的思考、文本尾部与工具卡片。 */
  live(state: SessionState): LiveContent {
    const entries = state.entries;
    const start = this.startIndex(entries);
    if (start < entries.length) {
      const entry = entries[start]!;
      if (entry.kind !== 'response') return EMPTY_LIVE;
      const from = this.responseCursor.get(entry.key) ?? 0;
      const tools = entry.response.parts
        .slice(from)
        .flatMap((part) => (part.part_kind === 'tool-call' ? [toolView(this.tool(state, part.tool_call_id))] : []));
      return { thinking: null, tail: null, tools };
    }
    const live = state.live;
    if (!live) return EMPTY_LIVE;
    for (let index = 0; index < live.parts.length; index++) {
      const part = live.parts[index]!;
      const progress = this.progress.get(`${live.id}:${index}`);
      if (progress?.done) continue;
      if (part.part_kind === 'thinking') return { thinking: (part as { content: string }).content, tail: null, tools: [] };
      if (part.part_kind === 'text') {
        const text = (part as { content: string }).content.slice(progress?.chars ?? 0);
        return { thinking: null, tail: text.trim() ? { markdown: text, first: !progress?.blocks && this.startsSegment(live.parts, index) } : null, tools: [] };
      }
      if (part.part_kind === 'tool-call') {
        const call = part as Extract<Part, { part_kind: 'tool-call' }>;
        const tools = live.parts
          .slice(index)
          .flatMap((p) => (p.part_kind === 'tool-call' ? [toolView(this.tool(state, (p as typeof call).tool_call_id, p as typeof call))] : []));
        return { thinking: null, tail: null, tools };
      }
    }
    return EMPTY_LIVE;
  }

  private startIndex(entries: readonly Entry[]): number {
    if (this.frontier === null) {
      const skip = this.options.skipBefore;
      if (skip === undefined) return 0;
      const index = entries.findIndex((entry) => entry.seq >= skip);
      return index < 0 ? entries.length : index;
    }
    for (let i = entries.length - 1; i >= 0; i--) if (entries[i]!.key === this.frontier) return i + 1;
    return entries.length;
  }

  /** 提交一条条目；返回 false 表示被挡住，之后的条目都要等。 */
  private emitEntry(entry: Entry, last: boolean, state: SessionState, out: Item[]): boolean {
    switch (entry.kind) {
      case 'input':
        if (entry.source === 'user') out.push({ kind: 'user', key: entry.key, ...userContent(entry.content) });
        else out.push({ kind: 'notice-input', key: entry.key, text: userContent(entry.content).text });
        return true;
      case 'shell':
        out.push({ kind: 'shell', key: entry.key, command: entry.command, exitCode: entry.exitCode, text: entry.text });
        return true;
      case 'response':
        return this.emitResponse(entry, state, out);
      case 'run': {
        const ms = entry.startedAt ? Date.parse(entry.endedAt) - Date.parse(entry.startedAt) : null;
        out.push({ kind: 'run-end', key: entry.key, status: entry.status, error: entry.error, ms });
        return true;
      }
      case 'compaction': {
        const notice = state.notices.find((n) => n.kind === 'compacted' && n.afterSeq >= entry.seq) as
          | Extract<Notice, { kind: 'compacted' }>
          | undefined;
        if (!notice && last && state.compacting) return false;
        if (notice) this.printedNotices.add(notice);
        out.push({ kind: 'compaction', key: entry.key, before: entry.tokensBefore, after: notice?.tokensAfter ?? null });
        return true;
      }
      case 'params': {
        if (copiedByFork(entry.seq, state)) return true;
        if (entry.changed.includes('model')) out.push({ kind: 'param', key: `${entry.key}:model`, label: 'Model', value: entry.params.model });
        if (entry.changed.includes('effort')) {
          const thinking = entry.params.model_settings.thinking;
          out.push({ kind: 'param', key: `${entry.key}:effort`, label: 'Effort', value: thinking === null ? 'default' : thinking === false ? 'off' : thinking === true ? 'on' : thinking });
        }
        return true;
      }
    }
  }

  private emitResponse(entry: Extract<Entry, { kind: 'response' }>, state: SessionState, out: Item[]): boolean {
    const parts = entry.response.parts;
    for (let index = this.responseCursor.get(entry.key) ?? 0; index < parts.length; index++) {
      const part = parts[index]!;
      const progress = entry.liveId === null ? undefined : this.progress.get(`${entry.liveId}:${index}`);
      if (part.part_kind === 'text') {
        const text = (part as { content: string }).content;
        const rest = text.slice(progress?.chars ?? 0);
        if (rest.trim()) {
          out.push({ kind: 'assistant', key: `${entry.key}:${index}:${progress?.blocks ?? 0}`, markdown: rest, first: !progress?.blocks && this.startsSegment(parts, index) });
        }
      } else if (part.part_kind === 'thinking') {
        const text = (part as { content: string }).content;
        if (!progress?.done && text.trim()) out.push({ kind: 'thinking', key: `${entry.key}:${index}`, lines: text.trim().split('\n').length });
      } else if (part.part_kind === 'tool-call') {
        const tool = this.tool(state, (part as { tool_call_id: string }).tool_call_id);
        if (tool.result === null) {
          this.responseCursor.set(entry.key, index);
          return false;
        }
        out.push({ kind: 'tool', key: `${entry.key}:${index}`, view: toolView(tool) });
      }
    }
    this.responseCursor.delete(entry.key);
    return true;
  }

  /** live 响应：已结束的 part 整体提交；进行中的文本只提交稳定的顶层块（最后一个非空块之外）。 */
  private emitLive(live: LiveResponse | null, out: Item[]): void {
    if (live && live !== this.lastLive && this.lastLive && live.id !== this.lastLive.id && live.retry) {
      const printed = [...this.progress.entries()].some(([key, p]) => key.startsWith(`${this.lastLive!.id}:`) && (p.blocks > 0 || p.done));
      if (printed) out.push({ kind: 'retry', key: `retry:${live.id}`, attempt: live.retry.attempt });
    }
    this.lastLive = live;
    if (!live) return;
    for (let index = 0; index < live.parts.length; index++) {
      const part = live.parts[index]!;
      const key = `${live.id}:${index}`;
      const progress = this.progress.get(key) ?? { chars: 0, blocks: 0, done: false };
      if (progress.done) continue;
      const ended = live.timings[index]?.endedAt != null;
      if (part.part_kind === 'thinking') {
        if (!ended) return;
        const text = (part as { content: string }).content.trim();
        if (text) out.push({ kind: 'thinking', key: `live:${key}`, lines: text.split('\n').length });
        this.progress.set(key, { ...progress, done: true });
        continue;
      }
      if (part.part_kind !== 'text') return;
      const text = (part as { content: string }).content;
      const rest = text.slice(progress.chars);
      const first = progress.blocks === 0 && this.startsSegment(live.parts, index);
      if (ended) {
        if (rest.trim()) out.push({ kind: 'assistant', key: `live:${key}:${progress.blocks}`, markdown: rest, first });
        this.progress.set(key, { chars: text.length, blocks: progress.blocks + 1, done: true });
        continue;
      }
      const stable = stablePrefix(rest);
      if (stable > 0) {
        out.push({ kind: 'assistant', key: `live:${key}:${progress.blocks}`, markdown: rest.slice(0, stable), first });
        this.progress.set(key, { chars: progress.chars + stable, blocks: progress.blocks + 1, done: false });
      }
      return;
    }
  }

  /** 第一个 text part，或工具调用之后的 text part，带 `●`。 */
  private startsSegment(parts: readonly Part[], index: number): boolean {
    for (let i = index - 1; i >= 0; i--) {
      const kind = parts[i]!.part_kind;
      if (kind === 'thinking') continue;
      return kind !== 'text';
    }
    return true;
  }

  private tool(state: SessionState, id: string, call?: Extract<Part, { part_kind: 'tool-call' }>): ToolCallState {
    return (
      state.tools[id] ?? { id, call: (call as ToolCallState['call']) ?? null, display: null, parent: null, children: [], result: null, summary: null }
    );
  }

  private withNotices(state: SessionState, out: Item[]): Item[] {
    for (const notice of state.notices) {
      if (this.printedNotices.has(notice)) continue;
      this.printedNotices.add(notice);
      if (notice.kind === 'compaction_failed') {
        out.push({ kind: 'compaction-failed', key: `notice:${notice.at}:${notice.afterSeq}`, message: notice.error.message, code: notice.error.code, disabled: notice.disabled });
      }
    }
    return out;
  }
}

/** 文本开头稳定部分的长度：除最后一个非空白顶层块之外的块，且止于行边界。 */
export function stablePrefix(text: string): number {
  const tokens = lexBlocks(text);
  let last = tokens.length - 1;
  while (last >= 0 && tokens[last]!.type === 'space') last -= 1;
  if (last <= 0) return 0;
  let length = 0;
  for (let i = 0; i < last; i++) length += tokens[i]!.raw.length;
  if (!text.startsWith(tokens.slice(0, last).map((t) => t.raw).join(''))) return 0;
  return text[length - 1] === '\n' ? length : 0;
}

/** fork 写出的第一条 session.updated 与头记录同一时刻：它复制原会话的参数，不是一次变更。 */
function copiedByFork(seq: number, state: SessionState): boolean {
  const head = state.records[0];
  if (head?.kind !== 'session.created') return false;
  for (let i = state.records.length - 1; i >= 0; i--) {
    const record = state.records[i]!;
    if (record.seq === seq) return record.kind === 'session.updated' && record.data.at === head.data.created_at;
    if (record.seq < seq) return false;
  }
  return false;
}

function userContent(content: Extract<Entry, { kind: 'input' }>['content']): { text: string; images: number } {
  if (typeof content === 'string') return { text: content, images: 0 };
  let text = '';
  let images = 0;
  for (const item of content) {
    if (typeof item === 'string') text += (text ? '\n' : '') + item;
    else if (item.kind === 'text-content') text += (text ? '\n' : '') + item.content;
    else if (item.kind === 'image-url' || (item.kind === 'binary' && item.media_type.startsWith('image/'))) images += 1;
  }
  return { text, images };
}
