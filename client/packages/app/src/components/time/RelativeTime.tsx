import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import {
  clock,
  elapsed,
  localFire,
  relativeAgo,
  relativeTime,
} from '@/utils/format';

export type RelativeTimeMode = 'time' | 'ago' | 'localFire' | 'elapsed';

interface RelativeTimeProps {
  value: string | number;
  mode?: RelativeTimeMode;
  interval?: number;
  /** 确定性快照（如 Storybook）可传入固定时间戳，此时不启动定时器。 */
  now?: number;
  prefix?: string;
  suffix?: string;
  className?: string;
}

/**
 * 相对时间叶组件：把 `useNow` 定时刷新隔离在叶节点内，避免父级列表或整棵树重渲染。
 */
export function RelativeTime({
  value,
  mode = 'time',
  interval = 30_000,
  now: fixedNow,
  prefix = '',
  suffix = '',
  className,
}: RelativeTimeProps) {
  const { locale } = useI18n();
  const liveNow = useNow(fixedNow === undefined, interval);
  const now = fixedNow ?? liveNow;
  let text: string;
  if (mode === 'time') text = relativeTime(value, now, locale);
  else if (mode === 'ago') text = relativeAgo(value, now, locale);
  else if (mode === 'elapsed') text = elapsed(value, now, locale);
  else text = typeof value === 'string' ? localFire(value, now, locale) : '';

  return (
    <span className={className}>
      {prefix}
      {text}
      {suffix}
    </span>
  );
}

/**
 * 运行耗时叶组件：运行中每秒刷新，已结束则静态展示总耗时。
 */
export function DurationClock({
  startedAt,
  endedAt,
  running,
  prefix = '',
  className,
}: {
  startedAt: string | number;
  endedAt?: string | null;
  running: boolean;
  prefix?: string;
  className?: string;
}) {
  const now = useNow(running, 1000);
  const startMs =
    typeof startedAt === 'number' ? startedAt : Date.parse(startedAt);
  const endMs = endedAt ? Date.parse(endedAt) : now;
  return (
    <span className={className}>
      {prefix}
      {clock(endMs - startMs)}
    </span>
  );
}
