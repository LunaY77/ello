import type { EventOrigin } from '@/lib/api';
import { pickText, type Locale } from '@/lib/i18n';
import { channelName, localDateTime } from '@/utils/format';

export interface IncomingMailBatchItem {
  eventType: string;
  fromBotId: string | null;
  originBotHandle: string;
  originSessionId: string | null;
  subject: string | null;
  summary: string;
  body: string;
  dispatchId: string | null;
}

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
    eventType?: string | null;
    fromBotId?: string | null;
    originBotHandle: string | null;
    originSessionId: string | null;
    toBotId?: string | null;
    toBotName?: string | null;
    subject: string | null;
    summary?: string | null;
    taskId?: string | null;
    dispatchId?: string | null;
    workItemId?: string | null;
    /** `[mail:batch count=N]` 解包后的多封合并邮件明细（用于逐条展示真实发件 Bot 与源会话跳转）。 */
    batchItems?: readonly IncomingMailBatchItem[];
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
const SWARM_HEADER_RE = /^\[swarm:([a-z0-9_-]+)\]\s*(.*)$/i;
const MAIL_BATCH_HEADER_RE = /^\[mail:batch(?:\s+count=(\d+))?[^\]]*\]\s*$/i;
const MAIL_BATCH_SPLIT_RE = /\n---\n(?=\s*\[mail:[a-z0-9_-]+\])/i;
const MAIL_HEADER_RE = /^\[mail:([a-z0-9_-]+)\]\s*(.*)$/i;
const BOT_ID_RE = /^bot_[a-z0-9]+$/i;
const MACHINE_TAIL_RE =
  /(?:^|\n)\s*(?:Complete with:\s*ello swarm complete\b.*|Reply using:\s*ello mail reply\b.*)\s*$/i;
const SETTLED_HEADER_RE =
  /^Swarm task '([^']+)' \(task_id=[^,]+, dispatch_id=[^)]+\) settled with status=(\S+)\.?\s*/;

const SPEC_TEXT_KEYS = [
  'summary',
  'instruction',
  'instructions',
  'description',
  'prompt',
  'task',
  'objective',
  'goal',
  'body',
  'message',
  'output',
  'text',
  'details',
  'notes',
] as const;

const SPEC_META_KEYS = new Set([
  'work_item_id',
  'item_id',
  'parent_item_id',
  'task_id',
  'dispatch_id',
  'swarm_id',
  'from_session_id',
  'origin_session_id',
  'parent_session_id',
  'from_bot_id',
]);

/** `[mail:*]` 负载 JSON 解包时提取主正文的键优先级。 */
const MAIL_PRIMARY_KEYS = [
  'body',
  'question',
  'answer',
  'summary',
  'result',
  'message',
  'text',
  'content',
  'task',
  'instruction',
  'instructions',
  'description',
  'prompt',
] as const;

/** `[mail:*]` 负载 JSON 中仅供路由/追踪使用的内部元字段，不直接裸露在正文中。 */
const MAIL_META_KEYS = new Set([
  'work_item_id',
  'item_id',
  'parent_item_id',
  'task_id',
  'dispatch_id',
  'swarm_id',
  'msg_id',
  'message_id',
  'thread_id',
  'reply_to',
  'from_session_id',
  'origin_session_id',
  'parent_session_id',
  'to_session_id',
  'from_bot_id',
  'to_bot_id',
  'from_bot',
  'from_bot_name',
  'to_bot_name',
  'kind',
  'type',
  'mail_kind',
  'event_type',
  'channel',
  'traceparent',
  'tracestate',
]);

interface UnpackedMailPayload {
  body: string;
  subject: string | null;
  fromSessionId: string | null;
  fromBotId: string | null;
  fromBotName: string | null;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function formatExtraMailValue(val: unknown): string | null {
  if (val === null || val === undefined) return null;
  if (typeof val === 'string') {
    const cleaned = stripMachineTails(val);
    return cleaned || null;
  }
  if (typeof val === 'number' || typeof val === 'boolean') {
    return String(val);
  }
  if (Array.isArray(val)) {
    const items = val
      .map((item) => formatExtraMailValue(item))
      .filter((item): item is string => Boolean(item));
    return items.length > 0 ? items.join(', ') : null;
  }
  if (isPlainRecord(val)) {
    const nested = unpackMailPayloadObject(val, 2);
    return nested.body || null;
  }
  return null;
}

/**
 * 将 `[mail:*]` JSON 对象负载解包为自然可读正文、可选标题及来源会话/Bot 元信息，
 * 避免将 `{"body":"..."}` / `{"question":"..."}` 等裸 JSON 直接暴露在对话界面中。
 */
function unpackMailPayloadObject(
  obj: Record<string, unknown>,
  depth = 0,
): UnpackedMailPayload {
  let subject = str(obj.subject)?.trim() || str(obj.title)?.trim() || null;
  let fromSessionId =
    str(obj.from_session_id)?.trim() ||
    str(obj.origin_session_id)?.trim() ||
    str(obj.parent_session_id)?.trim() ||
    null;
  let fromBotId = str(obj.from_bot_id)?.trim() || null;
  let fromBotName =
    str(obj.from_bot_name)?.trim() ||
    str(obj.origin_bot_handle)?.trim() ||
    str(obj.from_bot)?.trim() ||
    null;

  let primaryKey: string | null = null;
  let primaryText = '';

  for (const key of MAIL_PRIMARY_KEYS) {
    const rawVal = obj[key];
    if (rawVal === undefined || rawVal === null) continue;
    if (typeof rawVal === 'string') {
      const cleaned = stripMachineTails(rawVal);
      if (!cleaned) continue;
      if (depth < 2) {
        const nested = tryUnpackMailJsonText(cleaned, depth + 1);
        if (nested && nested.body) {
          primaryKey = key;
          primaryText = nested.body;
          subject ??= nested.subject;
          fromSessionId ??= nested.fromSessionId;
          fromBotId ??= nested.fromBotId;
          fromBotName ??= nested.fromBotName;
          break;
        }
      }
      primaryKey = key;
      primaryText = cleaned;
      break;
    }
    if (isPlainRecord(rawVal) && depth < 2) {
      const nested = unpackMailPayloadObject(rawVal, depth + 1);
      if (nested.body) {
        primaryKey = key;
        primaryText = nested.body;
        subject ??= nested.subject;
        fromSessionId ??= nested.fromSessionId;
        fromBotId ??= nested.fromBotId;
        fromBotName ??= nested.fromBotName;
        break;
      }
    }
    const formatted = formatExtraMailValue(rawVal);
    if (formatted) {
      primaryKey = key;
      primaryText = formatted;
      break;
    }
  }

  const extraLines: string[] = [];
  for (const [key, val] of Object.entries(obj)) {
    if (
      key === primaryKey ||
      key === 'subject' ||
      key === 'title' ||
      MAIL_META_KEYS.has(key) ||
      val === undefined ||
      val === null
    ) {
      continue;
    }
    const formatted = formatExtraMailValue(val);
    if (!formatted) continue;
    if (formatted === primaryText || formatted === subject) continue;
    extraLines.push(`${key}: ${formatted}`);
  }

  let body = primaryText;
  if (body && extraLines.length > 0) {
    body = `${body}\n\n${extraLines.join('\n')}`;
  } else if (!body && extraLines.length > 0) {
    body = extraLines.join('\n');
  } else if (!body && subject) {
    body = subject;
  }

  return { body, subject, fromSessionId, fromBotId, fromBotName };
}

/** 仅当字符串是合法 JSON 对象时解包，非 JSON 纯文本或畸形 JSON 返回 null 原样兜底。 */
function tryUnpackMailJsonText(
  raw: string,
  depth = 0,
): UnpackedMailPayload | null {
  const trimmed = raw.trim();
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) return null;
  try {
    const parsed: unknown = JSON.parse(trimmed);
    if (!isPlainRecord(parsed)) return null;
    return unpackMailPayloadObject(parsed, depth);
  } catch {
    return null;
  }
}

function stripMachineTails(raw: string): string {
  let cleaned = raw.trim();
  let next = cleaned.replace(MACHINE_TAIL_RE, '').trim();
  while (next !== cleaned) {
    cleaned = next;
    next = cleaned.replace(MACHINE_TAIL_RE, '').trim();
  }
  return cleaned;
}

function extractHumanSpecBody(
  specObj: Record<string, unknown>,
  fallbackTitle: string,
): string {
  const parts: string[] = [];
  for (const key of SPEC_TEXT_KEYS) {
    const val = specObj[key];
    if (typeof val === 'string' && val.trim()) {
      const cleaned = stripMachineTails(val);
      if (cleaned && !parts.includes(cleaned)) parts.push(cleaned);
    }
  }
  if (parts.length > 0) return parts.join('\n\n');

  const kvLines: string[] = [];
  for (const [key, val] of Object.entries(specObj)) {
    if (SPEC_META_KEYS.has(key) || val == null) continue;
    if (typeof val === 'string') {
      const cleaned = stripMachineTails(val);
      if (cleaned) kvLines.push(`${key}: ${cleaned}`);
    } else if (typeof val === 'number' || typeof val === 'boolean') {
      kvLines.push(`${key}: ${String(val)}`);
    } else if (typeof val === 'object') {
      const json = JSON.stringify(val);
      if (json !== '{}' && json !== '[]') {
        kvLines.push(`${key}: ${json}`);
      }
    }
  }
  return kvLines.length > 0 ? kvLines.join('\n') : fallbackTitle.trim();
}

function parseKvToken(headerRest: string, key: string): string | null {
  const re = new RegExp(`(?:^|\\s)${key}=([^\\s]+)`, 'i');
  const match = re.exec(headerRest);
  return match?.[1] ?? null;
}

/**
 * 解析单条 `[mail:<kind>] from=... msg_id=... ...\n<Payload>` 块为结构化邮件条目。
 * 当 `from=` 头字段为 `bot_<ULID>` 时，自动提取为 `fromBotId` 并优先采用负载 JSON 内的可读 Bot 名称，
 * 使渲染层 `DelegationStreamRow` 能稳定解析真实发件 Bot 名字与头像。
 */
function parseSingleMailBlock(blockText: string): IncomingMailBatchItem | null {
  const trimmed = blockText.trim();
  if (!trimmed) return null;
  const lines = trimmed.split('\n');
  const firstLine = lines[0]?.trim() ?? '';
  const mailMatch = MAIL_HEADER_RE.exec(firstLine);
  if (!mailMatch) return null;

  const subtype = mailMatch[1] ?? 'reply';
  const rest = mailMatch[2] ?? '';
  const fromMatch =
    /(?:^|\s)from=(.+?)(?=\s+(?:from_session_id|origin_session_id|from_bot_id|msg_id|swarm_id|thread_id|reply_to|dispatch_id)=|$)/i.exec(
      rest,
    );
  const rawFrom = fromMatch?.[1]?.trim() || '';
  const dispatchId = parseKvToken(rest, 'dispatch_id');
  const headerFromSessionId =
    parseKvToken(rest, 'from_session_id') ??
    parseKvToken(rest, 'origin_session_id');
  const headerFromBotId =
    parseKvToken(rest, 'from_bot_id') ??
    (BOT_ID_RE.test(rawFrom) ? rawFrom : null);

  const rawBody = stripMachineTails(lines.slice(1).join('\n'));
  let cleanBody = rawBody;
  let subject: string | null = null;
  let jsonFromSessionId: string | null = null;
  let jsonFromBotId: string | null = null;
  let jsonFromBotName: string | null = null;

  const settledMatch = SETTLED_HEADER_RE.exec(rawBody);
  if (settledMatch) {
    const settledTitle = settledMatch[1]?.trim() ?? '';
    const settledStatus = settledMatch[2]?.trim() ?? '';
    const remainder = rawBody.slice(settledMatch[0].length).trim();
    subject = settledTitle || null;
    if (remainder.startsWith('Result:')) {
      const resultJson = remainder.slice('Result:'.length).trim();
      const unpackedResult = tryUnpackMailJsonText(resultJson);
      if (unpackedResult) {
        cleanBody =
          unpackedResult.body ||
          (settledTitle ? `${settledTitle} (${settledStatus})` : rawBody);
        jsonFromSessionId = unpackedResult.fromSessionId;
        jsonFromBotId = unpackedResult.fromBotId;
        jsonFromBotName = unpackedResult.fromBotName;
      } else {
        cleanBody = remainder;
      }
    } else {
      cleanBody = remainder || `${settledTitle} (${settledStatus})`;
    }
  } else {
    const unpacked = tryUnpackMailJsonText(rawBody);
    if (unpacked) {
      cleanBody = unpacked.body || rawBody;
      subject = unpacked.subject;
      jsonFromSessionId = unpacked.fromSessionId;
      jsonFromBotId = unpacked.fromBotId;
      jsonFromBotName = unpacked.fromBotName;
    }
  }

  const originSessionId = headerFromSessionId ?? jsonFromSessionId ?? null;
  const fromBotId = headerFromBotId ?? jsonFromBotId ?? null;
  const originBotHandle = (
    jsonFromBotName ||
    (!BOT_ID_RE.test(rawFrom) && rawFrom ? rawFrom : '') ||
    rawFrom ||
    'Bot'
  ).replace(/^@+/, '');

  const firstBodyLine =
    cleanBody
      .split('\n')
      .find((l) => l.trim())
      ?.trim() ?? '';
  const summary =
    subject && firstBodyLine && firstBodyLine !== subject
      ? `${subject} · ${firstBodyLine}`.slice(0, 160)
      : subject ||
        firstBodyLine.slice(0, 140) ||
        `${subtype} from ${originBotHandle}`;

  return {
    eventType: subtype,
    fromBotId,
    originBotHandle,
    originSessionId,
    subject,
    summary,
    body: cleanBody || summary,
    dispatchId,
  };
}

/**
 * 历史/兜底解析：将无 `meta.event` 的 `[swarm:*]` / `[mail:batch count=N]` / `[mail:*]` 跨 Bot 协议文本
 * 转换为干净的 `delegation.task` 事件，绝不裸露机器协议气泡。
 */
function parseProtocolWakeupFallback(
  text: string,
  sourceKind?: string | null,
): EventInput | null {
  const trimmed = text.trim();
  if (!trimmed) return null;
  const lines = trimmed.split('\n');
  const firstLine = lines[0]?.trim() ?? '';

  if (MAIL_BATCH_HEADER_RE.test(firstLine)) {
    const batchContent = lines.slice(1).join('\n').trim();
    const rawSegments = batchContent
      ? batchContent.split(MAIL_BATCH_SPLIT_RE)
      : [];
    const batchItems = rawSegments
      .map((segment) => parseSingleMailBlock(segment))
      .filter((item): item is IncomingMailBatchItem => item !== null);

    if (batchItems.length > 0) {
      const first = batchItems[0];
      if (!first) return null;
      const combinedSummary =
        batchItems.length === 1
          ? first.summary
          : batchItems.map((item) => item.summary).join(' · ');
      const combinedBody =
        batchItems.length === 1
          ? first.body
          : batchItems
              .map((item) => `${item.originBotHandle}: ${item.body.trim()}`)
              .join('\n\n');

      return {
        kind: 'delegation.task',
        attrs: {
          channel: 'mailbox',
          batch_count: String(batchItems.length),
        },
        body: combinedBody,
        files: [],
        carried: [],
        schedule: null,
        sentBefore: [],
        delegation: null,
        continuation: false,
        incomingDelegation: {
          eventType: batchItems.length === 1 ? first.eventType : 'batch',
          fromBotId: first.fromBotId,
          originBotHandle: first.originBotHandle,
          originSessionId: first.originSessionId,
          subject: batchItems.length === 1 ? first.subject : null,
          summary: combinedSummary.slice(0, 200),
          dispatchId: first.dispatchId,
          ...(batchItems.length > 1 ? { batchItems } : {}),
        },
        approval: null,
      };
    }
  }

  const swarmMatch = SWARM_HEADER_RE.exec(firstLine);
  if (swarmMatch) {
    const subtype = swarmMatch[1] ?? 'task';
    const rest = swarmMatch[2] ?? '';
    const taskId = parseKvToken(rest, 'task_id');
    const dispatchId = parseKvToken(rest, 'dispatch_id');
    const fromHandle = parseKvToken(rest, 'from');
    let originSessionId =
      parseKvToken(rest, 'from_session_id') ??
      parseKvToken(rest, 'origin_session_id');
    let fromBotId = parseKvToken(rest, 'from_bot_id');

    let title = '';
    let specRaw = '';
    const bodyLines: string[] = [];
    for (const line of lines.slice(1)) {
      if (line.startsWith('Title:')) {
        title = line.slice('Title:'.length).trim();
      } else if (line.startsWith('Spec:')) {
        specRaw = line.slice('Spec:'.length).trim();
      } else if (
        /^\s*(?:Complete with:\s*ello swarm complete\b|Reply using:\s*ello mail reply\b)/i.test(
          line,
        )
      ) {
        continue;
      } else {
        bodyLines.push(line);
      }
    }

    let workItemId: string | null = null;
    let body = stripMachineTails(bodyLines.join('\n'));
    if (specRaw) {
      try {
        const parsedSpec: unknown = JSON.parse(specRaw);
        if (
          parsedSpec &&
          typeof parsedSpec === 'object' &&
          !Array.isArray(parsedSpec)
        ) {
          const specRecord = parsedSpec as Record<string, unknown>;
          workItemId =
            str(specRecord.work_item_id) ?? str(specRecord.item_id) ?? null;
          originSessionId ??=
            str(specRecord.from_session_id)?.trim() ||
            str(specRecord.origin_session_id)?.trim() ||
            null;
          fromBotId ??= str(specRecord.from_bot_id)?.trim() || null;
          body = extractHumanSpecBody(specRecord, title || body);
        } else if (!body) {
          body = stripMachineTails(specRaw);
        }
      } catch {
        if (!body) body = stripMachineTails(specRaw);
      }
    }

    const summary =
      title ||
      body
        .split('\n')
        .find((l) => l.trim())
        ?.trim()
        .slice(0, 140) ||
      `Swarm ${subtype}`;
    const finalBody = body || summary;
    return {
      kind: 'delegation.task',
      attrs: { channel: 'swarm' },
      body: finalBody,
      files: [],
      carried: [],
      schedule: null,
      sentBefore: [],
      delegation: null,
      continuation: false,
      incomingDelegation: {
        eventType: subtype,
        fromBotId,
        originBotHandle: fromHandle || 'Swarm',
        originSessionId,
        subject: summary,
        summary,
        taskId,
        dispatchId,
        workItemId,
      },
      approval: null,
    };
  }

  const singleMail = parseSingleMailBlock(trimmed);
  if (singleMail) {
    return {
      kind: 'delegation.task',
      attrs: { channel: 'mailbox' },
      body: singleMail.body,
      files: [],
      carried: [],
      schedule: null,
      sentBefore: [],
      delegation: null,
      continuation: false,
      incomingDelegation: {
        eventType: singleMail.eventType,
        fromBotId: singleMail.fromBotId,
        originBotHandle: singleMail.originBotHandle,
        originSessionId: singleMail.originSessionId,
        subject: singleMail.subject,
        summary: singleMail.summary,
        dispatchId: singleMail.dispatchId,
      },
      approval: null,
    };
  }

  if (sourceKind === 'swarm' || sourceKind === 'mailbox') {
    const stripped = stripMachineTails(trimmed);
    const unpacked =
      sourceKind === 'mailbox' ? tryUnpackMailJsonText(stripped) : null;
    const cleanBody = unpacked?.body || stripped;
    const firstBodyLine =
      cleanBody
        .split('\n')
        .find((l) => l.trim())
        ?.trim() ?? cleanBody;
    return {
      kind: 'delegation.task',
      attrs: { channel: sourceKind },
      body: cleanBody,
      files: [],
      carried: [],
      schedule: null,
      sentBefore: [],
      delegation: null,
      continuation: false,
      incomingDelegation: {
        eventType: sourceKind === 'swarm' ? 'task' : 'reply',
        fromBotId: unpacked?.fromBotId ?? null,
        originBotHandle: sourceKind === 'swarm' ? 'Swarm' : 'Bot',
        originSessionId: unpacked?.fromSessionId ?? null,
        subject: unpacked?.subject ?? firstBodyLine.slice(0, 140),
        summary: unpacked?.subject ?? firstBodyLine.slice(0, 140),
      },
      approval: null,
    };
  }

  return null;
}

/** 解析一条输入的文字；没有事件头时按需兜底识别 `[swarm:*]` / `[mail:*]` 跨 Bot 通信。 */
export function parseEventInput(
  text: string,
  sourceKind?: string | null,
): EventInput {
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
  if (!open) {
    return parseProtocolWakeupFallback(text, sourceKind) ?? result;
  }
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
 * 一条交付的输入要显示的样子：有 `meta.event` 时按它的种类和 payload，否则解析文字（含 `[swarm:*]` / `[mail:*]` 兜底）。
 * `approval.answered` 的执行结果不在 payload 里（契约 §3.2），正文仍取自文字。
 */
export function eventInput(
  text: string,
  origin?: EventOrigin,
  sourceKind?: string | null,
): EventInput {
  const parsed = parseEventInput(text, sourceKind);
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
    case 'delegation.mail':
    case 'swarm.task':
    case 'mailbox.message': {
      result.kind = 'delegation.task';
      const rawBody =
        str(payload.body) ??
        str(payload.question) ??
        str(payload.answer) ??
        str(payload.task) ??
        str(payload.summary) ??
        str(payload.result) ??
        str(payload.message) ??
        str(payload.text) ??
        str(payload.content) ??
        '';
      const strippedBody = stripMachineTails(rawBody);
      const unpacked = tryUnpackMailJsonText(strippedBody);
      result.body = unpacked?.body || strippedBody;
      result.continuation = payload.continuation === true;
      const cleanTitle =
        str(payload.title)?.trim() ||
        str(payload.subject)?.trim() ||
        unpacked?.subject ||
        null;
      const cleanSummary = str(payload.summary)?.trim() || cleanTitle || null;
      result.incomingDelegation = {
        eventType: str(payload.event_type) ?? str(payload.mail_kind) ?? null,
        fromBotId:
          str(payload.from_bot_id) ??
          unpacked?.fromBotId ??
          parsed.incomingDelegation?.fromBotId ??
          null,
        originBotHandle:
          str(payload.from_bot_name) ??
          str(payload.origin_bot_handle) ??
          str(payload.from_bot) ??
          str(payload.from) ??
          str(payload.sender) ??
          parsed.incomingDelegation?.originBotHandle ??
          null,
        originSessionId:
          str(payload.from_session_id)?.trim() ||
          str(payload.origin_session_id)?.trim() ||
          str(payload.parent_session_id)?.trim() ||
          unpacked?.fromSessionId ||
          parsed.incomingDelegation?.originSessionId ||
          null,
        toBotId: str(payload.to_bot_id) ?? null,
        toBotName: str(payload.to_bot_name) ?? null,
        subject: cleanTitle,
        summary: cleanSummary,
        taskId: str(payload.task_id) ?? null,
        dispatchId: str(payload.dispatch_id) ?? null,
        workItemId: str(payload.work_item_id) ?? null,
      };
      break;
    }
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

/** 事件种类的双语名称；未知的种类原样显示。 */
export function eventLabel(
  input: EventInput,
  locale: Locale = 'zh-CN',
): string {
  switch (input.kind) {
    case 'owner.message':
      return pickText(locale, { zh: '你的消息', en: 'Your message' });
    case 'timer.due':
      return input.schedule
        ? pickText(locale, {
            zh: `周期日程「${input.schedule}」`,
            en: `Scheduled: "${input.schedule}"`,
          })
        : pickText(locale, { zh: '单次提醒到期', en: 'Reminder due' });
    case 'delegation.task':
      return input.continuation
        ? pickText(locale, {
            zh: 'Ello 追加指令的任务',
            en: 'Follow-up task from Ello',
          })
        : pickText(locale, {
            zh: 'Ello 分派的任务',
            en: 'Task delegated by Ello',
          });
    case 'delegation.done': {
      const status = input.delegation?.status;
      const agent = input.delegation?.agent;
      const verb =
        status === 'completed'
          ? pickText(locale, { zh: '完成', en: 'completed' })
          : status === 'failed'
            ? pickText(locale, { zh: '失败', en: 'failed' })
            : status === 'cancelled'
              ? pickText(locale, { zh: '已取消', en: 'cancelled' })
              : pickText(locale, { zh: '结束', en: 'finished' });
      const head = pickText(locale, {
        zh: `分派${verb}`,
        en: `Delegation ${verb}`,
      });
      return `${head}${agent ? ` · ${agent}` : ''}`;
    }
    case 'approval.answered': {
      const detail = approvalText(input.approval?.status, locale);
      return pickText(locale, {
        zh: `审批${detail}`,
        en: detail ? `Approval ${detail}` : 'Approval',
      });
    }
    default:
      return input.kind ?? pickText(locale, { zh: '输入', en: 'Input' });
  }
}

function approvalText(status: string | undefined, locale: Locale): string {
  if (status === 'allowed' || status === 'approved' || status === 'executed') {
    return pickText(locale, { zh: '已批准', en: 'approved' });
  }
  if (status === 'denied' || status === 'rejected') {
    return pickText(locale, { zh: '已拒绝', en: 'rejected' });
  }
  if (status === 'failed') {
    return pickText(locale, { zh: '执行失败', en: 'execution failed' });
  }
  if (status === 'uncertain') {
    return pickText(locale, { zh: '结果未知', en: 'outcome uncertain' });
  }
  return status ? ` · ${status}` : '';
}

/** 回执的一句话：你同意了或拒绝了哪一张，终态是“执行失败”或“不确定”时一并说明。 */
export function receiptText(
  input: EventInput,
  locale: Locale = 'zh-CN',
): string {
  const approval = input.approval;
  const number = approval?.id !== null && approval ? `#${approval.id}` : '';
  const denied =
    approval?.status === 'denied' || approval?.decision === 'denied';
  if (denied) {
    return pickText(locale, {
      zh: `你拒绝了 ${number}`,
      en: `You rejected ${number}`,
    }).trim();
  }
  const base = pickText(locale, {
    zh: `你同意了 ${number}`,
    en: `You approved ${number}`,
  }).trim();
  if (approval?.status === 'failed') {
    return pickText(locale, {
      zh: `${base}，但执行失败`,
      en: `${base}, but execution failed`,
    });
  }
  return approval?.status === 'uncertain'
    ? pickText(locale, {
        zh: `${base}，但执行时服务重启，结果不确定`,
        en: `${base}, but the service restarted mid-execution`,
      })
    : base;
}

/** 渠道的双语名称。 */
export function channelLabel(
  channel: string | undefined,
  locale: Locale = 'zh-CN',
): string | null {
  if (channel === 'feishu' || channel === 'app') {
    return channelName(channel, locale);
  }
  return null;
}
