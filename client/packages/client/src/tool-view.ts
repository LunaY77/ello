import { validate, type BuiltinTools } from '@ello/protocol';
import type { ToolCallState } from './state/types.js';

export type BuiltinToolView = {
  [K in keyof BuiltinTools]: { name: K; input: BuiltinTools[K]['input']; output: BuiltinTools[K]['output'] | null };
}[keyof BuiltinTools];

export interface ToolView {
  id: string;
  status: 'running' | 'ok' | 'failed' | 'retry' | 'cancelled';
  name: string;
  title: string;
  subject: string;
  summary: string | null;
  error: { code: string; message: string } | null;
  builtin: BuiltinToolView | null;
  parent: string | null;
  children: readonly string[];
}

const cache = new WeakMap<ToolCallState, ToolView>();
const RUN_CANCELLED = 'B2003';

/** 一次工具调用的卡片数据；内置工具的 input/output 只在这里校验一次。结果按 ToolCallState 引用缓存。 */
export function toolView(call: ToolCallState): ToolView {
  const cached = cache.get(call);
  if (cached) return cached;
  const view = build(call);
  cache.set(call, view);
  return view;
}

function build(state: ToolCallState): ToolView {
  const name = state.call?.tool_name ?? state.result?.tool_name ?? '';
  const base = {
    id: state.id,
    name,
    title: state.display?.title ?? name,
    subject: state.display?.summary ?? '',
    parent: state.parent,
    children: state.children,
  };
  const result = state.result;
  if (result === null) return { ...base, status: 'running', summary: null, error: null, builtin: builtinView(state, false) };
  if (result.part_kind === 'retry-prompt') return { ...base, status: 'retry', summary: null, error: null, builtin: null };
  if (result.outcome === 'success') {
    return { ...base, status: 'ok', summary: state.summary, error: null, builtin: builtinView(state, true) };
  }
  const error = failure(result.content);
  const status = error.code === RUN_CANCELLED ? 'cancelled' : 'failed';
  return { ...base, status, summary: error.message, error, builtin: null };
}

function builtinView(state: ToolCallState, finished: boolean): BuiltinToolView | null {
  const call = state.call;
  if (call === null) return null;
  // 未知工具没有对应的校验函数，validate 返回 false。
  const name = call.tool_name as keyof BuiltinTools;
  const input = parseArgs(call.args);
  if (input === undefined || !validate.toolInput(name, input)) return null;
  if (!finished) return { name, input, output: null } as unknown as BuiltinToolView;
  const output = state.result?.part_kind === 'tool-return' ? state.result.metadata : undefined;
  if (!validate.toolOutput(name, output)) return null;
  return { name, input, output } as unknown as BuiltinToolView;
}

function parseArgs(args: unknown): unknown {
  if (typeof args !== 'string') return args ?? {};
  try {
    return JSON.parse(args);
  } catch {
    return undefined;
  }
}

function failure(content: unknown): { code: string; message: string } {
  if (content && typeof content === 'object' && 'code' in content && 'message' in content) {
    return { code: String(content.code), message: String(content.message) };
  }
  return { code: 'A0001', message: typeof content === 'string' ? content : 'Tool failed' };
}
