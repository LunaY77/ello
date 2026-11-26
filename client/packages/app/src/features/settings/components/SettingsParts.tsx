import type { ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { cn } from '@/utils/cn';

/** 设置里一页的外框：标题、一句说明、内容。 */
export function Page({
  title,
  intro,
  children,
}: {
  title: string;
  intro?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-5 text-sm">
      <header className="flex flex-col gap-1">
        <h2 className="text-base font-medium">{title}</h2>
        {intro && <p className="text-muted-foreground">{intro}</p>}
      </header>
      {children}
    </div>
  );
}

/** 一组“名称：值”。 */
export function Facts({ children }: { children: ReactNode }) {
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">{children}</dl>
  );
}

export function Fact({
  label,
  children,
  mono,
}: {
  label: string;
  children: ReactNode;
  mono?: boolean;
}) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd
        className={cn(
          'min-w-0 [overflow-wrap:anywhere]',
          mono && 'font-mono text-xs',
        )}
      >
        {children}
      </dd>
    </>
  );
}

/** “要改去哪里改”：这些页面都是只读的，每一页末尾用一句话告诉主人去哪里改。 */
export function WhereToChange({ children }: { children: ReactNode }) {
  return (
    <p className="rounded-lg border border-dashed border-border px-3 py-2 text-xs [overflow-wrap:anywhere] text-muted-foreground">
      {children}
    </p>
  );
}

/** 一页的读取状态：还没读到（骨架）、读取失败（重试）。读到内容时显示 children。 */
export function ReadGate({
  status,
  what,
  onRetry,
  children,
}: {
  status: 'idle' | 'loading' | 'ready' | 'error';
  what: string;
  onRetry: () => void;
  children: ReactNode;
}) {
  if (status === 'ready') return <>{children}</>;
  if (status === 'error')
    return (
      <div className="flex flex-col items-start gap-2">
        <p role="alert" className="text-destructive">
          读取{what}失败。
        </p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          重试
        </Button>
      </div>
    );
  return (
    <div className="flex flex-col gap-3" aria-hidden>
      {[0, 1, 2].map((index) => (
        <Skeleton
          key={index}
          className="h-12 animate-shimmer rounded-lg bg-muted"
        />
      ))}
    </div>
  );
}

/** 一块说明条：出错用 destructive，需要注意用 warning。 */
export function Callout({
  tone,
  title,
  children,
}: {
  tone: 'error' | 'warn';
  title: string;
  children: ReactNode;
}) {
  return (
    <div
      role={tone === 'error' ? 'alert' : undefined}
      className={cn(
        'flex min-w-0 flex-col gap-1 rounded-lg border px-3 py-2.5 [overflow-wrap:anywhere]',
        tone === 'error'
          ? 'border-destructive/40 text-destructive'
          : 'border-warning/40 text-warning',
      )}
    >
      <p className="font-medium">{title}</p>
      <div className="text-foreground">{children}</div>
    </div>
  );
}
