import { useEffect, useState } from 'react';

/** 按 `nextRetryAt` 驱动的真实 1s 重连倒计时（秒）。 */
export function useRetryCountdown(
  nextRetryAt: number | null,
  fallbackMs: number | null,
): number {
  const compute = () => {
    if (nextRetryAt !== null) {
      return Math.max(0, Math.ceil((nextRetryAt - Date.now()) / 1000));
    }
    return Math.round((fallbackMs ?? 0) / 1000);
  };

  const [seconds, setSeconds] = useState(compute);

  useEffect(() => {
    setSeconds(compute());
    if (nextRetryAt === null) return;
    const timer = setInterval(() => {
      setSeconds(Math.max(0, Math.ceil((nextRetryAt - Date.now()) / 1000)));
    }, 1000);
    return () => {
      clearInterval(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nextRetryAt, fallbackMs]);

  return seconds;
}
