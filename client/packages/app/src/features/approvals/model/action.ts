/**
 * 一张审批要做的事：按工具把存下的参数 JSON（`arguments`，原样）解析成界面要显示的样子。
 * `summary` 只有前 200 字符，这里一律以 `arguments` 为准。
 */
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

type Args = Record<string, unknown>;

function parse(raw: string): Args | null {
  try {
    const value: unknown = JSON.parse(raw);
    return typeof value === 'object' && value !== null && !Array.isArray(value)
      ? (value as Args)
      : null;
  } catch {
    return null;
  }
}

function text(value: unknown): string | null {
  return typeof value === 'string' ? value : null;
}

/**
 * 值是标准写法才专门显示，严格按 JSON 的类型判断，不做任何转换：
 * 字符串就是字符串；整数是安全整数且在范围内；布尔只有 `true` 和 `false`。
 * 其它写法（字符串数字、`"true"`、`1.5`、`null`……）外壳可能按自己的规则理解，也可能拒绝，
 * 卡片不猜，原样列进“其他参数”。注意 JSON 的 `1.0` 解析后和 `1` 无法区分，按整数显示。
 */
function int(value: unknown, min: number, max: number): number | null {
  return typeof value === 'number' &&
    Number.isSafeInteger(value) &&
    value >= min &&
    value <= max
    ? value
    : null;
}

function bool(value: unknown): boolean | null {
  return typeof value === 'boolean' ? value : null;
}

/** 每个工具的已知参数：它们的值写得不标准时，“其他参数”里要加说明。 */
const KNOWN_KEYS: Record<string, readonly string[]> = {
  bash: ['command', 'timeout', 'run_in_background'],
  edit: ['file_path', 'old_string', 'new_string', 'replace_all'],
  write: ['file_path', 'content'],
  send_message: ['text'],
  delegate: [
    'action',
    'agent',
    'task',
    'cwd',
    'continue_session',
    'session_id',
  ],
  timer: ['action', 'at', 'cron', 'name', 'timezone', 'prompt', 'timer_id'],
  schedule: ['action', 'at', 'cron', 'name', 'timezone', 'prompt', 'timer_id'],
};

/** 超出安全整数范围的数解析后已经不准确，不显示它。 */
const TOO_BIG = '（数太大，无法精确显示）';

function unsafeInt(value: unknown): boolean {
  return (
    typeof value === 'number' &&
    Number.isInteger(value) &&
    !Number.isSafeInteger(value)
  );
}

/** 嵌套在数组或对象里的值中，有没有超出安全整数的数。 */
function hasUnsafe(value: unknown): boolean {
  if (unsafeInt(value)) return true;
  if (Array.isArray(value)) return value.some(hasUnsafe);
  if (typeof value === 'object' && value !== null)
    return Object.values(value).some(hasUnsafe);
  return false;
}

/**
 * 参数里没有被专门显示的字段：原样列出，不悄悄略去。
 * `used` 只含值是标准写法、已经专门显示了的键；键存在就不会消失。
 */
function rest(tool: string, args: Args, used: readonly string[]): ExtraArg[] {
  const known = KNOWN_KEYS[tool] ?? [];
  return Object.entries(args)
    .filter(([key]) => !used.includes(key))
    .map(([key, value]) => ({
      key,
      value:
        typeof value === 'string'
          ? value
          : unsafeInt(value)
            ? TOO_BIG
            : JSON.stringify(value),
      nonstandard: known.includes(key),
      inexact: typeof value === 'object' && hasUnsafe(value),
    }));
}

export function actionView(tool: string, raw: string): ActionView {
  const args = parse(raw);
  if (!args) return { kind: 'raw', tool, text: raw };
  switch (tool) {
    case 'bash': {
      const command = text(args.command);
      const timeout = int(args.timeout, 1, 600);
      const background = bool(args.run_in_background);
      const used: string[] = [];
      if (command !== null) used.push('command');
      if (timeout !== null) used.push('timeout');
      if (background !== null) used.push('run_in_background');
      return {
        kind: 'bash',
        command,
        background,
        timeout,
        timeoutListed: 'timeout' in args && timeout === null,
        extra: rest('bash', args, used),
      };
    }
    case 'edit': {
      const path = text(args.file_path);
      const before = text(args.old_string);
      const after = text(args.new_string);
      const replaceAll = bool(args.replace_all);
      const used: string[] = [];
      if (path !== null) used.push('file_path');
      if (before !== null) used.push('old_string');
      if (after !== null) used.push('new_string');
      if (replaceAll !== null) used.push('replace_all');
      return {
        kind: 'edit',
        path,
        before,
        after,
        replaceAll,
        extra: rest('edit', args, used),
      };
    }
    case 'write': {
      const path = text(args.file_path);
      const content = text(args.content);
      const used: string[] = [];
      if (path !== null) used.push('file_path');
      if (content !== null) used.push('content');
      return {
        kind: 'write',
        path,
        content,
        extra: rest('write', args, used),
      };
    }
    case 'send_message': {
      const body = text(args.text);
      return {
        kind: 'message',
        text: body,
        extra: rest('send_message', args, body === null ? [] : ['text']),
      };
    }
    case 'delegate': {
      const action =
        !('action' in args) || args.action === 'start'
          ? 'start'
          : args.action === 'cancel'
            ? 'cancel'
            : null;
      const used: string[] = [];
      const pick = (key: string): string | null => {
        const value = text(args[key]);
        if (value !== null) used.push(key);
        return value;
      };
      if (args.action === 'start' || args.action === 'cancel')
        used.push('action');
      return {
        kind: 'delegate',
        action,
        agent: pick('agent'),
        task: pick('task'),
        cwd: pick('cwd'),
        continueSession: pick('continue_session'),
        sessionId: pick('session_id'),
        extra: rest('delegate', args, used),
      };
    }
    case 'timer':
    case 'schedule': {
      const given = args.action;
      const action =
        tool === 'timer'
          ? given === 'once' ||
            given === 'recurring' ||
            given === 'list' ||
            given === 'cancel'
            ? given
            : null
          : given === 'followup' ||
              given === 'schedule' ||
              given === 'list' ||
              given === 'cancel'
            ? given
            : null;
      const used: string[] = [];
      if (action !== null) used.push('action');
      const pick = (key: string): string | null => {
        const value = text(args[key]);
        if (value !== null) used.push(key);
        return value;
      };
      const name = pick('name');
      const at = pick('at');
      const cron = pick('cron');
      const timezone = pick('timezone');
      const prompt = pick('prompt');
      const timerId = int(args.timer_id, 1, Number.MAX_SAFE_INTEGER);
      if (timerId !== null) used.push('timer_id');
      return {
        kind: 'timer',
        action,
        name,
        at,
        cron,
        timezone,
        prompt,
        timerId,
        extra: rest(tool, args, used),
      };
    }
  }
  return {
    kind: 'generic',
    tool,
    pretty: JSON.stringify(
      args,
      function (this: unknown, _key, value: unknown) {
        return this === args && unsafeInt(value) ? TOO_BIG : value;
      },
      2,
    ),
    inexact: Object.values(args).some(
      (value) => typeof value === 'object' && hasUnsafe(value),
    ),
  };
}

/** 一句话说明这张单要做什么，用在列表标题和对话里的卡片上。 */
export function headline(view: ActionView): string {
  switch (view.kind) {
    case 'bash':
      return view.background
        ? '运行一条命令（批准后会等它跑完）'
        : '运行一条命令';
    case 'edit':
      return view.path === null
        ? '修改文件'
        : `修改文件 ${baseName(view.path)}`;
    case 'write':
      return view.path === null
        ? '写入文件'
        : `写入文件 ${baseName(view.path)}`;
    case 'message':
      return '给你发一条消息';
    case 'delegate':
      if (view.action === 'cancel') return '取消一个委派的任务';
      return view.agent ? `委派任务给 ${view.agent}` : '委派一个任务';
    case 'timer':
      switch (view.action) {
        case 'once':
          return '设一个一次性提醒';
        case 'recurring':
          return view.name
            ? `设一个周期日程「${view.name}」`
            : '设一个周期日程';
        case 'followup':
          return '设一个跟进提醒';
        case 'schedule':
          return view.name ? `设一个日程「${view.name}」` : '设一个日程';
        case 'cancel':
          return view.timerId === null
            ? '取消定时器'
            : `取消定时器 #${view.timerId}`;
        case 'list':
          return '列出定时器';
        case null:
          return '操作定时器';
      }
      break;
    case 'generic':
    case 'raw':
      return `调用 ${view.tool}`;
  }
  return '';
}

function baseName(path: string): string {
  return path.split('/').filter(Boolean).pop() ?? path;
}

/** 工具的中文名，用在列表里的小标签上；不认识的原样显示。 */
export function toolLabel(tool: string): string {
  const names: Record<string, string> = {
    bash: '命令',
    edit: '改文件',
    write: '写文件',
    send_message: '发消息',
    delegate: '委派',
    timer: '定时器',
    schedule: '定时器',
  };
  return names[tool] ?? tool;
}
