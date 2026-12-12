const INTERNAL_WAKEUP_PREFIX_RE = /^\s*\[(?:mail|swarm):[a-z0-9_-]+\]/i;

/**
 * 判断队列项是否属于人类在 App 输入框提交的追问消息。
 * 严格排除 `mailbox` / `swarm` / `workflow` 等内部系统唤醒，并对历史缺少 `source_kind` 的 `[mail:*]` / `[swarm:*]` 做前缀兜底排除。
 */
export function isHumanComposerQueueItem(item: {
  source_kind?: string | null;
  text?: string | null;
  plainText?: string | null;
}): boolean {
  if (item.source_kind != null && item.source_kind !== 'app') {
    return false;
  }
  const content = item.text ?? item.plainText ?? '';
  if (INTERNAL_WAKEUP_PREFIX_RE.test(content)) {
    return false;
  }
  return true;
}
