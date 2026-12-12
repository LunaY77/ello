/**
 * Bot 唯一名称规范化、创建/编辑校验与最长前缀 `@` 提及解析的单一真相源。
 *
 * 与后端 `python/packages/ello/src/ello/services/bots/naming.py` 保持 100% 语义一致：
 * - NFC 归一化、剥离首尾水平空白与前导 `@`、折叠连续水平空白为单个空格；
 * - 长度 `1..64` 字符，支持中文与带空格多词名称，禁止 `@ / \ ` [ ] < >` 与控制/换行字符；
 * - 全 Unicode 大小写无关唯一键 `name_key = name.toLowerCase()`；
 * - 纯文本提及解析采用按 `name.length` 降序的最长前缀匹配（屏蔽围栏/行内代码与 URL）。
 */

export const BOT_NAME_MAX_LENGTH = 64;

const HORIZONTAL_WS_TRIM_RE = /^[ \t\u00a0]+|[ \t\u00a0]+$/g;
const HORIZONTAL_WS_COLLAPSE_RE = /[ \t\u00a0]+/g;
const FORBIDDEN_BOT_NAME_CHAR_RE = /[@/\\`[\]<>]/;
const CONTROL_OR_NEWLINE_RE = /[\p{Cc}\p{Cf}\p{Cs}\p{Co}\p{Cn}\u2028\u2029]/u;

const FENCED_CODE_RE = /(`{3,}|~{3,})[\s\S]*?\1/g;
const INLINE_CODE_RE = /(`+)([^\n]*?)\1/g;
const URL_RE = /https?:\/\/\S+/g;

const EMAIL_LOCAL_CHAR_RE = /^[A-Za-z0-9._+-]$/;
const ASCII_TOKEN_CHAR_RE = /^[A-Za-z0-9_-]$/;
const VALID_LEFT_OPENING_PUNCT = new Set([
  '(',
  '[',
  '{',
  '（',
  '「',
  '『',
  '【',
  '，',
  '。',
  '；',
  '、',
  '：',
  '！',
  '？',
  '"',
  "'",
  '“',
  '‘',
  '\ufffc',
]);

export type BotNameErrorKey =
  'bot.nameRequired' | 'bot.nameTooLong' | 'bot.nameBad' | 'bot.nameTaken';

export interface BotNameValidationResult {
  name: string;
  errorKey: BotNameErrorKey | null;
}

export interface NamedBotLike {
  readonly id: string;
  readonly name: string;
}

export interface BotMentionMatch<T extends NamedBotLike = NamedBotLike> {
  readonly bot: T;
  readonly start: number;
  readonly end: number;
}

/**
 * 归一化用户输入的 Bot 名称：NFC、去首尾水平空白、剥离前导 `@`、折叠连续水平空白为单空格。
 */
export function normalizeBotName(raw: string): string {
  const nfc = raw.normalize('NFC');
  const stripped = nfc.replace(HORIZONTAL_WS_TRIM_RE, '').replace(/^@+/, '');
  return stripped.replace(HORIZONTAL_WS_COLLAPSE_RE, ' ').trim();
}

/** 计算与后端 `name_key` 对齐的大小写无关唯一键。 */
export function normalizeBotNameKey(raw: string): string {
  return normalizeBotName(raw).toLowerCase();
}

/** 界面统一展示 Bot 唯一名称（永不拼接 `@` 前缀）。 */
export function botDisplayName(
  bot:
    { readonly name?: string | null; readonly id?: string } | null | undefined,
): string {
  if (!bot) return '';
  const trimmed = bot.name?.trim();
  return trimmed || bot.id || '';
}

/** 判断归一化后的名称是否满足长度与字符白名单约束。 */
export function isValidBotName(name: string): boolean {
  if (!name || name.length > BOT_NAME_MAX_LENGTH) return false;
  if (FORBIDDEN_BOT_NAME_CHAR_RE.test(name)) return false;
  if (CONTROL_OR_NEWLINE_RE.test(name)) return false;
  return true;
}

/**
 * 统一校验 Bot 创建/重命名输入的唯一名称。
 * - `selfName` 用于编辑当前 Bot 时跳过自身同名冲突判定。
 */
export function validateBotNameInput(
  raw: string,
  existingNames: readonly string[],
  selfName?: string,
): BotNameValidationResult {
  const name = normalizeBotName(raw);
  if (!name) {
    return { name, errorKey: 'bot.nameRequired' };
  }
  if (name.length > BOT_NAME_MAX_LENGTH) {
    return { name, errorKey: 'bot.nameTooLong' };
  }
  if (
    FORBIDDEN_BOT_NAME_CHAR_RE.test(name) ||
    CONTROL_OR_NEWLINE_RE.test(name)
  ) {
    return { name, errorKey: 'bot.nameBad' };
  }
  const key = name.toLowerCase();
  const selfKey = selfName ? normalizeBotNameKey(selfName) : null;
  const taken = existingNames.some((existing) => {
    const candidateKey = normalizeBotNameKey(existing);
    return candidateKey === key && candidateKey !== selfKey;
  });
  if (taken) {
    return { name, errorKey: 'bot.nameTaken' };
  }
  return { name, errorKey: null };
}

/** 将围栏代码块、行内代码与 `http(s)://` URL 替换为等长空格，保持字符索引严格对齐。 */
export function maskNonMentionSpans(text: string): string {
  const blank = (m: string) => ' '.repeat(m.length);
  return text
    .replace(FENCED_CODE_RE, blank)
    .replace(INLINE_CODE_RE, blank)
    .replace(URL_RE, blank);
}

/** 判断 `@` 左侧是否为合法边界（排除邮箱用户名 `foo@bar.com`）。 */
export function isValidMentionLeftBoundary(
  text: string,
  atIndex: number,
): boolean {
  if (atIndex <= 0) return true;
  const prev = text[atIndex - 1] ?? '';
  if (EMAIL_LOCAL_CHAR_RE.test(prev)) return false;
  return /\s/.test(prev) || VALID_LEFT_OPENING_PUNCT.has(prev);
}

/** 判断 Bot 名称右侧是否为合法边界（排除 `@foo/bar`、`@foo\bar`、`@app.tsx` 等文件路径与 ASCII 粘连 `@lead2`）。 */
export function isValidMentionRightBoundary(
  botName: string,
  text: string,
  endIndex: number,
): boolean {
  if (endIndex >= text.length) return true;
  const next = text[endIndex] ?? '';
  if (next === '/' || next === '\\') return false;
  if (next === '.') {
    const afterDot = text[endIndex + 1] ?? '';
    if (ASCII_TOKEN_CHAR_RE.test(afterDot)) {
      return false;
    }
  }
  const lastChar = botName[botName.length - 1] ?? '';
  if (ASCII_TOKEN_CHAR_RE.test(lastChar) && ASCII_TOKEN_CHAR_RE.test(next)) {
    return false;
  }
  return true;
}

/**
 * 扫描纯文本中的 `@<Bot Name>` 提及区间（按 `name.length` 降序最长匹配，支持中文与空格名称）。
 * 返回有序匹配区间列表，供用户气泡回退解析与粘贴解析共用。
 */
export function findBotMentionMatchesLongest<T extends NamedBotLike>(
  text: string,
  activeBots: readonly T[],
): BotMentionMatch<T>[] {
  if (!text || activeBots.length === 0) return [];
  const normText = text.normalize('NFC');
  const masked = maskNonMentionSpans(normText);

  const candidates = activeBots
    .map((bot) => {
      const normName = bot.name.normalize('NFC');
      return { bot, normName, normKey: normName.toLowerCase() };
    })
    .filter((item) => item.normName.length > 0)
    .sort((a, b) => {
      const lenDiff = b.normName.length - a.normName.length;
      return lenDiff !== 0 ? lenDiff : a.bot.id.localeCompare(b.bot.id);
    });

  if (candidates.length === 0) return [];

  const matches: BotMentionMatch<T>[] = [];
  let cursor = 0;

  while (cursor < masked.length) {
    const atIdx = masked.indexOf('@', cursor);
    if (atIdx === -1) break;
    if (!isValidMentionLeftBoundary(normText, atIdx)) {
      cursor = atIdx + 1;
      continue;
    }

    let hit: BotMentionMatch<T> | null = null;
    for (const candidate of candidates) {
      const endIdx = atIdx + 1 + candidate.normName.length;
      if (endIdx > masked.length) continue;
      if (masked.slice(atIdx + 1, endIdx).toLowerCase() !== candidate.normKey) {
        continue;
      }
      if (!isValidMentionRightBoundary(candidate.normName, normText, endIdx)) {
        continue;
      }
      hit = { bot: candidate.bot, start: atIdx, end: endIdx };
      break;
    }

    if (!hit) {
      cursor = atIdx + 1;
      continue;
    }

    matches.push(hit);
    cursor = hit.end;
  }

  return matches;
}

/** 按提及顺序返回去重后的活跃 Bot 列表（与后端 `match_bot_mentions_longest` 语义一致）。 */
export function matchBotMentionsLongest<T extends NamedBotLike>(
  text: string,
  activeBots: readonly T[],
): T[] {
  const seen = new Set<string>();
  const out: T[] = [];
  for (const match of findBotMentionMatchesLongest(text, activeBots)) {
    if (!seen.has(match.bot.id)) {
      seen.add(match.bot.id);
      out.push(match.bot);
    }
  }
  return out;
}
