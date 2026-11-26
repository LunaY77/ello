/**
 * 有界 LRU 记录更新：将 `key` 移至最近使用位置，超出 `max` 时淘汰最久未使用的条目。
 */
export function setLruRecord<T>(
  record: Record<string, T>,
  key: string,
  value: T,
  max: number,
  onEvict?: (evictedValue: T, evictedKey: string) => void,
): Record<string, T> {
  const next: Record<string, T> = {};
  const keys = Object.keys(record).filter((k) => k !== key);
  const overflow = keys.length + 1 - max;
  if (overflow > 0) {
    for (let i = 0; i < overflow; i += 1) {
      const evictedKey = keys[i];
      if (evictedKey !== undefined && evictedKey in record) {
        onEvict?.(record[evictedKey] as T, evictedKey);
      }
    }
  }
  const start = overflow > 0 ? overflow : 0;
  for (let i = start; i < keys.length; i += 1) {
    const k = keys[i];
    if (k !== undefined && k in record) {
      next[k] = record[k] as T;
    }
  }
  next[key] = value;
  return next;
}
