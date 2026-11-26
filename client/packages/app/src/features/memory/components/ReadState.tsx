import type { ReactNode } from 'react';

import { AsyncState } from '@/components/async-state';
import type { ErrorView } from '@/lib/errors';

/**
 * 一次读取的三种没有内容的状态：还没读到（骨架）、读取失败（原因加重试）。有内容可显示时给 `ready`。
 * 已有内容时重读失败不遮住内容，由调用方决定。
 */
export function ReadState({
  status,
  hasContent,
  what,
  error,
  onRetry,
  children,
}: {
  status: 'loading' | 'ready' | 'error';
  hasContent: boolean;
  /** 读取失败时的主语，例如“记忆”。 */
  what: string;
  error: ErrorView | null;
  onRetry: () => void;
  children: ReactNode;
}) {
  return (
    <AsyncState
      status={status}
      hasContent={hasContent}
      what={what}
      error={error}
      onRetry={onRetry}
    >
      {children}
    </AsyncState>
  );
}
