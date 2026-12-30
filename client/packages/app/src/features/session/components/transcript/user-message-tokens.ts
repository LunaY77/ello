/**
 * 用户消息内嵌特殊标记解析模块（`@bot`、`@path/to/file.ext`、`/<cmd>`、`/skill:<name>`、`$skill`、`#chat`）：
 * - 对齐 Composer 原子块语义与无前导触发符号展示规则；
 * - 严格按边界与反例守卫解析，不误伤邮箱、URL、货币金额、普通路径、Markdown 标题与十六进制色值；
 * - 支持直接透传外层结构化 `segments`，同时保留原始文本供无损复制回填。
 */

import { isValidMentionRightBoundary } from '@/utils/bot-name';

/** 用户消息内 `@<name>` 提及宽容解析正则（当未传入活跃 Bot 名册时作为兜底）。 */
const MENTION_FALLBACK_RE = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;

export type UserMessageTokenKind =
  | 'bot_mention'
  | 'file_mention'
  | 'chat_mention'
  | 'slash_command'
  | 'skill_ref'
  | 'image_ref';

export type UserMessageSegment =
  | { type: 'text'; text: string }
  | { type: 'bot_mention'; bot_id: string; name: string; raw?: string }
  | { type: 'file_mention'; path: string; label: string; raw?: string }
  | { type: 'chat_mention'; session_id: string; title: string; raw?: string }
  | { type: 'slash_command'; command: string; raw?: string }
  | { type: 'skill_ref'; skill_id: string; name: string; raw?: string }
  | {
      type: 'image_ref';
      attachment_id: string;
      index?: number;
      label?: string;
      missing?: boolean;
      raw?: string;
    };

export interface ParseUserMessageTokensOptions {
  /** 已知 Bot ID 集合（优先判定为 `bot_mention`，避免带点号的特殊 Bot 名被误判为文件）。 */
  knownBotIds?: ReadonlySet<string>;
  /** 活跃 Bot 名册（按名称长度降序做最长前缀匹配，支持含空格与中文的 Bot 唯一名称）。 */
  knownBots?: readonly { id: string; name: string }[];
}

const VALID_PREFIX_BOUNDARY_RE = /[\s([{（「『【，。；、]/;
const TRAILING_PUNCTUATION_RE = /[.,;:!?'")\]}，。；：！？）」』】]+$/;
const FILE_EXT_RE =
  /^[A-Za-z0-9._-]+\.[A-Za-z0-9]{1,10}(?::\d+(?:-\d+)?|#L\d+(?:-L\d+)?)?$/;
const SKILL_PREFIX_RE =
  /^\/skill:([A-Za-z0-9][A-Za-z0-9._-]{0,63})(?=$|\s|[,;:!?)}\]，。；：！？）」』】]|\.(?=$|\s))/;
const SLASH_CMD_RE =
  /^\/([A-Za-z][A-Za-z0-9:_-]{0,47})(?=$|\s|[,;:!?)}\]，。；：！？）」』】]|\.(?=$|\s))/;
const DOLLAR_SKILL_RE =
  /^\$([A-Za-z][A-Za-z0-9._-]{0,63})(?=$|\s|[,;:!?)}\]，。；：！？）」』】]|\.(?=$|\s))/;
const AT_TOKEN_SCAN_RE = /^@([^\s()[\]{}「」『』（）【】，。；：！？、"'`<>]+)/;
const HASH_TOKEN_SCAN_RE =
  /^#([^\s#()[\]{}「」『』（）【】，。；：！？、"'`<>]+)/;
const HEX_COLOR_RE =
  /^(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;
const PURE_DIGITS_RE = /^\d+$/;
const ENV_VAR_RE = /^[A-Z][A-Z0-9_]+$/;

/** 去除原子芯片展示文案前导触发符号（`@`、`/`、`$`、`#`）与 `/skill:` 前缀。 */
export function stripTokenTriggerPrefix(text: string): string {
  const withoutSkillPrefix = text.startsWith('/skill:')
    ? text.slice('/skill:'.length)
    : text;
  return withoutSkillPrefix.replace(/^[@/$#]+/, '');
}

/** 提取文件路径末段文件名，用于文件芯片简洁展示（完整路径通过 title 保留）。 */
export function fileBaseName(path: string): string {
  const normalized = path.replaceAll('\\', '/').replace(/\/+$/, '');
  const idx = normalized.lastIndexOf('/');
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

/** 计算非文本片段在胶囊芯片中的无前导符号展示文本。 */
export function formatUserTokenDisplayLabel(
  segment: Exclude<UserMessageSegment, { type: 'text' }>,
): string {
  switch (segment.type) {
    case 'bot_mention':
      return stripTokenTriggerPrefix(segment.name || segment.bot_id);
    case 'file_mention':
      return (
        stripTokenTriggerPrefix(segment.label) ||
        stripTokenTriggerPrefix(fileBaseName(segment.path)) ||
        stripTokenTriggerPrefix(segment.path)
      );
    case 'chat_mention':
      return stripTokenTriggerPrefix(segment.title || segment.session_id);
    case 'slash_command':
      return stripTokenTriggerPrefix(segment.command);
    case 'skill_ref':
      return stripTokenTriggerPrefix(segment.name || segment.skill_id);
    case 'image_ref':
      if (segment.missing) return 'Image (missing) · Attach again';
      if (segment.label && segment.label.trim()) return segment.label.trim();
      return `Image #${typeof segment.index === 'number' && segment.index > 0 ? segment.index : 1}`;
  }
}

function isValidBoundary(text: string, index: number): boolean {
  if (index === 0) return true;
  const prev = text[index - 1];
  return prev !== undefined && VALID_PREFIX_BOUNDARY_RE.test(prev);
}

function matchAtToken(
  slice: string,
  knownBotIds?: ReadonlySet<string>,
  sortedKnownBots?: readonly { id: string; name: string; lower: string }[],
): {
  segment: Exclude<UserMessageSegment, { type: 'text' }>;
  length: number;
} | null {
  if (sortedKnownBots && sortedKnownBots.length > 0 && slice.startsWith('@')) {
    const rest = slice.slice(1);
    const restLower = rest.toLowerCase();
    for (const candidate of sortedKnownBots) {
      if (
        restLower.startsWith(candidate.lower) &&
        isValidMentionRightBoundary(candidate.name, rest, candidate.name.length)
      ) {
        const matchedRaw = rest.slice(0, candidate.name.length);
        return {
          segment: {
            type: 'bot_mention',
            bot_id: candidate.id,
            name: candidate.name,
            raw: `@${matchedRaw}`,
          },
          length: 1 + candidate.name.length,
        };
      }
    }
  }

  const match = AT_TOKEN_SCAN_RE.exec(slice);
  if (!match) return null;
  const rawToken = match[1];
  if (!rawToken) return null;

  const body = rawToken.replace(TRAILING_PUNCTUATION_RE, '');
  if (!body || body.includes('@')) return null;

  const raw = `@${body}`;
  const length = 1 + body.length;

  if (knownBotIds?.has(body)) {
    return {
      segment: { type: 'bot_mention', bot_id: body, name: body, raw },
      length,
    };
  }

  const looksLikeFilePath =
    body.includes('/') ||
    body.includes('\\') ||
    (body.startsWith('.') && body.length > 1) ||
    FILE_EXT_RE.test(body);

  if (looksLikeFilePath) {
    const label = fileBaseName(body) || body;
    return {
      segment: { type: 'file_mention', path: body, label, raw },
      length,
    };
  }

  if (MENTION_FALLBACK_RE.test(body)) {
    return {
      segment: { type: 'bot_mention', bot_id: body, name: body, raw },
      length,
    };
  }

  return null;
}

function matchSlashToken(slice: string): {
  segment: Exclude<UserMessageSegment, { type: 'text' }>;
  length: number;
} | null {
  const skillMatch = SKILL_PREFIX_RE.exec(slice);
  if (skillMatch?.[1]) {
    const name = skillMatch[1];
    const raw = `/skill:${name}`;
    return {
      segment: { type: 'skill_ref', skill_id: name, name, raw },
      length: raw.length,
    };
  }

  const cmdMatch = SLASH_CMD_RE.exec(slice);
  if (cmdMatch?.[1]) {
    const name = cmdMatch[1];
    const raw = `/${name}`;
    return {
      segment: { type: 'slash_command', command: raw, raw },
      length: raw.length,
    };
  }

  return null;
}

function matchDollarToken(slice: string): {
  segment: Exclude<UserMessageSegment, { type: 'text' }>;
  length: number;
} | null {
  const match = DOLLAR_SKILL_RE.exec(slice);
  if (!match?.[1]) return null;
  const name = match[1];
  // 排除全大写 Shell 环境变量（如 $HOME、$PATH、$API_KEY）
  if (ENV_VAR_RE.test(name)) return null;
  const raw = `$${name}`;
  return {
    segment: { type: 'skill_ref', skill_id: name, name, raw },
    length: raw.length,
  };
}

function matchHashToken(slice: string): {
  segment: Exclude<UserMessageSegment, { type: 'text' }>;
  length: number;
} | null {
  const match = HASH_TOKEN_SCAN_RE.exec(slice);
  if (!match?.[1]) return null;
  const body = match[1].replace(TRAILING_PUNCTUATION_RE, '');
  if (!body) return null;
  // 排除纯十六进制色值与纯数字编号（如 PR/Issue 号）
  if (HEX_COLOR_RE.test(body) || PURE_DIGITS_RE.test(body)) return null;
  const raw = `#${body}`;
  return {
    segment: { type: 'chat_mention', session_id: body, title: body, raw },
    length: 1 + body.length,
  };
}

function pushText(segments: UserMessageSegment[], chunk: string): void {
  if (!chunk) return;
  const last = segments[segments.length - 1];
  if (last?.type === 'text') {
    last.text += chunk;
  } else {
    segments.push({ type: 'text', text: chunk });
  }
}

/**
 * 检测从行首开始的围栏代码块（```` ``` ```` 或 `~~~`），返回围栏结束后的偏移位置；
 * 若当前位置非围栏起点则返回 `-1`。围栏内全部文本免于 `#file` / `@bot` / `/cmd` / `$skill` 芯片拆解。
 */
function skipFencedCodeBlock(text: string, lineStart: number): number {
  let idx = lineStart;
  let spaces = 0;
  while (idx < text.length && text[idx] === ' ' && spaces < 3) {
    idx += 1;
    spaces += 1;
  }
  const fenceChar = text[idx];
  if (fenceChar !== '`' && fenceChar !== '~') return -1;
  let fenceLen = 0;
  while (idx + fenceLen < text.length && text[idx + fenceLen] === fenceChar) {
    fenceLen += 1;
  }
  if (fenceLen < 3) return -1;

  // 围栏信息串行（反引号围栏信息串内不可包含反引号）
  let pos = idx + fenceLen;
  while (pos < text.length && text[pos] !== '\n') {
    if (fenceChar === '`' && text[pos] === '`') return -1;
    pos += 1;
  }
  if (pos >= text.length) return text.length;
  pos += 1; // 跳过首行换行符

  // 扫描直至匹配闭合围栏行或文本末尾
  while (pos < text.length) {
    let linePos = pos;
    let leadSpaces = 0;
    while (linePos < text.length && text[linePos] === ' ' && leadSpaces < 3) {
      linePos += 1;
      leadSpaces += 1;
    }
    let closeLen = 0;
    while (
      linePos + closeLen < text.length &&
      text[linePos + closeLen] === fenceChar
    ) {
      closeLen += 1;
    }
    let afterClose = linePos + closeLen;
    while (
      afterClose < text.length &&
      (text[afterClose] === ' ' || text[afterClose] === '\t')
    ) {
      afterClose += 1;
    }
    if (
      closeLen >= fenceLen &&
      (afterClose >= text.length ||
        text[afterClose] === '\n' ||
        text[afterClose] === '\r')
    ) {
      if (text[afterClose] === '\r' && text[afterClose + 1] === '\n') {
        return afterClose + 2;
      }
      return afterClose < text.length ? afterClose + 1 : text.length;
    }
    while (pos < text.length && text[pos] !== '\n') {
      pos += 1;
    }
    if (pos < text.length) pos += 1;
  }
  return text.length;
}

/**
 * 跳过行内反引号代码跨度（支持单/多反引号 `` `...` `` / `` ``...`` ``），
 * 确保 `` `#toggle-btn` ``、`` `@bot` `` 等代码字面量绝不被误拆为芯片。
 */
function skipInlineCodeSpan(text: string, start: number): number {
  let tickLen = 0;
  while (start + tickLen < text.length && text[start + tickLen] === '`') {
    tickLen += 1;
  }
  if (tickLen === 0) return start + 1;

  let pos = start + tickLen;
  while (pos < text.length) {
    if (text[pos] === '`') {
      let runLen = 0;
      while (pos + runLen < text.length && text[pos + runLen] === '`') {
        runLen += 1;
      }
      if (runLen === tickLen) {
        return pos + runLen;
      }
      pos += runLen;
      continue;
    }
    pos += 1;
  }
  // 未闭合的反引号序列仅按字面跳过起点反引号本身
  return start + tickLen;
}

/**
 * 将已发送的用户消息纯文本解析为结构化文本与行内胶囊片段。
 * 严格跳过多行围栏代码块与行内反引号代码跨度，避免代码字面量（如 `` `#toggle-btn` ``）被误拆为芯片；
 * 当文本不包含合法 token 时返回单条 text 片段，零额外开销。
 */
export function parseUserMessageTokens(
  text: string,
  options?: ParseUserMessageTokensOptions,
): UserMessageSegment[] {
  if (!text) return [];
  const sortedKnownBots = options?.knownBots?.length
    ? [...options.knownBots]
        .filter((bot) => bot.name.trim().length > 0)
        .map((bot) => ({
          id: bot.id,
          name: bot.name.trim(),
          lower: bot.name.trim().toLowerCase(),
        }))
        .sort((a, b) => b.name.length - a.name.length)
    : undefined;
  const segments: UserMessageSegment[] = [];
  let cursor = 0;
  let plainStart = 0;

  while (cursor < text.length) {
    // 1. 行首多行围栏代码块整体跳过（```` ```...``` ```` / `~~~...~~~`）
    if (cursor === 0 || text[cursor - 1] === '\n') {
      const fenceEnd = skipFencedCodeBlock(text, cursor);
      if (fenceEnd > cursor) {
        cursor = fenceEnd;
        continue;
      }
    }

    const ch = text[cursor];

    // 2. 行内反引号代码跨度整体跳过（`` `...` `` / `` ``...`` ``）
    if (ch === '`') {
      cursor = skipInlineCodeSpan(text, cursor);
      continue;
    }

    if (
      (ch === '@' || ch === '/' || ch === '$' || ch === '#') &&
      isValidBoundary(text, cursor)
    ) {
      const slice = text.slice(cursor);
      const matched =
        ch === '@'
          ? matchAtToken(slice, options?.knownBotIds, sortedKnownBots)
          : ch === '/'
            ? matchSlashToken(slice)
            : ch === '$'
              ? matchDollarToken(slice)
              : matchHashToken(slice);

      if (matched) {
        if (cursor > plainStart) {
          pushText(segments, text.slice(plainStart, cursor));
        }
        segments.push(matched.segment);
        cursor += matched.length;
        plainStart = cursor;
        continue;
      }
    }
    cursor += 1;
  }

  if (plainStart < text.length) {
    pushText(segments, text.slice(plainStart));
  }
  return segments;
}
