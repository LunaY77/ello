import { useEffect, useState } from 'react';

/** 超过 delay 才为 true：快速加载不闪骨架。 */
export function useDelayed(active: boolean, delay = 300): boolean {
  const [shown, setShown] = useState(false);
  useEffect(() => {
    if (!active) {
      setShown(false);
      return;
    }
    const timer = setTimeout(() => {
      setShown(true);
    }, delay);
    return () => {
      clearTimeout(timer);
    };
  }, [active, delay]);
  return shown && active;
}
