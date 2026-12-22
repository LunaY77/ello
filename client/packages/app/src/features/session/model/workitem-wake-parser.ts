/**
 * 解析来自工作项系统的两类会话唤醒消息（`work_item_ask_answered` 与 `work_item_comment`），
 * 供 `steps.ts` 构造无框单行回执步骤，彻底避免底层 `[work_item_*] item=...` 调试报文污染用户气泡。
 */

export interface ParsedWorkItemWakeNotice {
  variant: 'ask_answered' | 'comment';
  workItemId: string | null;
  workItemTitle: string | null;
  commentId: string | null;
  /** `ask_answered` 场景的问题正文（已去除 `Question:` 前缀）。 */
  question: string | null;
  /** `ask_answered` 场景的用户所选选项与/或补充答复摘要（用于悬停提示）。 */
  answerSummary: string | null;
  /** `comment` 场景下剥离协议头与下载命令后的真实评论正文。 */
  commentBody: string | null;
  /** 提取到的附件文件名列表（供简洁提示展示）。 */
  attachments: string[];
}

const ASK_ANSWERED_HEADER_RE = /^\[work_item_ask_answered\]\s*(.*)$/i;
const WORK_ITEM_COMMENT_HEADER_RE = /^\[work_item_comment\]\s*(.*)$/i;
const ITEM_ID_RE = /(?:^|\s)item=([^\s(]+)/i;
const STATUS_RE = /(?:^|\s)status=([^\s]+)/i;
const COMMENT_ID_RE = /(?:^|\s)comment_id=([^\s]+)/i;
const QUOTED_TITLE_RE = /(?:^|\s)title="((?:[^"\\]|\\.)*)"/;
const WORK_ITEM_SOURCE_KINDS = new Set([
  'work_item_ask_answered',
  'work_item_comment',
]);
const USER_COMMENT_LEAD_RE =
  /^User comment on work item\s+\S+(?:\s+\(".*"\))?:\s*$/i;
const ATTACHMENT_ONLY_LEAD_RE =
  /^User posted an attachment-only comment on work item\s+\S+(?:\s+\(".*"\))?\.?\s*$/i;
const ATTACHMENTS_SECTION_RE = /^Attachments on work item\b/i;
const DOWNLOAD_SECTION_RE = /^Download\/inspect via:/i;
const EARLIER_NOTES_SECTION_RE = /^Earlier user notes on this work item:/i;

function unescapeHeaderTitle(raw: string): string {
  return raw
    .replace(/\\(["\\nt])/g, (_match, ch: string) => {
      switch (ch) {
        case 'n':
          return '\n';
        case 't':
          return '\t';
        default:
          return ch;
      }
    })
    .trim();
}

function hasStructuredHeaderMeta(headerRest: string): boolean {
  return (
    ITEM_ID_RE.test(headerRest) &&
    (COMMENT_ID_RE.test(headerRest) || STATUS_RE.test(headerRest))
  );
}

function parseHeaderMeta(headerRest: string): {
  workItemId: string | null;
  workItemTitle: string | null;
  commentId: string | null;
} {
  const itemMatch = ITEM_ID_RE.exec(headerRest);
  const commentMatch = COMMENT_ID_RE.exec(headerRest);
  const titleMatch = QUOTED_TITLE_RE.exec(headerRest);
  return {
    workItemId: itemMatch?.[1]?.trim() || null,
    workItemTitle: titleMatch?.[1] ? unescapeHeaderTitle(titleMatch[1]) : null,
    commentId: commentMatch?.[1]?.trim() || null,
  };
}

function extractAttachmentFilename(bulletLine: string): string | null {
  const trimmed = bulletLine.trim();
  if (!trimmed.startsWith('- ')) return null;
  const content = trimmed.slice(2).trim();
  if (!content || content.startsWith('ello ')) return null;
  const parenIdx = content.indexOf(' (');
  const name = (parenIdx > 0 ? content.slice(0, parenIdx) : content).trim();
  return name || null;
}

function parseAskAnsweredBody(
  bodyLines: readonly string[],
  fallbackTitle: string | null,
): {
  question: string;
  answerSummary: string | null;
  attachments: string[];
} {
  let section:
    | 'none'
    | 'question'
    | 'selected'
    | 'reply'
    | 'attachments'
    | 'download'
    | 'earlier' = 'none';
  const questionLines: string[] = [];
  const selectedLines: string[] = [];
  const replyLines: string[] = [];
  const attachments: string[] = [];

  for (const rawLine of bodyLines) {
    const trimmed = rawLine.trim();
    if (/^Question:\s*/i.test(rawLine)) {
      section = 'question';
      const val = rawLine.replace(/^Question:\s*/i, '').trim();
      if (val) questionLines.push(val);
      continue;
    }
    if (/^Selected options?:\s*/i.test(rawLine)) {
      section = 'selected';
      const val = rawLine.replace(/^Selected options?:\s*/i, '').trim();
      if (val) selectedLines.push(val);
      continue;
    }
    if (/^User reply:\s*/i.test(rawLine)) {
      section = 'reply';
      const val = rawLine.replace(/^User reply:\s*/i, '').trim();
      if (val) replyLines.push(val);
      continue;
    }
    if (ATTACHMENTS_SECTION_RE.test(trimmed)) {
      section = 'attachments';
      continue;
    }
    if (DOWNLOAD_SECTION_RE.test(trimmed)) {
      section = 'download';
      continue;
    }
    if (EARLIER_NOTES_SECTION_RE.test(trimmed)) {
      section = 'earlier';
      continue;
    }

    switch (section) {
      case 'question':
        if (trimmed) questionLines.push(trimmed);
        break;
      case 'selected':
        if (trimmed) selectedLines.push(trimmed);
        break;
      case 'reply':
        if (trimmed) replyLines.push(trimmed);
        break;
      case 'attachments': {
        const fname = extractAttachmentFilename(rawLine);
        if (fname) attachments.push(fname);
        break;
      }
      case 'download':
      case 'earlier':
      case 'none':
        break;
    }
  }

  const question =
    questionLines.join(' ').trim() ||
    fallbackTitle ||
    bodyLines.find((line) => line.trim())?.trim() ||
    '';

  const selectedText = selectedLines.join(', ').trim();
  const replyText = replyLines.join(' ').trim();
  const summaryParts: string[] = [];
  if (selectedText) summaryParts.push(selectedText);
  if (replyText && replyText !== selectedText) summaryParts.push(replyText);
  if (summaryParts.length === 0 && attachments.length > 0) {
    summaryParts.push(attachments.join(', '));
  }

  return {
    question,
    answerSummary: summaryParts.length > 0 ? summaryParts.join(' · ') : null,
    attachments,
  };
}

function parseWorkItemCommentBody(bodyLines: readonly string[]): {
  commentBody: string | null;
  attachments: string[];
} {
  let section: 'body' | 'attachments' | 'download' = 'body';
  const textLines: string[] = [];
  const attachments: string[] = [];

  for (const rawLine of bodyLines) {
    const trimmed = rawLine.trim();
    if (section === 'body' && textLines.length === 0) {
      if (!trimmed) continue;
      if (USER_COMMENT_LEAD_RE.test(trimmed)) continue;
      if (ATTACHMENT_ONLY_LEAD_RE.test(trimmed)) continue;
    }
    if (ATTACHMENTS_SECTION_RE.test(trimmed)) {
      section = 'attachments';
      continue;
    }
    if (DOWNLOAD_SECTION_RE.test(trimmed)) {
      section = 'download';
      continue;
    }
    if (section === 'attachments') {
      const fname = extractAttachmentFilename(rawLine);
      if (fname) attachments.push(fname);
      continue;
    }
    if (section === 'body') {
      textLines.push(rawLine);
    }
  }

  const cleanedBody = textLines.join('\n').trim();
  return {
    commentBody: cleanedBody || null,
    attachments,
  };
}

/**
 * 识别并解析工作项答复或工作项评论唤醒消息；非此类消息返回 `null`。
 * - 严格按 `sourceKind` 白名单守卫：当 `sourceKind` 显式存在且不属于
 *   `work_item_ask_answered` / `work_item_comment`（例如普通聊天 `'app'`）时直接返回 `null`，
 *   绝不误吞用户在输入框手打的 `[work_item_*]` 文本；
 * - 仅当 `sourceKind` 缺省/为空或为工作项来源时启用报文头解析，且缺省 `sourceKind` 兜底必须
 *   匹配完整的结构化协议头（含 `item=` 与 `comment_id=` 或 `status=`）。
 */
export function parseWorkItemWakeNotice(
  text: string,
  sourceKind?: string | null,
): ParsedWorkItemWakeNotice | null {
  const trimmed = text.trim();
  if (!trimmed) return null;

  const normalizedSource = sourceKind?.trim() || '';
  if (normalizedSource && !WORK_ITEM_SOURCE_KINDS.has(normalizedSource)) {
    return null;
  }

  const lines = trimmed.split('\n');
  const firstLine = lines[0]?.trim() ?? '';

  const askHeader = ASK_ANSWERED_HEADER_RE.exec(firstLine);
  const askHeaderRest = askHeader?.[1] ?? '';
  const askHeaderValid =
    askHeader !== null &&
    (normalizedSource !== '' || hasStructuredHeaderMeta(askHeaderRest));
  if (askHeaderValid || normalizedSource === 'work_item_ask_answered') {
    const meta = askHeader
      ? parseHeaderMeta(askHeaderRest)
      : { workItemId: null, workItemTitle: null, commentId: null };
    const bodyLines = askHeader ? lines.slice(1) : lines;
    const { question, answerSummary, attachments } = parseAskAnsweredBody(
      bodyLines,
      meta.workItemTitle,
    );
    return {
      variant: 'ask_answered',
      workItemId: meta.workItemId,
      workItemTitle: meta.workItemTitle,
      commentId: meta.commentId,
      question: question || null,
      answerSummary,
      commentBody: null,
      attachments,
    };
  }

  const commentHeader = WORK_ITEM_COMMENT_HEADER_RE.exec(firstLine);
  const commentHeaderRest = commentHeader?.[1] ?? '';
  const commentHeaderValid =
    commentHeader !== null &&
    (normalizedSource !== '' || hasStructuredHeaderMeta(commentHeaderRest));
  if (commentHeaderValid || normalizedSource === 'work_item_comment') {
    const meta = commentHeader
      ? parseHeaderMeta(commentHeaderRest)
      : { workItemId: null, workItemTitle: null, commentId: null };
    const bodyLines = commentHeader ? lines.slice(1) : lines;
    const { commentBody, attachments } = parseWorkItemCommentBody(bodyLines);
    return {
      variant: 'comment',
      workItemId: meta.workItemId,
      workItemTitle: meta.workItemTitle,
      commentId: meta.commentId,
      question: null,
      answerSummary: null,
      commentBody,
      attachments,
    };
  }

  return null;
}
