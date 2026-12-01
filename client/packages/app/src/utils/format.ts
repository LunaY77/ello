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

/** 一天里的时刻 `HH:MM`，按本机时区。 */
export function timeOfDay(iso: string): string {
  const time = Date.parse(iso);
  if (!Number.isFinite(time)) return '';
  return new Date(time).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

/** 日期和时刻 `YYYY-MM-DD HH:MM`，按本机时区；不是时间时原样返回。 */
export function localDateTime(iso: string): string {
  const time = Date.parse(iso);
  if (!Number.isFinite(time)) return iso;
  const date = new Date(time);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/**
 * 一个带时区偏移的 ISO 时间（定时器的 `next_fire_local`）显示为“今天 09:00”“明天 09:00”“11月25日 09:00”。
 * 日期和时刻取文本里写的（即服务时区的墙上时间），“今天”按本机日期比；不是这种格式时原样返回。
 */
export function localFire(iso: string, now = Date.now()): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso);
  if (!match) return iso;
  const [, year, month, day, hour, minute] = match;
  const key = (date: Date) =>
    `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;
  const at = `${hour}:${minute}`;
  const date = `${year}-${month}-${day}`;
  if (date === key(new Date(now))) return `今天 ${at}`;
  if (date === key(new Date(now + 86_400_000))) return `明天 ${at}`;
  const sameYear = Number(year) === new Date(now).getFullYear();
  return `${sameYear ? '' : `${year}年`}${Number(month)}月${Number(day)}日 ${at}`;
}

/** “刚刚”“5 分钟前”“3 小时前”“2 天前”，更早是日期。 */
export function relativeAgo(iso: string | number, now = Date.now()): string {
  const text = relativeTime(iso, now);
  return /^\d+ (分钟|小时|天)$/.test(text) ? `${text}前` : text;
}

/** 已经过了多久：不到 1 分钟“不到 1 分钟”，之后“N 分钟”“N 小时 M 分钟”“N 天 M 小时”。 */
export function elapsed(since: string | number, now = Date.now()): string {
  const time = typeof since === 'number' ? since : Date.parse(since);
  if (!Number.isFinite(time)) return '';
  const minutes = Math.floor(Math.max(0, now - time) / 60_000);
  if (minutes < 1) return '不到 1 分钟';
  if (minutes < 60) return `${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24)
    return minutes % 60
      ? `${hours} 小时 ${minutes % 60} 分钟`
      : `${hours} 小时`;
  const days = Math.floor(hours / 24);
  return hours % 24 ? `${days} 天 ${hours % 24} 小时` : `${days} 天`;
}

const CHANNELS: Record<string, string> = {
  app: 'App',
  feishu: '飞书',
  qq: 'QQ',
};

/** 渠道名翻成中文；未知的原样返回。 */
export function channelName(channel: string): string {
  return CHANNELS[channel] ?? channel;
}

/** token 数量简写（例如 1200 -> 1.2k）。 */
export function formatTokens(value: number): string {
  if (value >= 10_000) return `${Math.round(value / 1000)}k`;
  if (value >= 1000) return `${(value / 1000).toFixed(1)}k`;
  return String(value);
}
