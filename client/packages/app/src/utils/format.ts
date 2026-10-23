/** 1 分钟内“刚刚”，1 小时内“N 分钟”，24 小时内“N 小时”，7 天内“N 天”，今年“M月D日”，更早“YYYY/M/D”。 */
export function relativeTime(iso: string | number, now = Date.now()): string {
  const time = typeof iso === 'number' ? iso : Date.parse(iso);
  if (!Number.isFinite(time)) return '';
  const diff = Math.max(0, now - time);
  const minute = 60_000;
  if (diff < minute) return '刚刚';
  if (diff < 60 * minute) return `${Math.floor(diff / minute)} 分钟`;
  if (diff < 24 * 60 * minute)
    return `${Math.floor(diff / (60 * minute))} 小时`;
  if (diff < 7 * 24 * 60 * minute)
    return `${Math.floor(diff / (24 * 60 * minute))} 天`;
  const date = new Date(time);
  if (date.getFullYear() === new Date(now).getFullYear())
    return `${date.getMonth() + 1}月${date.getDate()}日`;
  return `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()}`;
}

/** 运行计时 `m:ss`（超过一小时 `h:mm:ss`）。 */
export function clock(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = String(total % 60).padStart(2, '0');
  return hours
    ? `${hours}:${String(minutes).padStart(2, '0')}:${seconds}`
    : `${minutes}:${seconds}`;
}

/** 思考耗时：12s、1m 5s。 */
export function duration(ms: number): string {
  const seconds = Math.max(1, Math.round(ms / 1000));
  return seconds < 60
    ? `${seconds}s`
    : `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}
