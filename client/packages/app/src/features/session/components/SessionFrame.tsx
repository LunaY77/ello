import type { ReactNode } from 'react';

import { Skeleton } from '@/components/ui/skeleton';

/** 主区的纵向结构：可选页头、连接横幅、对话内容。 */
export function SessionFrame({
  header,
  banner,
  children,
}: {
  header?: ReactNode;
  banner?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      {header ?? null}
      {banner}
      {children}
    </div>
  );
}

/** 加载超过 300ms 才显示：4 行左右交替的骨架。 */
export function TranscriptSkeleton() {
  return (
    <div
      aria-hidden
      className="mx-auto flex w-full max-w-[calc(720rem/14+48rem/14)] flex-1 flex-col gap-6 px-6 pt-8"
    >
      {[0, 1, 2, 3].map((index) => (
        <div
          key={index}
          className={index % 2 ? 'flex flex-col gap-2' : 'flex justify-end'}
        >
          {index % 2 ? (
            <>
              <Skeleton className="h-4 w-11/12 animate-shimmer bg-muted" />
              <Skeleton className="h-4 w-2/3 animate-shimmer bg-muted" />
            </>
          ) : (
            <Skeleton className="h-9 w-1/3 animate-shimmer rounded-xl bg-muted" />
          )}
        </div>
      ))}
    </div>
  );
}
