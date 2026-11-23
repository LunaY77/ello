import type { InputContent, ToolOutcome } from '@/lib/api';

/** 一次工具调用：`function_call` 与它的 `function_call_output` 合在一起；结果还没写入时 output 为 null。 */
export interface ToolCall {
  callId: string;
  /** 调用不在已加载的记录里（只拿到了结果）时为空串。 */
  name: string;
  arguments: string;
  output: string | InputContent[] | null;
  outcome: ToolOutcome | null;
  metadata: unknown;
}

export type ToolStatus =
  'running' | 'ok' | 'failed' | 'retry' | 'cancelled' | 'interrupted';

export interface DiffHunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  lines: string[];
}

type GrepOutput =
  | { paths: string[]; total: number }
  | {
      lines: { path: string; line: number; text: string; is_match: boolean }[];
      total: number;
    }
  | { counts: { path: string; count: number }[]; total: number };

/** 内置工具的参数与结构化输出（`meta.metadata`）；只在形状对得上时才有。 */
export type BuiltinView =
  | {
      name: 'bash';
      input: { command: string };
      output: { stdout: string; stderr: string; exit_code: number } | null;
    }
  | {
      name: 'bash_output';
      input: { task_id: string };
      output: { output: string; exit_code: number | null } | null;
    }
  | {
      name: 'edit';
      input: { file_path: string };
      output: { path: string; patch: DiffHunk[] } | null;
    }
  | {
      name: 'write';
      input: { file_path: string; content: string };
      output: {
        path: string;
        created: boolean;
        num_lines: number;
        patch: DiffHunk[] | null;
      } | null;
    }
  | {
      name: 'read';
      input: { file_path: string };
      output: {
        path: string;
        start_line: number;
        num_lines: number;
        total_lines: number;
        media_type?: string | null;
      } | null;
    }
  | {
      name: 'glob';
      input: { pattern: string };
      output: { paths: string[]; total: number } | null;
    }
  | { name: 'grep'; input: { pattern: string }; output: GrepOutput | null }
  | {
      name: 'skill';
      input: { skill: string };
      output: { level: string } | null;
    }
  | {
      name: 'task_status' | 'task_cancel';
      input: { task_id: string };
      output: { task_id: string; status: string } | null;
    }
  | {
      name: 'task_wait';
      input: { task_id: string };
      output: {
        task_id: string;
        status: string;
        content: string | null;
      } | null;
    };

export interface ToolView {
  id: string;
  status: ToolStatus;
  name: string;
  /** 工具名；调用不在已加载的记录里时为“工具结果”。 */
  title: string;
  /** 从参数里取的对象：路径、命令、模式…… */
  subject: string;
  /** 结束后的一句话结果。 */
  summary: string | null;
  error: { code: string | null; message: string } | null;
  builtin: BuiltinView | null;
  /** 模型给出的参数；不是合法 JSON 时为 undefined。 */
  input: unknown;
}

const RUN_CANCELLED = 'B2003';
/** 打开会话时给未配对调用补的结果（契约 §4.5）。 */
export const INTERRUPTED_OUTPUT =
  'Session interrupted; the tool call may or may not have run.';

const cache = new WeakMap<ToolCall, ToolView>();

/** 一次调用的显示数据；按 ToolCall 引用缓存。 */
export function toolView(call: ToolCall): ToolView {
  const cached = cache.get(call);
  if (cached) return cached;
  const view = build(call);
  cache.set(call, view);
  return view;
}

function build(call: ToolCall): ToolView {
  const input = parseArgs(call.arguments);
  const base = {
    id: call.callId,
    name: call.name,
    title: call.name || '工具结果',
    subject: subjectOf(call.name, input),
    input,
  };
  if (call.outcome === null)
    return {
      ...base,
      status: 'running',
      summary: null,
      error: null,
      builtin: builtinView(call.name, input, undefined),
    };
  if (call.outcome === 'retry')
    return {
      ...base,
      status: 'retry',
      summary: firstLine(outputText(call.output)),
      error: null,
      builtin: null,
    };
  if (call.outcome === 'success') {
    const builtin = builtinView(call.name, input, call.metadata);
    return {
      ...base,
      status: 'ok',
      summary: summaryOf(builtin),
      error: null,
      builtin,
    };
  }
  const text = outputText(call.output);
  if (text === INTERRUPTED_OUTPUT)
    return {
      ...base,
      status: 'interrupted',
      summary: '会话被打断，这次调用可能执行了也可能没有',
      error: null,
      builtin: null,
    };
  const error = failure(call.metadata, text);
  const cancelled = error.code === RUN_CANCELLED;
  return {
    ...base,
    status: cancelled ? 'cancelled' : 'failed',
    // 被叫停的调用不显示外壳给的英文原文，原文在展开的详情里。
    summary: cancelled ? '已叫停' : error.message,
    error,
    builtin: null,
  };
}

/** 工具结果的文字：字符串原样，内容块只取文字。 */
export function outputText(output: ToolCall['output']): string {
  if (output === null) return '';
  if (typeof output === 'string') return output;
  return output
    .map((part) => (part.type === 'input_text' ? part.text : '[图片]'))
    .join('\n');
}

function parseArgs(args: string): unknown {
  if (!args) return {};
  try {
    return JSON.parse(args);
  } catch {
    return undefined;
  }
}

function field(value: unknown, key: string): unknown {
  return value && typeof value === 'object'
    ? (value as Record<string, unknown>)[key]
    : undefined;
}

function str(value: unknown, key: string): string | null {
  const got = field(value, key);
  return typeof got === 'string' ? got : null;
}

const SUBJECT_KEYS: Record<string, string[]> = {
  read: ['file_path'],
  write: ['file_path'],
  edit: ['file_path'],
  bash: ['command'],
  bash_output: ['task_id'],
  glob: ['pattern'],
  grep: ['pattern'],
  skill: ['skill'],
  task_status: ['task_id'],
  task_wait: ['task_id'],
  task_cancel: ['task_id'],
  memory_read: ['name'],
  memory_write: ['name'],
  memory_delete: ['name'],
  delegate: ['agent', 'session_id'],
  schedule: ['name', 'at', 'action'],
  send_message: ['text'],
};

/** 从参数里取一个对象显示在工具名后面；不认识的工具取第一个字符串参数。 */
function subjectOf(name: string, input: unknown): string {
  const keys = SUBJECT_KEYS[name];
  if (keys) {
    for (const key of keys) {
      const value = str(input, key);
      if (value) return oneLine(value);
    }
    return '';
  }
  if (input && typeof input === 'object') {
    for (const value of Object.values(input)) {
      if (typeof value === 'string' && value) return oneLine(value);
    }
  }
  return '';
}

function oneLine(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}

function firstLine(text: string): string | null {
  const line = text.split('\n', 1)[0]?.trim();
  return line || null;
}

const isNum = (value: unknown) => typeof value === 'number';
const isStr = (value: unknown) => typeof value === 'string';
const isArr = (value: unknown) => Array.isArray(value);

/** 内置工具的参数与输出按需要的字段检查；对不上时退回通用显示。 */
function builtinView(
  name: string,
  input: unknown,
  metadata: unknown,
): BuiltinView | null {
  const key = SUBJECT_KEYS[name]?.[0];
  if (!key || !isStr(field(input, key))) return null;
  const output = metadata === undefined ? null : metadata;
  const has = (...checks: [string, (value: unknown) => boolean][]) =>
    output !== null && checks.every(([k, check]) => check(field(output, k)));
  let ok: boolean;
  switch (name) {
    case 'bash':
      ok = has(['stdout', isStr], ['stderr', isStr], ['exit_code', isNum]);
      break;
    case 'bash_output':
      ok = has(['output', isStr]);
      break;
    case 'edit':
      ok = has(['path', isStr], ['patch', isArr]);
      break;
    case 'write':
      ok =
        has(['path', isStr], ['num_lines', isNum]) &&
        isStr(field(input, 'content'));
      break;
    case 'read':
      ok = has(
        ['path', isStr],
        ['start_line', isNum],
        ['num_lines', isNum],
        ['total_lines', isNum],
      );
      break;
    case 'glob':
      ok = has(['paths', isArr], ['total', isNum]);
      break;
    case 'grep':
      ok =
        has(['total', isNum]) &&
        (isArr(field(output, 'paths')) ||
          isArr(field(output, 'lines')) ||
          isArr(field(output, 'counts')));
      break;
    case 'skill':
      ok = has(['level', isStr]);
      break;
    case 'task_status':
    case 'task_cancel':
    case 'task_wait':
      ok = has(['task_id', isStr], ['status', isStr]);
      break;
    default:
      return null;
  }
  if (output !== null && !ok) return null;
  return { name, input, output } as BuiltinView;
}

function summaryOf(builtin: BuiltinView | null): string | null {
  const output = builtin?.output;
  if (!builtin || !output) return null;
  switch (builtin.name) {
    case 'bash': {
      const { exit_code } = output as { exit_code: number };
      return exit_code === 0 ? null : `退出码 ${exit_code}`;
    }
    case 'glob':
      return `${(output as { total: number }).total} 个文件`;
    case 'grep':
      return `${(output as { total: number }).total} 处`;
    case 'read': {
      const read = output as { num_lines: number; media_type?: string | null };
      return read.media_type ? '图片' : `${read.num_lines} 行`;
    }
    default:
      return null;
  }
}

/** 失败结果的 metadata 带稳定错误码与文案；没有时用模型看到的文字。 */
function failure(
  metadata: unknown,
  text: string,
): { code: string | null; message: string } {
  const code = field(metadata, 'code');
  const message = field(metadata, 'message');
  if (code !== undefined && message !== undefined)
    return { code: String(code), message: String(message) };
  return { code: null, message: firstLine(text) ?? '工具失败' };
}
