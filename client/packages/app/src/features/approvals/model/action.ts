/**
 * 一张审批要做的事：按工具把存下的参数 JSON（`arguments`，原样）解析成界面要显示的样子。
 * `summary` 只有前 200 字符，这里一律以 `arguments` 为准。
 */
export type ActionView =
  | {
      kind: 'bash';
      command: string;
      background: boolean;
      timeout: number | null;
    }
  | {
      kind: 'edit';
      path: string;
      before: string;
      after: string;
      replaceAll: boolean;
    }
  | { kind: 'write'; path: string; content: string }
  | { kind: 'message'; text: string }
  | {
      kind: 'delegate';
      action: 'start' | 'cancel';
      agent: string | null;
      task: string | null;
      sessionId: string | null;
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

function number(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

export function actionView(tool: string, raw: string): ActionView {
  const args = parse(raw);
  if (!args) return { kind: 'raw', tool, text: raw };
  switch (tool) {
    case 'bash': {
      const command = text(args.command);
      if (command === null) break;
      return {
        kind: 'bash',
        command,
        background: args.run_in_background === true,
        timeout: number(args.timeout),
      };
    }
    case 'edit': {
      const path = text(args.file_path);
      const before = text(args.old_string);
      const after = text(args.new_string);
      if (path === null || before === null || after === null) break;
      return {
        kind: 'edit',
        path,
        before,
        after,
        replaceAll: args.replace_all === true,
      };
    }
    case 'write': {
      const path = text(args.file_path);
      const content = text(args.content);
      if (path === null || content === null) break;
      return { kind: 'write', path, content };
    }
    case 'send_message': {
      const body = text(args.text);
      if (body === null) break;
      return { kind: 'message', text: body };
    }
    case 'delegate':
      return {
        kind: 'delegate',
        action: args.action === 'cancel' ? 'cancel' : 'start',
        agent: text(args.agent),
        task: text(args.task),
        sessionId: text(args.session_id),
      };
    case 'schedule': {
      const action = text(args.action);
      if (
        action !== 'followup' &&
        action !== 'schedule' &&
        action !== 'list' &&
        action !== 'cancel'
      )
        break;
      return {
        kind: 'timer',
        action,
        name: text(args.name),
        at: text(args.at),
        cron: text(args.cron),
        timezone: text(args.timezone),
        prompt: text(args.prompt),
        timerId: number(args.timer_id),
      };
    }
  }
  return { kind: 'generic', tool, pretty: JSON.stringify(args, null, 2) };
}

/** 一句话说明这张单要做什么，用在列表标题和对话里的卡片上。 */
export function headline(view: ActionView): string {
  switch (view.kind) {
    case 'bash':
      return view.background ? '在后台运行一条命令' : '运行一条命令';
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
