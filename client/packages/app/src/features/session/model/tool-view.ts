import { z } from 'zod';

import type { ToolOutcome } from '@/lib/api';
import { pickText, type Locale } from '@/lib/i18n';

/**
 * 一次工具调用：`function_call` 与它的 `function_call_output` 合在一起；结果还没写入时 output 为 null。
 * 运行时 JSONL 的 `output` 除 `string` / `InputContent[]` 外，也可能为结构化对象
 * （如 `{ exit_code, output }`）或原始值，展示前统一由 `outputText` 安全归一化。
 */
export interface ToolCall {
  callId: string;
  /** 调用不在已加载的记录里（只拿到了结果）时为空串。 */
  name: string;
  arguments: string;
  output: unknown;
  outcome: ToolOutcome | null;
  metadata: unknown;
}

export type ToolStatus =
  'running' | 'ok' | 'failed' | 'retry' | 'cancelled' | 'interrupted';

const DiffHunkSchema = z.object({
  old_start: z.number(),
  old_lines: z.number(),
  new_start: z.number(),
  new_lines: z.number(),
  lines: z.array(z.string()),
});

export type DiffHunk = z.infer<typeof DiffHunkSchema>;

const GrepOutputSchema = z.union([
  z.object({ paths: z.array(z.string()), total: z.number() }),
  z.object({
    lines: z.array(
      z.object({
        path: z.string(),
        line: z.number(),
        text: z.string(),
        is_match: z.boolean(),
      }),
    ),
    total: z.number(),
  }),
  z.object({
    counts: z.array(z.object({ path: z.string(), count: z.number() })),
    total: z.number(),
  }),
]);

export type GrepOutput = z.infer<typeof GrepOutputSchema>;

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

const RUN_CANCELLED = 'session.run_cancelled';
/** 打开会话时给未配对调用补的结果（契约 §4.5）。 */
export const INTERRUPTED_OUTPUT =
  'Session interrupted; the tool call may or may not have run.';

const cacheByLocale: Record<Locale, WeakMap<ToolCall, ToolView>> = {
  'zh-CN': new WeakMap<ToolCall, ToolView>(),
  en: new WeakMap<ToolCall, ToolView>(),
};

/** 一次调用的显示数据；按 ToolCall 引用与语言缓存。 */
export function toolView(call: ToolCall, locale: Locale = 'zh-CN'): ToolView {
  const bucket = cacheByLocale[locale];
  const cached = bucket.get(call);
  if (cached) return cached;
  const view = build(call, locale);
  bucket.set(call, view);
  return view;
}

/** 跨四引擎（Native / Claude / Agy / Codex）工具名大小写与别名归一化。 */
export function normalizeToolName(rawName: string): string {
  if (typeof rawName !== 'string') return '';
  const lower = rawName.trim().toLowerCase();
  switch (lower) {
    case 'bash':
    case 'run_command':
    case 'shell':
    case 'exec':
    case 'terminal':
      return 'bash';
    case 'read':
    case 'read_file':
    case 'view_file':
      return 'read';
    case 'edit':
    case 'edit_file':
    case 'replace_file_content':
    case 'multi_replace_file_content':
    case 'apply_patch':
      return 'edit';
    case 'write':
    case 'write_file':
    case 'create_file':
    case 'write_to_file':
      return 'write';
    case 'grep':
    case 'grep_search':
      return 'grep';
    case 'glob':
    case 'find_by_name':
    case 'list_dir':
      return 'glob';
    default:
      return lower;
  }
}

function build(call: ToolCall, locale: Locale): ToolView {
  const input = parseArgs(call.arguments);
  const safeName = typeof call.name === 'string' ? call.name : '';
  const normalizedName = normalizeToolName(safeName);
  const base = {
    id: call.callId,
    name: safeName,
    title: safeName || pickText(locale, { zh: '工具结果', en: 'Tool result' }),
    subject: subjectOf(normalizedName, input),
    input,
  };
  if (call.outcome === null)
    return {
      ...base,
      status: 'running',
      summary: null,
      error: null,
      builtin: builtinView(normalizedName, input, undefined, null, locale),
    };
  if (call.outcome === 'retry')
    return {
      ...base,
      status: 'retry',
      summary: firstLine(outputText(call.output, locale)),
      error: null,
      builtin: null,
    };
  if (call.outcome === 'success') {
    const builtin = builtinView(
      normalizedName,
      input,
      call.metadata,
      call.output,
      locale,
    );
    return {
      ...base,
      status: 'ok',
      summary: summaryOf(builtin, locale),
      error: null,
      builtin,
    };
  }
  const text = outputText(call.output, locale);
  if (text === INTERRUPTED_OUTPUT)
    return {
      ...base,
      status: 'interrupted',
      summary: pickText(locale, {
        zh: '会话被打断，这次调用可能执行了也可能没有',
        en: 'Session interrupted; this call may or may not have run',
      }),
      error: null,
      builtin: null,
    };
  const error = failure(call.metadata, text, locale);
  const cancelled = error.code === RUN_CANCELLED;
  return {
    ...base,
    status: cancelled ? 'cancelled' : 'failed',
    // 被停止的调用不显示服务给的英文原文，原文在展开的详情里。
    summary: cancelled
      ? pickText(locale, { zh: '已停止', en: 'Stopped' })
      : error.message,
    error,
    builtin: null,
  };
}

const OUTPUT_TEXT_KEYS = [
  'output',
  'stdout',
  'text',
  'content',
  'message',
  'result',
  'error',
] as const;

/**
 * 安全序列化任意值为可读 JSON 字符串：防御循环引用、`bigint` 与自定义 `toJSON` 抛错，
 * 保证任何畸形工具参数或结果都不会击穿 React 渲染树。
 */
export function safeStringify(value: unknown, space = 2): string {
  const seen = new WeakSet<object>();
  try {
    const encoded: string | undefined = JSON.stringify(
      value,
      (_key, current: unknown) => {
        if (typeof current === 'bigint') return current.toString();
        if (current !== null && typeof current === 'object') {
          if (seen.has(current)) return '[Circular]';
          seen.add(current);
        }
        return current;
      },
      space,
    );
    return typeof encoded === 'string' ? encoded : '[Unserializable]';
  } catch {
    return '[Unserializable]';
  }
}

/**
 * 格式化工具调用参数为可读字符串：兼容合法 JSON 串、截断非 JSON 串、已解析对象或空值，永不抛异常。
 */
export function formatToolArguments(args: unknown): string {
  if (args === null || args === undefined) return '{}';
  if (typeof args === 'string') {
    const trimmed = args.trim();
    if (!trimmed) return '{}';
    try {
      return safeStringify(JSON.parse(trimmed), 2);
    } catch {
      // 参数不是合法 JSON（例如模型输出被截断）：原样显示。
      return args;
    }
  }
  return safeStringify(args, 2);
}

function formatOutputValue(
  value: unknown,
  seen: WeakSet<object>,
  locale: Locale,
): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  if (
    typeof value === 'number' ||
    typeof value === 'boolean' ||
    typeof value === 'bigint'
  ) {
    return String(value);
  }
  if (Array.isArray(value)) {
    if (seen.has(value)) return '[Circular]';
    seen.add(value);
    return value
      .map((part) => {
        if (part === null || part === undefined) return '';
        if (typeof part === 'string') return part;
        if (typeof part === 'object' && !Array.isArray(part)) {
          const item = part as Record<string, unknown>;
          if (item.type === 'input_text' && typeof item.text === 'string') {
            return item.text;
          }
          if (item.type === 'input_image' || item.type === 'image') {
            return pickText(locale, { zh: '[图片]', en: '[Image]' });
          }
        }
        return formatOutputValue(part, seen, locale);
      })
      .join('\n');
  }
  if (typeof value === 'object') {
    if (seen.has(value)) return '[Circular]';
    seen.add(value);
    const record = value as Record<string, unknown>;
    const exitCode = extractNumericExitCode(record);

    // 优先处理带 stdout/stderr 的命令类对象，避免丢弃 stderr
    if ('stdout' in record || 'stderr' in record) {
      const stdoutText =
        record.stdout !== undefined && record.stdout !== null
          ? formatOutputValue(record.stdout, seen, locale)
          : '';
      const stderrText =
        record.stderr !== undefined && record.stderr !== null
          ? formatOutputValue(record.stderr, seen, locale)
          : '';
      const combined =
        stdoutText && stderrText
          ? `${stdoutText}\nstderr:\n${stderrText}`
          : stdoutText || stderrText;
      if (combined) {
        return exitCode !== null && exitCode !== 0
          ? `${combined}\n(exit_code: ${exitCode})`
          : combined;
      }
      if (exitCode !== null) return `exit_code: ${exitCode}`;
    }

    // 常见结构化工具返回（如 `{ exit_code: 0, output: "..." }` / `{ text }` / `{ content }` / `{ message }`）
    for (const key of OUTPUT_TEXT_KEYS) {
      const candidate = record[key];
      if (candidate === undefined || candidate === null) continue;
      const extracted = formatOutputValue(candidate, seen, locale);
      if (extracted) {
        return exitCode !== null && exitCode !== 0
          ? `${extracted}\n(exit_code: ${exitCode})`
          : extracted;
      }
    }

    if (exitCode !== null) return `exit_code: ${exitCode}`;
    return safeStringify(value, 2);
  }
  if (typeof value === 'symbol') return value.toString();
  if (typeof value === 'function') {
    return `[Function ${value.name || 'anonymous'}]`;
  }
  return '';
}

/**
 * 工具结果的文字归一化：安全处理 string、内容块数组、结构化对象（含 `{ exit_code, output }`）、
 * 原始值、null/undefined 及循环引用，任何输入绝不抛异常。
 */
export function outputText(output: unknown, locale: Locale = 'zh-CN'): string {
  return formatOutputValue(output, new WeakSet<object>(), locale);
}

function parseArgs(args: unknown): unknown {
  if (args === null || args === undefined || args === '') return {};
  if (typeof args !== 'string') return args;
  try {
    return JSON.parse(args);
  } catch {
    return undefined;
  }
}

const RecordSchema = z.record(z.string(), z.unknown());

function field(value: unknown, key: string): unknown {
  const parsed = RecordSchema.safeParse(value);
  return parsed.success ? parsed.data[key] : undefined;
}

function str(value: unknown, key: string): string | null {
  const got = field(value, key);
  return typeof got === 'string' ? got : null;
}

const SUBJECT_KEYS: Record<string, string[]> = {
  read: ['file_path', 'path', 'Path', 'AbsolutePath'],
  write: ['file_path', 'path', 'Path', 'TargetFile'],
  edit: ['file_path', 'path', 'Path', 'TargetFile'],
  bash: ['command', 'cmd', 'CommandLine'],
  bash_output: ['task_id'],
  glob: ['pattern', 'path', 'Pattern'],
  grep: ['pattern', 'query', 'Query'],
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

/** 从参数里取一个对象显示在工具名后面；未知的工具取第一个字符串参数。 */
function subjectOf(name: string, input: unknown): string {
  const keys = SUBJECT_KEYS[name];
  if (keys) {
    for (const key of keys) {
      const value = str(input, key);
      if (value) return oneLine(value);
    }
    return '';
  }
  const parsed = RecordSchema.safeParse(input);
  if (parsed.success) {
    for (const value of Object.values(parsed.data)) {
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

const BashInputSchema = z.object({ command: z.string() });
const BashOutputSchema = z.object({
  stdout: z.string(),
  stderr: z.string(),
  exit_code: z.number(),
});

const BashOutputInputSchema = z.object({ task_id: z.string() });
const BashOutputOutSchema = z.object({
  output: z.string(),
  exit_code: z.number().nullable().optional(),
});

const FilePathInputSchema = z.object({ file_path: z.string() });
const EditOutputSchema = z.object({
  path: z.string(),
  patch: z.array(DiffHunkSchema),
});

const WriteInputSchema = z.object({
  file_path: z.string(),
  content: z.string(),
});
const WriteOutputSchema = z.object({
  path: z.string(),
  created: z.boolean().optional(),
  num_lines: z.number(),
  patch: z.array(DiffHunkSchema).nullable().optional(),
});

const ReadOutputSchema = z.object({
  path: z.string(),
  start_line: z.number(),
  num_lines: z.number(),
  total_lines: z.number(),
  media_type: z.string().nullable().optional(),
});

const PatternInputSchema = z.object({ pattern: z.string() });
const GlobOutputSchema = z.object({
  paths: z.array(z.string()),
  total: z.number(),
});

const SkillInputSchema = z.object({ skill: z.string() });
const SkillOutputSchema = z.object({ level: z.string() });

const TaskInputSchema = z.object({ task_id: z.string() });
const TaskOutputSchema = z.object({
  task_id: z.string(),
  status: z.string(),
});
const TaskWaitOutputSchema = z.object({
  task_id: z.string(),
  status: z.string(),
  content: z.string().nullable().optional(),
});

function parseBuiltin<I, O>(
  inputSchema: z.ZodType<I>,
  outputSchema: z.ZodType<O>,
  input: unknown,
  metadata: unknown,
): { input: I; output: O | null } | null {
  const parsedIn = inputSchema.safeParse(input);
  if (!parsedIn.success) return null;
  if (metadata === undefined || metadata === null) {
    return { input: parsedIn.data, output: null };
  }
  const parsedOut = outputSchema.safeParse(metadata);
  if (!parsedOut.success) return null;
  return { input: parsedIn.data, output: parsedOut.data };
}

function extractBashCommand(input: unknown): string | null {
  return (
    str(input, 'command') ?? str(input, 'cmd') ?? str(input, 'CommandLine')
  );
}

function extractFilePathArg(input: unknown): string | null {
  return (
    str(input, 'file_path') ??
    str(input, 'path') ??
    str(input, 'Path') ??
    str(input, 'TargetFile') ??
    str(input, 'AbsolutePath')
  );
}

function extractNumericExitCode(metadata: unknown): number | null {
  const parsed = RecordSchema.safeParse(metadata);
  if (!parsed.success) return null;
  const raw = parsed.data.exit_code ?? parsed.data.exitCode;
  return typeof raw === 'number' && Number.isFinite(raw) ? raw : null;
}

/** 内置工具的参数与输出按 Zod 严格校验；兼容跨引擎大小写工具名与通用参数键。 */
function builtinView(
  name: string,
  input: unknown,
  metadata: unknown,
  rawOutput: ToolCall['output'],
  locale: Locale,
): BuiltinView | null {
  switch (name) {
    case 'bash': {
      const command = extractBashCommand(input);
      if (!command) return null;
      const normalizedInput = { command };
      const r = parseBuiltin(
        BashInputSchema,
        BashOutputSchema,
        normalizedInput,
        metadata,
      );
      if (r) {
        return { name, input: r.input, output: r.output };
      }
      if (rawOutput !== null && rawOutput !== undefined) {
        const rawRecord = RecordSchema.safeParse(rawOutput);
        const rawStdout =
          rawRecord.success && typeof rawRecord.data.stdout === 'string'
            ? rawRecord.data.stdout
            : null;
        const rawStderr =
          rawRecord.success && typeof rawRecord.data.stderr === 'string'
            ? rawRecord.data.stderr
            : '';
        return {
          name,
          input: normalizedInput,
          output: {
            stdout: rawStdout ?? outputText(rawOutput, locale),
            stderr: rawStderr,
            exit_code:
              extractNumericExitCode(metadata) ??
              extractNumericExitCode(rawOutput) ??
              0,
          },
        };
      }
      return { name, input: normalizedInput, output: null };
    }
    case 'bash_output': {
      const r = parseBuiltin(
        BashOutputInputSchema,
        BashOutputOutSchema,
        input,
        metadata,
      );
      if (!r) return null;
      return {
        name,
        input: r.input,
        output: r.output
          ? { output: r.output.output, exit_code: r.output.exit_code ?? null }
          : null,
      };
    }
    case 'edit': {
      const filePath = extractFilePathArg(input);
      if (!filePath) return null;
      const r = parseBuiltin(
        FilePathInputSchema,
        EditOutputSchema,
        { file_path: filePath },
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'write': {
      const filePath = extractFilePathArg(input);
      const content = str(input, 'content') ?? str(input, 'CodeContent');
      if (!filePath || content === null) return null;
      const r = parseBuiltin(
        WriteInputSchema,
        WriteOutputSchema,
        { file_path: filePath, content },
        metadata,
      );
      if (!r) return null;
      return {
        name,
        input: r.input,
        output: r.output
          ? {
              path: r.output.path,
              created: r.output.created ?? false,
              num_lines: r.output.num_lines,
              patch: r.output.patch ?? null,
            }
          : null,
      };
    }
    case 'read': {
      const filePath = extractFilePathArg(input);
      if (!filePath) return null;
      const r = parseBuiltin(
        FilePathInputSchema,
        ReadOutputSchema,
        { file_path: filePath },
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'glob': {
      const r = parseBuiltin(
        PatternInputSchema,
        GlobOutputSchema,
        input,
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'grep': {
      const r = parseBuiltin(
        PatternInputSchema,
        GrepOutputSchema,
        input,
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'skill': {
      const r = parseBuiltin(
        SkillInputSchema,
        SkillOutputSchema,
        input,
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'task_status':
    case 'task_cancel': {
      const r = parseBuiltin(
        TaskInputSchema,
        TaskOutputSchema,
        input,
        metadata,
      );
      return r ? { name, input: r.input, output: r.output } : null;
    }
    case 'task_wait': {
      const r = parseBuiltin(
        TaskInputSchema,
        TaskWaitOutputSchema,
        input,
        metadata,
      );
      if (!r) return null;
      return {
        name,
        input: r.input,
        output: r.output
          ? {
              task_id: r.output.task_id,
              status: r.output.status,
              content: r.output.content ?? null,
            }
          : null,
      };
    }
    default:
      return null;
  }
}

function summaryOf(builtin: BuiltinView | null, locale: Locale): string | null {
  if (!builtin?.output) return null;
  switch (builtin.name) {
    case 'bash':
      return builtin.output.exit_code === 0
        ? null
        : pickText(locale, {
            zh: `退出码 ${builtin.output.exit_code}`,
            en: `Exit code ${builtin.output.exit_code}`,
          });
    case 'glob':
      return pickText(locale, {
        zh: `${builtin.output.total} 个文件`,
        en:
          builtin.output.total === 1
            ? '1 file'
            : `${builtin.output.total} files`,
      });
    case 'grep':
      return pickText(locale, {
        zh: `${builtin.output.total} 处`,
        en:
          builtin.output.total === 1
            ? '1 match'
            : `${builtin.output.total} matches`,
      });
    case 'read':
      return builtin.output.media_type
        ? pickText(locale, { zh: '图片', en: 'Image' })
        : pickText(locale, {
            zh: `${builtin.output.num_lines} 行`,
            en:
              builtin.output.num_lines === 1
                ? '1 line'
                : `${builtin.output.num_lines} lines`,
          });
    default:
      return null;
  }
}

const FailureSchema = z.object({
  code: z.string(),
  message: z.string(),
});

/** 失败结果的 metadata 带稳定错误码与文案；没有时用模型看到的文字。 */
function failure(
  metadata: unknown,
  text: string,
  locale: Locale,
): { code: string | null; message: string } {
  const parsed = FailureSchema.safeParse(metadata);
  if (parsed.success) return parsed.data;
  return {
    code: null,
    message:
      firstLine(text) ??
      pickText(locale, { zh: '工具失败', en: 'Tool failed' }),
  };
}
