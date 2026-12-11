import {
  BASH_DEFAULT_TIMEOUT,
  type ActionView,
  type ExtraArg,
} from './action-types';

export { BASH_DEFAULT_TIMEOUT, type ActionView, type ExtraArg };

type Args = Record<string, unknown>;

function parse(raw: string): Args | null {
  try {
    const value: unknown = JSON.parse(raw);
    if (typeof value !== 'object' || value === null || Array.isArray(value))
      return null;
    return Object.fromEntries(Object.entries(value));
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
 * 其它写法（字符串数字、`"true"`、`1.5`、`null`……）服务可能按自己的规则理解，也可能拒绝，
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
  const normalizedTool = tool.toLowerCase();
  switch (normalizedTool) {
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
        extra: rest(normalizedTool, args, used),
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
        extra: rest(normalizedTool, args, used),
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
        extra: rest(normalizedTool, args, used),
      };
    }
    case 'send_message': {
      const body = text(args.text);
      return {
        kind: 'message',
        text: body,
        extra: rest(normalizedTool, args, body === null ? [] : ['text']),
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
        extra: rest(normalizedTool, args, used),
      };
    }
    case 'timer':
    case 'schedule': {
      const given = args.action;
      const action =
        normalizedTool === 'timer'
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
        extra: rest(normalizedTool, args, used),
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
      if (view.action === 'cancel') return '取消一个分派的任务';
      return view.agent ? `分派任务给 ${view.agent}` : '分派一个任务';
    case 'timer':
      switch (view.action) {
        case 'once':
          return '设一个一次性提醒';
        case 'recurring':
          return view.name
            ? `设一个周期日程「${view.name}」`
            : '设一个周期日程';
        case 'followup':
          return '设一个单次提醒';
        case 'schedule':
          return view.name
            ? `设一个周期日程「${view.name}」`
            : '设一个周期日程';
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

/** 工具的中文名，用在列表里的小标签上；未知的原样显示。 */
export function toolLabel(tool: string): string {
  const names: Record<string, string> = {
    bash: '命令',
    edit: '修改文件',
    write: '写入文件',
    send_message: '发消息',
    delegate: '分派',
    timer: '定时器',
    schedule: '定时器',
  };
  return names[tool.toLowerCase()] ?? tool;
}
