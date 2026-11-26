/**
 * 保存前的检查。名字的规则、各字段的长度是服务的校验（`MAX_NAME`、`MAX_DESCRIPTION`、`MAX_BODY`），
 * 契约只规定了错误码；这里只是提前把明显不对的拦下来并说清楚，最终以服务的校验为准。
 */
export const LIMITS = { name: 64, description: 120, body: 8000 } as const;

const NAME = /^[a-z0-9]+(-[a-z0-9]+)*$/;

/** 名字不合格时返回原因，合格返回 null。`memory` 是索引文件的保留名（不分大小写）。 */
export function nameProblem(name: string): string | null {
  if (!name) return '请填名字。';
  if (name.toLowerCase() === 'memory')
    return '「memory」是记忆索引的保留名，换一个名字。';
  if (name.length > LIMITS.name) return `名字最多 ${LIMITS.name} 个字符。`;
  if (!NAME.test(name))
    return '名字只能用小写字母、数字和单个连字符（-），例如 commit-prefix。';
  return null;
}

export interface TopicDraft {
  description: string;
  type: string;
  body: string;
}

export function descriptionProblem(description: string): string | null {
  const text = description.trim();
  if (!text) return '请写一句描述。';
  if (/[\r\n]/.test(text)) return '描述只能是一行。';
  if (text.length > LIMITS.description)
    return `描述最多 ${LIMITS.description} 个字符，现在 ${text.length} 个。`;
  return null;
}

export function bodyProblem(body: string): string | null {
  const text = body.trim();
  if (!text) return '正文不能是空的。';
  if (text.length > LIMITS.body)
    return `正文最多 ${LIMITS.body} 个字符，现在 ${text.length} 个。`;
  return null;
}

export function sameDraft(a: TopicDraft, b: TopicDraft): boolean {
  return (
    a.description === b.description && a.type === b.type && a.body === b.body
  );
}
