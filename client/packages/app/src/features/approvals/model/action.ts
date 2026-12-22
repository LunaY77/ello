import {
  BASH_DEFAULT_TIMEOUT,
  type ActionView,
  type ExtraArg,
} from './action-types';

import { pickText, translate, type Locale, type MessageKey } from '@/lib/i18n';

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
function rest(
  tool: string,
  args: Args,
  used: readonly string[],
  tooBigText: string,
): ExtraArg[] {
  const known = KNOWN_KEYS[tool] ?? [];
  return Object.entries(args)
    .filter(([key]) => !used.includes(key))
    .map(([key, value]) => ({
      key,
      value:
        typeof value === 'string'
          ? value
          : unsafeInt(value)
            ? tooBigText
            : JSON.stringify(value),
      nonstandard: known.includes(key),
      inexact: typeof value === 'object' && hasUnsafe(value),
    }));
}

export function actionView(
  tool: string,
  raw: string,
  locale: Locale = 'zh-CN',
): ActionView {
  const args = parse(raw);
  if (!args) return { kind: 'raw', tool, text: raw };
  const tooBigText = translate(locale, 'approval.tooBigInt');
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
        extra: rest(normalizedTool, args, used, tooBigText),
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
        extra: rest(normalizedTool, args, used, tooBigText),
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
        extra: rest(normalizedTool, args, used, tooBigText),
      };
    }
    case 'send_message': {
      const body = text(args.text);
      return {
        kind: 'message',
        text: body,
        extra: rest(
          normalizedTool,
          args,
          body === null ? [] : ['text'],
          tooBigText,
        ),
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
        extra: rest(normalizedTool, args, used, tooBigText),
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
        extra: rest(normalizedTool, args, used, tooBigText),
      };
    }
  }
  return {
    kind: 'generic',
    tool,
    pretty: JSON.stringify(
      args,
      function (this: unknown, _key, value: unknown) {
        return this === args && unsafeInt(value) ? tooBigText : value;
      },
      2,
    ),
    inexact: Object.values(args).some(
      (value) => typeof value === 'object' && hasUnsafe(value),
    ),
  };
}

/** 一句话说明这张单要做什么，用在列表标题和对话里的卡片上（支持中英双语）。 */
export function headline(view: ActionView, locale: Locale = 'zh-CN'): string {
  switch (view.kind) {
    case 'bash':
      return view.background
        ? pickText(locale, {
            zh: '运行一条命令（批准后会等它跑完）',
            en: 'Run a command (will wait for completion after approval)',
          })
        : pickText(locale, {
            zh: '运行一条命令',
            en: 'Run a command',
          });
    case 'edit':
      return view.path === null
        ? pickText(locale, { zh: '修改文件', en: 'Edit file' })
        : pickText(locale, {
            zh: `修改文件 ${baseName(view.path)}`,
            en: `Edit ${baseName(view.path)}`,
          });
    case 'write':
      return view.path === null
        ? pickText(locale, { zh: '写入文件', en: 'Write file' })
        : pickText(locale, {
            zh: `写入文件 ${baseName(view.path)}`,
            en: `Write ${baseName(view.path)}`,
          });
    case 'message':
      return pickText(locale, {
        zh: '给你发一条消息',
        en: 'Send you a message',
      });
    case 'delegate':
      if (view.action === 'cancel') {
        return pickText(locale, {
          zh: '取消一个分派的任务',
          en: 'Cancel a delegated task',
        });
      }
      return view.agent
        ? pickText(locale, {
            zh: `分派任务给 ${view.agent}`,
            en: `Delegate task to ${view.agent}`,
          })
        : pickText(locale, {
            zh: '分派一个任务',
            en: 'Delegate a task',
          });
    case 'timer':
      switch (view.action) {
        case 'once':
          return pickText(locale, {
            zh: '设一个一次性提醒',
            en: 'Set a one-time reminder',
          });
        case 'recurring':
          return view.name
            ? pickText(locale, {
                zh: `设一个周期日程「${view.name}」`,
                en: `Set recurring schedule "${view.name}"`,
              })
            : pickText(locale, {
                zh: '设一个周期日程',
                en: 'Set a recurring schedule',
              });
        case 'followup':
          return pickText(locale, {
            zh: '设一个单次提醒',
            en: 'Set a one-time reminder',
          });
        case 'schedule':
          return view.name
            ? pickText(locale, {
                zh: `设一个周期日程「${view.name}」`,
                en: `Set recurring schedule "${view.name}"`,
              })
            : pickText(locale, {
                zh: '设一个周期日程',
                en: 'Set a recurring schedule',
              });
        case 'cancel':
          return view.timerId === null
            ? pickText(locale, { zh: '取消定时器', en: 'Cancel timer' })
            : pickText(locale, {
                zh: `取消定时器 #${view.timerId}`,
                en: `Cancel timer #${view.timerId}`,
              });
        case 'list':
          return pickText(locale, { zh: '列出定时器', en: 'List timers' });
        case null:
          return pickText(locale, { zh: '操作定时器', en: 'Manage timer' });
      }
      break;
    case 'generic':
    case 'raw':
      return pickText(locale, {
        zh: `调用 ${view.tool}`,
        en: `Call ${view.tool}`,
      });
  }
  return '';
}

function baseName(path: string): string {
  return path.split('/').filter(Boolean).pop() ?? path;
}

const TOOL_LABEL_KEYS: Record<string, MessageKey> = {
  bash: 'approval.toolBash',
  edit: 'approval.toolEdit',
  write: 'approval.toolWrite',
  send_message: 'approval.toolMessage',
  delegate: 'approval.toolDelegate',
  timer: 'approval.toolTimer',
  schedule: 'approval.toolTimer',
};

/** 工具的本地化名称，用在列表小标签上；未知的原样显示。 */
export function toolLabel(tool: string, locale: Locale = 'zh-CN'): string {
  const key = TOOL_LABEL_KEYS[tool.toLowerCase()];
  return key ? translate(locale, key) : tool;
}
