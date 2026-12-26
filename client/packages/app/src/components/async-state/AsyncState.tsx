import type { ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useI18n } from '@/hooks/use-i18n';
import type { ErrorView } from '@/lib/errors';
import { cn } from '@/utils/cn';

export type AsyncStatus = 'idle' | 'loading' | 'ready' | 'error';

interface AsyncStateProps {
  status: AsyncStatus;
  hasContent: boolean;
  /** 读取失败时的主语，例如“运行”“记忆”“设置”。 */
  what: string;
  error?: ErrorView | null;
  onRetry: () => void;
  /** 内容为空且状态为 ready 时展示；不传则仍渲染 children。 */
  empty?: ReactNode;
  skeletonCount?: number;
  skeletonClassName?: string;
  className?: string;
  children: ReactNode;
}

/**
 * 统一的异步读取状态壳：无内容加载中显示骨架，无内容出错显示原因、错误码与重试，
 * 无内容就绪显示 empty，已有内容时重读失败不遮挡现有内容。
 */
export function AsyncState({
  status,
  hasContent,
  what,
  error,
  onRetry,
  empty,
  skeletonCount = 3,
  skeletonClassName = 'h-12',
  className,
  children,
}: AsyncStateProps) {
  const { pick } = useI18n();
  if (!hasContent && (status === 'loading' || status === 'idle')) {
    return (
      <div className={cn('flex flex-col gap-3 pt-2', className)} aria-hidden>
        {Array.from({ length: skeletonCount }, (_, index) => (
          <Skeleton
            key={index}
            className={cn(
              'animate-shimmer rounded-lg bg-muted',
              skeletonClassName,
            )}
          />
        ))}
      </div>
    );
  }
  if (!hasContent && status === 'error') {
    const showRetry = error?.retryable !== false;
    return (
      <div
        className={cn(
          'flex flex-col items-start gap-2 pt-2 text-sm',
          className,
        )}
      >
        <p role="alert" className="text-destructive">
          {error
            ? pick({
                zh: `读取${what}失败：${error.text}`,
                en: `Failed to load ${what}: ${error.text}`,
              })
            : pick({
                zh: `读取${what}失败。`,
                en: `Failed to load ${what}.`,
              })}
          {error?.code && (
            <span className="ml-2 font-mono text-2xs text-muted-foreground">
              {error.code}
            </span>
          )}
        </p>
        {showRetry && (
          <Button variant="outline" size="sm" onClick={onRetry}>
            {pick({ zh: '重试', en: 'Retry' })}
          </Button>
        )}
      </div>
    );
  }
  if (!hasContent && empty !== undefined) {
    return (
      <div className={cn('pt-6 text-sm text-muted-foreground', className)}>
        {empty}
      </div>
    );
  }
  return <>{children}</>;
}
