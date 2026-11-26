/**
 * 没有被专门显示的参数，在卡片底部“其他参数”里原样列出：键和值（值是 JSON 文本，字符串原样）。
 * `nonstandard` 表示这是工具的已知参数，但值的写法不标准（类型或范围和参数定义不一致）：
 * 卡片不解释它，只说明外壳可能按自己的规则理解，也可能拒绝。
 */
export interface ExtraArg {
  key: string;
  value: string;
  nonstandard: boolean;
  /** 值里嵌套的数超出安全整数：浏览器解析时已经丢了精度，卡片上的数字可能不精确。 */
  inexact: boolean;
}

/** `bash` 不写 `timeout` 时外壳用的默认超时（秒）。 */
export const BASH_DEFAULT_TIMEOUT = 120;

export type ActionView =
  | {
      kind: 'bash';
      /** 写成字符串时的值；没给、或写得不标准（原样列在“其他参数”里）时为 null。 */
      command: string | null;
      /** `run_in_background` 写成 `true`/`false` 时的值；没写为 null。外壳批准后一律按前台执行。 */
      background: boolean | null;
      /** `timeout` 写成 1 到 600 的整数时的值；没写为 null，界面显示默认值。 */
      timeout: number | null;
      /** 写了 `timeout` 但不是标准写法：不显示默认值，参数原样列在“其他参数”里。 */
      timeoutListed: boolean;
      extra: ExtraArg[];
    }
  | {
      kind: 'edit';
      /** 三个字符串参数写得不标准时为 null（原样列在“其他参数”里）。 */
      path: string | null;
      before: string | null;
      after: string | null;
      /** `replace_all` 写成 `true`/`false` 时的值；没写为 null。 */
      replaceAll: boolean | null;
      extra: ExtraArg[];
    }
  | {
      kind: 'write';
      path: string | null;
      content: string | null;
      extra: ExtraArg[];
    }
  | { kind: 'message'; text: string | null; extra: ExtraArg[] }
  | {
      kind: 'delegate';
      /** `action` 写成 `start`/`cancel` 时的值；没写按 `start`；没给、或写得不标准（原样列在“其他参数”里）时为 null。 */
      action: 'start' | 'cancel' | null;
      agent: string | null;
      task: string | null;
      /** 在哪个目录里做。 */
      cwd: string | null;
      /** 接着哪个子会话做（`continue_session`）。 */
      continueSession: string | null;
      /** 要取消的子会话（`session_id`）。 */
      sessionId: string | null;
      extra: ExtraArg[];
    }
  | {
      kind: 'timer';
      /** 没给、或写得不标准（原样列在“其他参数”里）时为 null。 */
      action:
        | 'once'
        | 'recurring'
        | 'followup'
        | 'schedule'
        | 'list'
        | 'cancel'
        | null;
      name: string | null;
      at: string | null;
      cron: string | null;
      timezone: string | null;
      prompt: string | null;
      timerId: number | null;
      extra: ExtraArg[];
    }
  | { kind: 'generic'; tool: string; pretty: string; inexact: boolean }
  /** 参数不是合法的 JSON 对象：原文显示。 */
  | { kind: 'raw'; tool: string; text: string };
