/**
 * Bot Handle 规范化、创建校验与消息提及解析的单一真相源。
 *
 * 与后端 `python/packages/ello/src/ello/services/bots/models.py` 保持 100% 一致：
 * - 创建/重命名：`^[a-z0-9][a-z0-9-]{1,23}$`（长度 2–24，小写字母/数字开头，仅允许连字符 `-`）；
 * - 消息提及解析：区分用户消息宽容解析（允许大小写与 `_`）与 Assistant 正文小写解析（天然排除 `@Override` 等 PascalCase 注解）。
 */

export const BOT_HANDLE_MIN_LENGTH = 2;
export const BOT_HANDLE_MAX_LENGTH = 24;

/** 创建/编辑 Bot 时的严格 Handle 正则（对齐后端 `BOT_HANDLE_PATTERN`，2–24 字符）。 */
export const BOT_HANDLE_CREATE_RE = /^[a-z0-9][a-z0-9-]{1,23}$/;

/** 消息内 `@handle` 提及解析的宽容正则（兼容下划线、大小写与历史/自定义提及，1–64 字符）。 */
export const MENTION_HANDLE_PARSE_RE = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;

/** Assistant Markdown 正文 `@handle` 解析正则（小写开头且至少 2 字符，排除 PascalCase 语言装饰器）。 */
export const ASSISTANT_MENTION_HANDLE_RE = /^[a-z][a-z0-9_-]{1,63}$/;

export type BotHandleErrorKey =
  'bot.handleRequired' | 'bot.handleBad' | 'bot.handleTaken';

export interface BotHandleValidationResult {
  handle: string;
  errorKey: BotHandleErrorKey | null;
}

/** 归一化用户输入的 Handle：去首尾空白、转小写并剥离前导 `@`。 */
export function normalizeBotHandle(raw: string): string {
  return raw.trim().toLowerCase().replace(/^@+/, '');
}

/** 判断归一化后的 Handle 是否符合创建/编辑规范。 */
export function isValidBotHandle(handle: string): boolean {
  return BOT_HANDLE_CREATE_RE.test(handle);
}

/** 判断片段文本是否符合消息内 `@handle` 提及语法。 */
export function isMentionHandle(
  handle: string,
  options?: { lowercaseOnly?: boolean },
): boolean {
  return options?.lowercaseOnly
    ? ASSISTANT_MENTION_HANDLE_RE.test(handle)
    : MENTION_HANDLE_PARSE_RE.test(handle);
}

/**
 * 统一校验 Bot 创建/重命名输入的 Handle。
 * - `selfHandle` 用于编辑当前 Bot 时跳过自身同名冲突判定。
 */
export function validateBotHandleInput(
  raw: string,
  existingHandles: readonly string[],
  selfHandle?: string,
): BotHandleValidationResult {
  const handle = normalizeBotHandle(raw);
  if (!handle) {
    return { handle, errorKey: 'bot.handleRequired' };
  }
  if (!BOT_HANDLE_CREATE_RE.test(handle)) {
    return { handle, errorKey: 'bot.handleBad' };
  }
  const normalizedSelf = selfHandle ? normalizeBotHandle(selfHandle) : null;
  const taken = existingHandles.some((existing) => {
    const candidate = normalizeBotHandle(existing);
    return candidate === handle && candidate !== normalizedSelf;
  });
  if (taken) {
    return { handle, errorKey: 'bot.handleTaken' };
  }
  return { handle, errorKey: null };
}
