import { useEffect, useState } from 'react';

/** 每秒刷新一次的当前时刻（运行计时、相对时间）。 */
export function useNow(active = true, interval = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = setInterval(() => {
      setNow(Date.now());
    }, interval);
    return () => {
      clearInterval(timer);
    };
  }, [active, interval]);
  return now;
}
