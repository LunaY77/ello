import type { StreamEvent, StreamItem, StreamKind } from './types';

/** SSE 的一个事件：`event:` 字段（缺省 `message`）与 `data:` 各行用换行连起来的文字。 */
export interface SseFrame {
  event: string;
  data: string;
}

/**
 * `text/event-stream` 的分帧：按块喂入解码后的文字，返回这一块里完整的事件。
 * 一个事件可以拆在几块里，一块里也可以有几个事件；行尾可以是 `\n`、`\r\n` 或 `\r`。
 * 注释行（`:` 开头，例如 `: keep-alive`）和不认识的字段忽略。
 */
export class SseParser {
  #buffer = '';
  #event = '';
  #data: string[] = [];
  /** 上一块以 `\r` 结尾：下一块开头的 `\n` 属于同一个行尾。 */
  #pendingCr = false;
  #started = false;

  push(chunk: string): SseFrame[] {
    let text = chunk;
    if (!this.#started && text) {
      this.#started = true;
      if (text.startsWith('\uFEFF')) text = text.slice(1);
    }
    if (this.#pendingCr && text.startsWith('\n')) text = text.slice(1);
    this.#pendingCr = false;
    const buffer = this.#buffer + text;
    const frames: SseFrame[] = [];
    let start = 0;
    for (let index = 0; index < buffer.length; index++) {
      const char = buffer[index];
      if (char !== '\n' && char !== '\r') continue;
      const frame = this.#line(buffer.slice(start, index));
      if (frame) frames.push(frame);
      if (char === '\r') {
        if (index + 1 < buffer.length) {
          if (buffer[index + 1] === '\n') index += 1;
        } else this.#pendingCr = true;
      }
      start = index + 1;
    }
    this.#buffer = buffer.slice(start);
    return frames;
  }

  #line(line: string): SseFrame | null {
    if (line === '') {
      const frame =
        this.#data.length > 0
          ? { event: this.#event || 'message', data: this.#data.join('\n') }
          : null;
      this.#event = '';
      this.#data = [];
      return frame;
    }
    if (line.startsWith(':')) return null;
    const colon = line.indexOf(':');
    const field = colon < 0 ? line : line.slice(0, colon);
    let value = colon < 0 ? '' : line.slice(colon + 1);
    if (value.startsWith(' ')) value = value.slice(1);
    if (field === 'event') this.#event = value;
    else if (field === 'data') this.#data.push(value);
    return null;
  }
}

const KINDS = new Set<StreamKind>(['text', 'reasoning']);

/**
 * 把一个 SSE 事件解成逐字流的事件（契约 §10.10）：事件名取 `event:` 字段，`data:` 是 JSON。
 * 不认识的事件名、不是 JSON 或缺字段时返回 null，调用方跳过它。
 */
export function decodeStreamEvent(frame: SseFrame): StreamEvent | null {
  let data: unknown;
  try {
    data = JSON.parse(frame.data);
  } catch {
    return null;
  }
  if (!data || typeof data !== 'object') return null;
  const value = data as Record<string, unknown>;
  const runId = value.run_id;
  if (typeof runId !== 'string') return null;
  switch (frame.event) {
    case 'full': {
      if (!Array.isArray(value.items)) return null;
      const items = value.items.map(streamItem);
      if (items.some((item) => item === null)) return null;
      return { event: 'full', run_id: runId, items: items as StreamItem[] };
    }
    case 'delta': {
      const item = streamItem(value);
      return item && { event: 'delta', run_id: runId, ...item };
    }
    case 'discard':
      return { event: 'discard', run_id: runId };
    case 'end':
      return { event: 'end', run_id: runId };
    default:
      return null;
  }
}

function streamItem(value: unknown): StreamItem | null {
  if (!value || typeof value !== 'object') return null;
  const { kind, item_index: index, text } = value as Record<string, unknown>;
  if (
    !KINDS.has(kind as StreamKind) ||
    typeof index !== 'number' ||
    !Number.isInteger(index) ||
    index < 0 ||
    typeof text !== 'string'
  )
    return null;
  return { kind: kind as StreamKind, item_index: index, text };
}
