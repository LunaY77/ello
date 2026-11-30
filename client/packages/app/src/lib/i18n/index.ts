import {
  MESSAGES,
  type Locale,
  type LocalizedText,
  type MessageKey,
} from './messages';

export { MESSAGES, type Locale, type LocalizedText, type MessageKey };

/** 翻译一个文案 key，支持 `{name}` 插值。 */
export function translate(
  locale: Locale,
  key: MessageKey,
  vars?: Record<string, string | number>,
): string {
  const pair = MESSAGES[key];
  let text: string = locale === 'en' ? pair[1] : pair[0];
  if (vars) {
    for (const [name, value] of Object.entries(vars)) {
      text = text.replaceAll(`{${name}}`, String(value));
    }
  }
  return text;
}

/** 从双语数据对象或纯字符串中取当前语言文案。 */
export function pickText(
  locale: Locale,
  value: string | LocalizedText | null | undefined,
): string {
  if (!value) return '';
  if (typeof value === 'string') return value;
  return locale === 'en' ? value.en : value.zh;
}

/** 格式化消息时间：中文 `14:59`，英文 `2:59 PM`。 */
export function formatMessageTime(locale: Locale, isoOrClock: string): string {
  let hours: number;
  let minutes: number;
  const clockMatch = /^(\d{1,2}):(\d{2})$/.exec(isoOrClock.trim());
  if (clockMatch) {
    hours = Number(clockMatch[1]);
    minutes = Number(clockMatch[2]);
  } else {
    const date = new Date(isoOrClock);
    if (Number.isNaN(date.getTime())) return isoOrClock;
    hours = date.getHours();
    minutes = date.getMinutes();
  }
  const mm = String(minutes).padStart(2, '0');
  if (locale === 'en') {
    const suffix = hours >= 12 ? 'PM' : 'AM';
    const h12 = hours % 12 || 12;
    return `${h12}:${mm} ${suffix}`;
  }
  return `${String(hours).padStart(2, '0')}:${mm}`;
}

export function formatCommentCount(locale: Locale, count: number): string {
  if (count === 1) return translate(locale, 'cmt.countOne');
  return translate(locale, 'cmt.count', { n: count });
}
