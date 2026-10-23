/** token 数：`< 1000` 原样；`< 1M` 为 `12.3k`（≥ 100k 不带小数）；其余为 `1.2M`。 */
export function formatTokens(count: number): string {
  if (count < 1000) return String(count);
  if (count < 1_000_000)
    return count >= 100_000
      ? `${Math.round(count / 1000)}k`
      : `${trim(count / 1000)}k`;
  return `${trim(count / 1_000_000)}M`;
}

function trim(value: number): string {
  return value.toFixed(1).replace(/\.0$/, '');
}

/** 耗时：`12s`、`1m 12s`、`1h 3m`。 */
export function formatDuration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

/** 相对时间：`just now`、`5m ago`、`3h ago`、`yesterday`、`4d ago`，更早为 `Mar 3`。 */
export function formatAgo(at: Date, now: Date = new Date()): string {
  const seconds = Math.floor((now.getTime() - at.getTime()) / 1000);
  if (seconds < 60) return 'just now';
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}h ago`;
  const days = Math.floor(seconds / 86_400);
  if (days === 1) return 'yesterday';
  if (days < 7) return `${days}d ago`;
  return at.toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
}

/** 家目录缩写为 `~`。 */
export function tildify(path: string, home: string): string {
  return home && (path === home || path.startsWith(`${home}/`))
    ? `~${path.slice(home.length)}`
    : path;
}
