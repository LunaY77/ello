import type { ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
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
  if (!hasContent && status === 'loading')
    return (
      <div className="flex flex-col gap-3 pt-2" aria-hidden>
        {[0, 1, 2].map((index) => (
          <Skeleton
            key={index}
            className="h-12 animate-shimmer rounded-lg bg-muted"
          />
        ))}
      </div>
    );
  if (!hasContent && status === 'error')
    return (
      <div className="flex flex-col items-start gap-2 pt-2 text-sm">
        <p role="alert" className="text-destructive">
          读取{what}失败{error ? `：${error.text}` : ''}
          {error?.code && (
            <span className="ml-2 font-mono text-2xs text-muted-foreground">
              {error.code}
            </span>
          )}
        </p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          重试
        </Button>
      </div>
    );
  return <>{children}</>;
}
