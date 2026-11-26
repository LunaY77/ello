import { useCallback, useEffect, useRef, type ReactNode } from 'react';
import { useBlocker } from 'react-router';

import { ConfirmDialog } from '@/components/confirm';

/**
 * 有没保存的修改时拦住离开：站内的跳转（侧栏、标签页、后退）弹确认，关闭或刷新页面用浏览器自己的提示。
 * `allow()` 在保存成功、马上要跳走之前调用，让这一次跳转放行。
 */
export function useLeaveGuard(dirty: boolean): {
  allow(): void;
  dialog: ReactNode;
} {
  const allowed = useRef(false);
  const proceeding = useRef(false);
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty &&
      !allowed.current &&
      currentLocation.pathname !== nextLocation.pathname,
  );
  useEffect(() => {
    if (blocker.state === 'unblocked') proceeding.current = false;
  }, [blocker.state]);
  useEffect(() => {
    if (!dirty) allowed.current = false;
  }, [dirty]);
  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
    };
    window.addEventListener('beforeunload', warn);
    return () => {
      window.removeEventListener('beforeunload', warn);
    };
  }, [dirty]);
  const allow = useCallback(() => {
    allowed.current = true;
  }, []);
  const dialog = (
    <ConfirmDialog
      open={blocker.state === 'blocked'}
      onOpenChange={(open) => {
        if (open || proceeding.current) return;
        if (blocker.state === 'blocked') blocker.reset();
      }}
      title="有修改还没保存"
      description="现在离开，你刚写的内容会丢掉。"
      confirmLabel="离开，不保存"
      destructive
      onConfirm={() => {
        proceeding.current = true;
        if (blocker.state === 'blocked') blocker.proceed();
        return Promise.resolve();
      }}
    />
  );
  return { allow, dialog };
}
