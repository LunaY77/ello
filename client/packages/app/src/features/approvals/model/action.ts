/**
 * 一张审批要做的事：按工具把存下的参数 JSON（`arguments`，原样）解析成界面要显示的样子。
 * `summary` 只有前 200 字符，这里一律以 `arguments` 为准。
 */
/** 没有被专门渲染的参数：键和值（值是 JSON 文本，字符串原样），在卡片底部“其他参数”里列出。 */
export interface ExtraArg {
  key: string;
  value: string;
}

/** `bash` 不写 `timeout` 时外壳用的默认超时（秒）。 */
export const BASH_DEFAULT_TIMEOUT = 120;

export type ActionView =
  | {
      kind: 'bash';
      command: string;
      /** 参数里要求后台运行。外壳批准后仍按前台执行，所以界面据此说明，不说“后台运行”。 */
      background: boolean;
      /** 外壳实际会用的超时（秒）；没写时为 null，界面显示默认值。 */
      timeout: number | null;
      /** 写了 `timeout` 但外壳认不出（会被拒绝）：不显示默认值，参数列在“其他参数”里。 */
      timeoutListed: boolean;
      extra: ExtraArg[];
    }
  | {
      kind: 'edit';
      path: string;
      before: string;
      after: string;
      replaceAll: boolean;
      extra: ExtraArg[];
    }
  | { kind: 'write'; path: string; content: string; extra: ExtraArg[] }
  | { kind: 'message'; text: string; extra: ExtraArg[] }
  | {
      kind: 'delegate';
      action: 'start' | 'cancel';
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
      action: 'followup' | 'schedule' | 'list' | 'cancel';
      name: string | null;
      at: string | null;
      cron: string | null;
      timezone: string | null;
      prompt: string | null;
      timerId: number | null;
      extra: ExtraArg[];
    }
  | { kind: 'generic'; tool: string; pretty: string }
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
 * 外壳的参数模型（pydantic 宽松模式）对整数字段接受的写法：整数，或只含数字的字符串；
 * 返回外壳实际会用的值，范围之外或认不出的写法返回 null（外壳会拒绝，卡片就把它原样列在“其他参数”里）。
 */
function lenientInt(value: unknown, min: number, max: number): number | null {
  const n =
    typeof value === 'number'
      ? value
      : typeof value === 'string' && /^\s*[+-]?\d+\s*$/.test(value)
        ? Number(value)
        : NaN;
  return Number.isSafeInteger(n) && n >= min && n <= max ? n : null;
}

const TRUE_WORDS = ['1', 'true', 't', 'yes', 'y', 'on'];
const FALSE_WORDS = ['0', 'false', 'f', 'no', 'n', 'off'];

/** 宽松模式的布尔字段：布尔、0 与 1、true/false/yes/no/on/off 等字符串；认不出的返回 null。 */
function lenientBool(value: unknown): boolean | null {
  if (typeof value === 'boolean') return value;
  if (value === 1) return true;
  if (value === 0) return false;
  if (typeof value === 'string') {
    const word = value.trim().toLowerCase();
    if (TRUE_WORDS.includes(word)) return true;
    if (FALSE_WORDS.includes(word)) return false;
  }
  return null;
}

/** `schedule` 的参数模型是严格模式：`timer_id` 只接受正整数。 */
function lenientIntStrict(value: unknown): number | null {
  return typeof value === 'number'
    ? lenientInt(value, 1, Number.MAX_SAFE_INTEGER)
    : null;
}

/**
 * 参数里没有被专门渲染的字段：原样列出，不悄悄略去。
 * `used` 只含渲染器真正读懂并显示了的键；类型不对的已知字段也算“其他”。
 */
function rest(args: Args, used: readonly string[]): ExtraArg[] {
  return Object.entries(args)
    .filter(([key]) => !used.includes(key))
    .map(([key, value]) => ({
      key,
      value: typeof value === 'string' ? value : JSON.stringify(value),
    }));
}

export function actionView(tool: string, raw: string): ActionView {
  const args = parse(raw);
  if (!args) return { kind: 'raw', tool, text: raw };
  switch (tool) {
    case 'bash': {
      const command = text(args.command);
      if (command === null) break;
      const timeout = lenientInt(args.timeout, 1, 600);
      const background = lenientBool(args.run_in_background);
      const used = ['command'];
      if (timeout !== null) used.push('timeout');
      if (background !== null) used.push('run_in_background');
      return {
        kind: 'bash',
        command,
        background: background === true,
        timeout,
        timeoutListed: 'timeout' in args && timeout === null,
        extra: rest(args, used),
      };
    }
    case 'edit': {
      const path = text(args.file_path);
      const before = text(args.old_string);
      const after = text(args.new_string);
      if (path === null || before === null || after === null) break;
      const replaceAll = lenientBool(args.replace_all);
      const used = ['file_path', 'old_string', 'new_string'];
      if (replaceAll !== null) used.push('replace_all');
      return {
        kind: 'edit',
        path,
        before,
        after,
        replaceAll: replaceAll === true,
        extra: rest(args, used),
      };
    }
    case 'write': {
      const path = text(args.file_path);
      const content = text(args.content);
      if (path === null || content === null) break;
      return {
        kind: 'write',
        path,
        content,
        extra: rest(args, ['file_path', 'content']),
      };
    }
    case 'send_message': {
      const body = text(args.text);
      if (body === null) break;
      return { kind: 'message', text: body, extra: rest(args, ['text']) };
    }
    case 'delegate': {
      const action = args.action === 'cancel' ? 'cancel' : 'start';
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
        extra: rest(args, used),
      };
    }
    case 'schedule': {
      const action = text(args.action);
      if (
        action !== 'followup' &&
        action !== 'schedule' &&
        action !== 'list' &&
        action !== 'cancel'
      )
        break;
      const used = ['action'];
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
      const timerId = lenientIntStrict(args.timer_id);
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
        extra: rest(args, used),
      };
    }
  }
  return { kind: 'generic', tool, pretty: JSON.stringify(args, null, 2) };
}

/** 一句话说明这张单要做什么，用在列表标题和对话里的卡片上。 */
export function headline(view: ActionView): string {
  switch (view.kind) {
    case 'bash':
      return view.background
        ? '运行一条命令（批准后会等它跑完）'
        : '运行一条命令';
    case 'edit':
      return `修改文件 ${baseName(view.path)}`;
    case 'write':
      return `写入文件 ${baseName(view.path)}`;
    case 'message':
      return '给你发一条消息';
    case 'delegate':
      if (view.action === 'cancel') return '取消一个委派的任务';
      return view.agent ? `委派任务给 ${view.agent}` : '委派一个任务';
    case 'timer':
      switch (view.action) {
        case 'followup':
          return '设一个跟进提醒';
        case 'schedule':
          return view.name ? `设一个日程「${view.name}」` : '设一个日程';
        case 'cancel':
          return view.timerId === null
            ? '取消一个定时器'
            : `取消定时器 #${view.timerId}`;
        case 'list':
          return '查看定时器';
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
    schedule: '定时器',
  };
  return names[tool] ?? tool;
}
