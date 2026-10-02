import * as validators from './generated/validators.js';
import type { BuiltinTools } from './generated/tools.js';
import type { ElloProtocol } from './generated/protocol.js';

/** Ajv standalone 生成的校验函数：返回 false 时 `errors` 为 Ajv 的错误列表。 */
export type Validator = ((value: unknown) => boolean) & { errors?: object[] | null };

type MethodName = keyof ElloProtocol['methods'];
type NotificationName = keyof ElloProtocol['notifications'];

const table = validators as unknown as Record<string, Validator>;
const key = (prefix: string, name: string) => `${prefix}_${name.replace(/[^A-Za-z0-9]/g, '_')}`;

let lastErrors: readonly object[] | null = null;

function run(name: string, value: unknown): boolean {
  const validator = table[name];
  if (validator === undefined) {
    lastErrors = [{ message: `no validator ${name}` }];
    return false;
  }
  const valid = validator(value);
  lastErrors = valid ? null : (validator.errors ?? null);
  return valid;
}

/** 运行时校验：与 Python 协议模型同一份 schema，在 codegen 时编译，运行时不调用 `new Function`。 */
export const validate = {
  /** 方法的 result。 */
  result(method: MethodName, value: unknown): boolean {
    return run(key('result', method), value);
  },
  /** 方法的 params（Client 构造的请求）。 */
  params(method: MethodName, value: unknown): boolean {
    return run(key('params', method), value);
  },
  /** 整条 JSON-RPC 通知：外层 envelope，再按 method 校验 params。 */
  notification(value: unknown): boolean {
    if (!run('envelope_notification', value)) return false;
    const { method, params } = value as { method: string; params: unknown };
    return run(key('notification', method as NotificationName), params);
  },
  /** 响应或通知的外层。 */
  envelope(value: unknown): boolean {
    const message = value as Record<string, unknown>;
    if ('method' in message) return run('envelope_notification', value);
    return run('error' in message ? 'envelope_error_response' : 'envelope_response', value);
  },
  /** `ello -p` 的输出行：stream-json 的头行，或 json 格式的结果。 */
  streamJson(kind: 'header' | 'print_result', value: unknown): boolean {
    return run(`stream_json_${kind}`, value);
  },
  /** 内置工具的参数（ToolCallPart.args）。 */
  toolInput(name: keyof BuiltinTools, value: unknown): boolean {
    return run(key('tool_input', name), value);
  },
  /** 内置工具的输出（ToolReturnPart.metadata）。 */
  toolOutput(name: keyof BuiltinTools, value: unknown): boolean {
    return run(key('tool_output', name), value);
  },
  /** 上一次校验失败时的错误。 */
  get errors(): readonly object[] | null {
    return lastErrors;
  },
};
