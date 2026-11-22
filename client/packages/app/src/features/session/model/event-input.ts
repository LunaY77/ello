/**
 * 交付给模型的一条输入（契约 §3.3）：文字开头一行事件头 `<event kind="…" …>`，结尾一行 `</event>`，
 * 中间是正文。App 靠事件头区分“主人说的话”和别的事件，显示时去掉事件头。
 */
export interface EventInput {
  /** `owner.message`、`timer.due`、`delegation.done`……；没有事件头时为 null。 */
  kind: string | null;
  /** 事件头上的全部属性（`channel`、`time`、`reply`……）。 */
  attrs: Record<string, string>;
  /** 去掉事件头与附加行之后的正文。 */
  body: string;
  /** `[file] <路径> (<文件名>, <字节数> bytes)` 行。 */
  files: { path: string; name: string; bytes: number | null }[];
  /** `[earlier message from you, sent <时间>] <原文>`：主人回复时带进来的 Ello 之前发的消息。 */
  carried: { sentAt: string; text: string }[];
  /** `timer.due` 的 `[schedule] <name>`。 */
  schedule: string | null;
  /** `timer.due` 的 `[sent before, <时间>] <原文>`。 */
  sentBefore: { sentAt: string; text: string }[];
  /** `delegation.done` 的 `[delegation <call_id> <agent> <status>]`。 */
  delegation: { callId: string; agent: string; status: string } | null;
  /** `approval.answered` 的 `[approval <call_id> <status>]`。 */
  approval: { callId: string; status: string } | null;
}

const OPEN = /^<event((?:\s+[\w.-]+="[^"]*")*)\s*>\s*$/;
const ATTR = /([\w.-]+)="([^"]*)"/g;
const FILE = /^\[file\] (.+?) \((.+), (\d+) bytes\)$/;
const CARRIED = /^\[earlier message from you, sent ([^\]]+)\] ?(.*)$/;
const SCHEDULE = /^\[schedule\] (.+)$/;
const SENT_BEFORE = /^\[sent before, ([^\]]+)\] ?(.*)$/;
const DELEGATION = /^\[delegation (\S+) (\S+) (\S+)\]$/;
const APPROVAL = /^\[approval (\S+) (\S+)\]$/;

/** 解析一条输入的文字；没有事件头时整段都是正文。 */
export function parseEventInput(text: string): EventInput {
  const result: EventInput = {
    kind: null,
    attrs: {},
    body: text,
    files: [],
    carried: [],
    schedule: null,
    sentBefore: [],
    delegation: null,
    approval: null,
  };
  const lines = text.split('\n');
  const open = OPEN.exec(lines[0] ?? '');
  if (!open) return result;
  for (const match of (open[1] ?? '').matchAll(ATTR))
    result.attrs[match[1]!] = match[2]!;
  result.kind = result.attrs.kind ?? null;
  let end = lines.length;
  while (end > 1 && lines[end - 1]!.trim() === '') end--;
  const closed = lines[end - 1]?.trim() === '</event>';
  const inner = lines.slice(1, closed ? end - 1 : end);
  const body: string[] = [];
  for (const line of inner) {
    if (!parseExtra(line, result)) body.push(line);
  }
  result.body = body.join('\n').replace(/^\n+|\n+$/g, '');
  return result;
}

/** 认得的附加行写进 result 并返回 true；正文行返回 false。 */
function parseExtra(line: string, result: EventInput): boolean {
  let match = FILE.exec(line);
  if (match) {
    result.files.push({
      path: match[1]!,
      name: match[2]!,
      bytes: Number(match[3]),
    });
    return true;
  }
  match = CARRIED.exec(line);
  if (match) {
    result.carried.push({ sentAt: match[1]!, text: match[2]! });
    return true;
  }
  if (result.kind === 'timer.due') {
    match = SCHEDULE.exec(line);
    if (match) {
      result.schedule = match[1]!;
      return true;
    }
    match = SENT_BEFORE.exec(line);
    if (match) {
      result.sentBefore.push({ sentAt: match[1]!, text: match[2]! });
      return true;
    }
  }
  if (result.kind === 'delegation.done' && !result.delegation) {
    match = DELEGATION.exec(line);
    if (match) {
      result.delegation = {
        callId: match[1]!,
        agent: match[2]!,
        status: match[3]!,
      };
      return true;
    }
  }
  if (result.kind === 'approval.answered' && !result.approval) {
    match = APPROVAL.exec(line);
    if (match) {
      result.approval = { callId: match[1]!, status: match[2]! };
      return true;
    }
  }
  return false;
}

/** 事件种类的中文名；不认识的种类原样显示。 */
export function eventLabel(input: EventInput): string {
  switch (input.kind) {
    case 'owner.message':
      return '主人的消息';
    case 'timer.due':
      return input.schedule ? `日程「${input.schedule}」` : '跟进到期';
    case 'delegation.task':
      return '委派的任务';
    case 'delegation.done': {
      const status = input.delegation?.status;
      const agent = input.delegation?.agent;
      const verb =
        status === 'completed'
          ? '完成'
          : status === 'failed'
            ? '失败'
            : status === 'cancelled'
              ? '已取消'
              : '结束';
      return `委派${verb}${agent ? ` · ${agent}` : ''}`;
    }
    case 'approval.answered':
      return `审批${approvalText(input.approval?.status)}`;
    default:
      return input.kind ?? '输入';
  }
}

function approvalText(status: string | undefined): string {
  if (status === 'allowed' || status === 'approved' || status === 'executed')
    return '已批准';
  if (status === 'denied' || status === 'rejected') return '已拒绝';
  if (status === 'uncertain') return '结果未知';
  return status ? ` · ${status}` : '';
}

/** 渠道的中文名。 */
export function channelLabel(channel: string | undefined): string | null {
  if (channel === 'feishu') return '飞书';
  if (channel === 'app') return 'App';
  return null;
}
