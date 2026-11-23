import { eventInput, type EventInput } from './event-input';
import type { ToolCall } from './tool-view';

import type {
  InputContent,
  RecordLine,
  RunEndStatus,
  Timestamp,
} from '@/lib/api';

/** 交付的一条输入里的图片：`image_ref` 是 `<seq>:<下标>`，从图片接口取。 */
export interface InputImage {
  ref: string | null;
  /** 记录里仍是内联 data URL 时（API 没有换成 ref）直接用。 */
  url: string | null;
}

/**
 * 对话视图里的一步。`turn` 为 true 的步骤开始新的一段（之前留出段间距）：
 * 主人的话、别的事件、进程重启后的续跑都开始新的一段。
 */
export type Step =
  | {
      kind: 'owner';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      eventId: number | null;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'event';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'resume';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      text: string;
    }
  | { kind: 'reasoning'; key: string; turn: false; text: string }
  | { kind: 'text'; key: string; turn: false; text: string; refusal: boolean }
  | { kind: 'tools'; key: string; turn: false; calls: ToolCall[] }
  | {
      kind: 'run.started';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
    }
  | {
      kind: 'run.ended';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
      startedAt: Timestamp | null;
      status: RunEndStatus;
      errorCode: string | null;
      errorMessage: string | null;
      /** 这次运行里 Agent 说的全部文字，供“复制回答”。 */
      text: string;
    }
  | {
      kind: 'compaction';
      key: string;
      turn: false;
      tokensBefore: number;
      summary: string;
    }
  | { kind: 'prune'; key: string; turn: false }
  | { kind: 'title'; key: string; turn: false; title: string };

export interface StepsResult {
  steps: Step[];
  /** 已加载的记录里开始了、还没有结束的运行。 */
  openRun: string | null;
}

function contentParts(content: string | InputContent[]): {
  text: string;
  images: InputImage[];
} {
  if (typeof content === 'string') return { text: content, images: [] };
  const texts: string[] = [];
  const images: InputImage[] = [];
  for (const part of content) {
    if (part.type === 'input_text') texts.push(part.text);
    else
      images.push({
        ref: part.image_ref ?? null,
        url: part.image_url ?? null,
      });
  }
  return { text: texts.join('\n'), images };
}

/**
 * 会话记录 -> 步骤（契约 §10.4）：user message 是主人的话或一条事件；`function_call` 与它的
 * `function_call_output` 合成一步，同一次模型请求连续发出的调用放在同一步；reasoning 只显示 summary。
 */
export function buildSteps(records: readonly RecordLine[]): StepsResult {
  const steps: Step[] = [];
  const calls = new Map<string, ToolCall>();
  const runStarts = new Map<string, Timestamp>();
  let runTexts: string[] = [];
  let openRun: string | null = null;
  let titled = false;
  // 上一条 item 是 function_call 时它所在的那一步与 response_id，用来把同一次请求的调用合在一起。
  let toolStep: Extract<Step, { kind: 'tools' }> | null = null;
  let toolResponse: string | undefined;
  for (const line of records) {
    const key = `r:${line.seq}`;
    if (line.kind !== 'item') toolStep = null;
    switch (line.kind) {
      case 'session.created':
        break;
      case 'run.started':
        openRun = line.data.run_id;
        runStarts.set(line.data.run_id, line.data.at);
        runTexts = [];
        steps.push({
          kind: 'run.started',
          key,
          turn: false,
          runId: line.data.run_id,
          at: line.data.at,
        });
        break;
      case 'run.ended':
        if (openRun === line.data.run_id) openRun = null;
        steps.push({
          kind: 'run.ended',
          key,
          turn: false,
          runId: line.data.run_id,
          at: line.data.at,
          startedAt: runStarts.get(line.data.run_id) ?? null,
          status: line.data.status,
          errorCode: line.data.error_code,
          errorMessage: line.data.error_message,
          text: runTexts.join('\n\n'),
        });
        runTexts = [];
        break;
      case 'compaction':
        steps.push({
          kind: 'compaction',
          key,
          turn: false,
          tokensBefore: line.data.tokens_before,
          summary: line.data.summary,
        });
        break;
      case 'prune':
        steps.push({ kind: 'prune', key, turn: false });
        break;
      case 'session.updated': {
        const title = line.data.title;
        // 第一次得到标题（自动标题）不是改名，不显示。
        if (title && titled)
          steps.push({ kind: 'title', key, turn: false, title });
        if (title) titled = true;
        break;
      }
      case 'item': {
        const { item, meta } = line.data;
        if (item.type !== 'function_call') toolStep = null;
        if (item.type === 'message' && item.role === 'user') {
          const { text, images } = contentParts(item.content);
          const inputId = meta.input_id ?? '';
          if (inputId.startsWith('resume:')) {
            steps.push({
              kind: 'resume',
              key,
              turn: true,
              seq: line.seq,
              at: meta.at,
              text,
            });
            break;
          }
          const input = eventInput(text, meta.event);
          const eventId = inputId.startsWith('event:')
            ? Number(inputId.slice('event:'.length))
            : null;
          // 没有事件头的输入（旧记录或外部 Harness）按主人的话显示。
          if (input.kind === null || input.kind === 'owner.message')
            steps.push({
              kind: 'owner',
              key,
              turn: true,
              seq: line.seq,
              at: meta.at,
              eventId: Number.isFinite(eventId) ? eventId : null,
              input,
              images,
            });
          else
            steps.push({
              kind: 'event',
              key,
              turn: true,
              seq: line.seq,
              at: meta.at,
              input,
              images,
            });
        } else if (item.type === 'message') {
          for (const [index, part] of item.content.entries()) {
            const text = part.type === 'output_text' ? part.text : part.refusal;
            if (!text) continue;
            if (part.type === 'output_text') runTexts.push(text);
            steps.push({
              kind: 'text',
              key: `${key}:${index}`,
              turn: false,
              text,
              refusal: part.type === 'refusal',
            });
          }
        } else if (item.type === 'reasoning') {
          const text = item.summary
            .map((part) => part.text)
            .filter(Boolean)
            .join('\n\n');
          // 只有加密内容、没有 summary 的推理不显示。
          if (text) steps.push({ kind: 'reasoning', key, turn: false, text });
        } else if (item.type === 'function_call') {
          const call: ToolCall = {
            callId: item.call_id,
            name: item.name,
            arguments: item.arguments,
            output: null,
            outcome: null,
            metadata: undefined,
          };
          calls.set(item.call_id, call);
          if (toolStep && toolResponse === meta.response_id) {
            toolStep.calls.push(call);
          } else {
            toolStep = { kind: 'tools', key, turn: false, calls: [call] };
            toolResponse = meta.response_id;
            steps.push(toolStep);
          }
        } else {
          const known = calls.get(item.call_id);
          const result = {
            output: item.output,
            outcome: meta.outcome ?? 'success',
            metadata: meta.metadata,
          };
          if (known) Object.assign(known, result);
          else
            // 调用在更早、还没加载的那一页里：单独显示结果。
            steps.push({
              kind: 'tools',
              key,
              turn: false,
              calls: [
                { callId: item.call_id, name: '', arguments: '', ...result },
              ],
            });
        }
        break;
      }
    }
  }
  return { steps, openRun };
}
