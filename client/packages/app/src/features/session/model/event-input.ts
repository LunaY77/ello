import type { EventOrigin } from '@/lib/api';
import { localDateTime } from '@/utils/format';

/**
 * 交付给模型的一条输入（契约 §3.3）。HTTP API 在记录的 `meta.event` 里给出来源事件的种类和 payload，
 * 显示用的字段从那里取（`fromEvent`）；没有这个字段时（外部 Harness 的记录等）才解析文字：
 * 开头一行事件头 `<event kind="…" …>`，结尾一行 `</event>`，中间是正文（`parseEventInput`）。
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
  /** `[earlier message from you, sent <时间>] <原文>`：你回复时带进来的 Ello 之前发的消息。 */
  carried: { sentAt: string; text: string }[];
  /** `timer.due` 的 `[schedule] <name>`。 */
  schedule: string | null;
  /** `timer.due` 的 `[sent before, <时间>] <原文>`。 */
  sentBefore: { sentAt: string; text: string }[];
  /**
   * `delegation.done` 的 `[delegation <call_id> <agent> <status>]`；子会话 ID 只在 payload 里，
   * 只有文字时为 null。
   */
  delegation: {
    callId: string;
    agent: string;
    status: string;
    childSessionId: string | null;
  } | null;
  /** `delegation.task` 是不是续接（同一个子会话再交代一件事）。 */
  continuation: boolean;
  /** `delegation.task` 的 Incoming 发起方信息（用于 R5.5 Incoming 流式行与点击跳转原对话）。 */
  incomingDelegation?: {
    originBotHandle: string | null;
    originSessionId: string | null;
    subject: string | null;
  } | null;
  /** `approval.answered` 的 `[approval <call_id> <status>]`。 */
  approval: {
    callId: string;
    status: string;
    /** 审批编号（和飞书里看到的一样）；只有 payload 里才有，解析文字时为 null。 */
    id: number | null;
    /** `allowed` 或 `denied`；同上。 */
    decision: string | null;
  } | null;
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
    continuation: false,
    approval: null,
  };
  const lines = text.split('\n');
  const open = OPEN.exec(lines[0] ?? '');
  if (!open) return result;
  for (const match of (open[1] ?? '').matchAll(ATTR)) {
    const key = match[1];
    const value = match[2];
    if (key !== undefined && value !== undefined) result.attrs[key] = value;
  }
  result.kind = result.attrs.kind ?? null;
  let end = lines.length;
  while (end > 1 && lines[end - 1]?.trim() === '') end--;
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
  if (match?.[1] !== undefined && match[2] !== undefined) {
    result.files.push({
      path: match[1],
      name: match[2],
      bytes: Number(match[3]),
    });
    return true;
  }
  match = CARRIED.exec(line);
  if (match?.[1] !== undefined && match[2] !== undefined) {
    result.carried.push({ sentAt: match[1], text: match[2] });
    return true;
  }
  if (result.kind === 'timer.due') {
    match = SCHEDULE.exec(line);
    if (match?.[1] !== undefined) {
      result.schedule = match[1];
      return true;
    }
    match = SENT_BEFORE.exec(line);
    if (match?.[1] !== undefined && match[2] !== undefined) {
      result.sentBefore.push({ sentAt: match[1], text: match[2] });
      return true;
    }
  }
  if (result.kind === 'delegation.done' && !result.delegation) {
    match = DELEGATION.exec(line);
    if (
      match?.[1] !== undefined &&
      match[2] !== undefined &&
      match[3] !== undefined
    ) {
      result.delegation = {
        callId: match[1],
        agent: match[2],
        status: match[3],
        childSessionId: null,
      };
      return true;
    }
  }
  if (result.kind === 'approval.answered' && !result.approval) {
    match = APPROVAL.exec(line);
    if (match?.[1] !== undefined && match[2] !== undefined) {
      result.approval = {
        callId: match[1],
        status: match[2],
        id: null,
        decision: null,
      };
      return true;
    }
  }
  return false;
}

/**
 * 一条交付的输入要显示的样子：有 `meta.event` 时按它的种类和 payload，否则解析文字。
 * `approval.answered` 的执行结果不在 payload 里（契约 §3.2），正文仍取自文字。
 */
export function eventInput(text: string, origin?: EventOrigin): EventInput {
  const parsed = parseEventInput(text);
  return origin ? fromEvent(origin, parsed) : parsed;
}

function fromEvent(origin: EventOrigin, parsed: EventInput): EventInput {
  const payload = origin.payload;
  const channel = str(payload.channel) ?? origin.source;
  const result: EventInput = {
    kind: origin.kind,
    attrs: { channel },
    body: parsed.body,
    files: [],
    carried: [],
    schedule: null,
    sentBefore: [],
    delegation: null,
    continuation: false,
    approval: null,
  };
  switch (origin.kind) {
    case 'owner.message':
      result.body = str(payload.text) ?? '';
      result.files = list(payload.files).map((file) => {
        const path = str(file.path) ?? '';
        return {
          path,
          name: str(file.name) ?? path.split('/').pop() ?? path,
          bytes: typeof file.size === 'number' ? file.size : null,
        };
      });
      result.carried = sent(payload.carried);
      break;
    case 'timer.due':
      result.body = str(payload.prompt) ?? '';
      if (payload.timer_kind === 'schedule')
        result.schedule = str(payload.name) ?? null;
      result.sentBefore = sent(payload.previous);
      break;
    case 'delegation.task':
      result.body = str(payload.task) ?? '';
      result.continuation = payload.continuation === true;
      result.incomingDelegation = {
        originBotHandle:
          str(payload.origin_bot_handle) ??
          str(payload.from_bot) ??
          str(payload.from) ??
          str(payload.sender) ??
          null,
        originSessionId:
          str(payload.origin_session_id) ??
          str(payload.parent_session_id) ??
          null,
        subject: str(payload.subject) ?? null,
      };
      break;
    case 'delegation.done':
      result.delegation = {
        callId: str(payload.call_id) ?? '',
        agent: str(payload.agent) ?? '',
        status: str(payload.status) ?? '',
        childSessionId: str(payload.child_session_id) ?? null,
      };
      result.body = str(payload.final_text) ?? str(payload.error) ?? '';
      break;
    case 'approval.answered':
      result.approval = {
        callId: str(payload.call_id) ?? '',
        status:
          str(payload.status) ??
          parsed.approval?.status ??
          str(payload.decision) ??
          '',
        id:
          typeof payload.approval_id === 'number' ? payload.approval_id : null,
        decision: str(payload.decision) ?? null,
      };
      break;
  }
  return result;
}

function str(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined;
}

function list(value: unknown): Record<string, unknown>[] {
  return Array.isArray(value)
    ? value.filter(
        (entry): entry is Record<string, unknown> =>
          typeof entry === 'object' && entry !== null,
      )
    : [];
}

/** `carried` 与 `previous`：Ello 之前发出的消息，时间换成本机时区。 */
function sent(value: unknown): { sentAt: string; text: string }[] {
  return list(value).map((entry) => ({
    sentAt: localDateTime(str(entry.sent_at) ?? ''),
    text: str(entry.text) ?? '',
  }));
}

/** 事件种类的中文名；未知的种类原样显示。 */
export function eventLabel(input: EventInput): string {
  switch (input.kind) {
    case 'owner.message':
      return '你的消息';
    case 'timer.due':
      return input.schedule ? `周期日程「${input.schedule}」` : '单次提醒到期';
    case 'delegation.task':
      return input.continuation ? 'Ello 追加指令的任务' : 'Ello 分派的任务';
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
      return `分派${verb}${agent ? ` · ${agent}` : ''}`;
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
  if (status === 'failed') return '执行失败';
  if (status === 'uncertain') return '结果未知';
  return status ? ` · ${status}` : '';
}

/** 回执的一句话：你同意了或拒绝了哪一张，终态是“执行失败”或“不确定”时一并说明。 */
export function receiptText(input: EventInput): string {
  const approval = input.approval;
  const number = approval?.id !== null && approval ? `#${approval.id}` : '';
  const denied =
    approval?.status === 'denied' || approval?.decision === 'denied';
  if (denied) return `你拒绝了 ${number}`.trim();
  const base = `你同意了 ${number}`.trim();
  if (approval?.status === 'failed') return `${base}，但执行失败`;
  return approval?.status === 'uncertain'
    ? `${base}，但执行时服务重启，结果不确定`
    : base;
}

/** 渠道的中文名。 */
export function channelLabel(channel: string | undefined): string | null {
  if (channel === 'feishu') return '飞书';
  if (channel === 'app') return 'App';
  return null;
}
