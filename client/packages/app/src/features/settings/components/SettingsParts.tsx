import type { ReactNode } from 'react';

import {
  extractNodeText,
  matchesSettingsQuery,
  SettingsSearchContext,
  useSettingsSearch,
} from '../model/settings-search';

import { AsyncState } from '@/components/async-state';
import { cn } from '@/utils/cn';

export function SettingsSearchProvider({
  query,
  sectionMatched = false,
  children,
}: {
  query: string;
  sectionMatched?: boolean;
  children: ReactNode;
}) {
  return (
    <SettingsSearchContext.Provider value={{ query, sectionMatched }}>
      {children}
    </SettingsSearchContext.Provider>
  );
}

/** C29 标准分区页头（居中 720px 列顶部，可选右侧主操作）。 */
export function SettingsSectionHeader({
  title,
  description,
  actions,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <header
      className={cn(
        'flex flex-wrap items-start justify-between gap-3',
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <h2 className="text-[15px] font-semibold tracking-[-0.01em] text-foreground">
          {title}
        </h2>
        {description && (
          <p className="mt-0.5 text-[12px] text-muted-foreground">
            {description}
          </p>
        )}
      </div>
      {actions && (
        <div className="flex shrink-0 items-center gap-2">{actions}</div>
      )}
    </header>
  );
}

/**
 * C29 标准化设置分组卡片：
 * - 外置标题（`12px font-medium text-muted-foreground`）位于卡片外上方；
 * - 卡片容器仅作为唯一直接 `div` 子节点，挂 `[&:has(>div:empty)]:hidden` 在搜索零命中时自动隐藏整组。
 */
export function SettingsGroup({
  title,
  description,
  actions,
  children,
  className,
}: {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section
      data-slot="settings-group"
      className={cn('flex flex-col [&:has(>div:empty)]:hidden', className)}
    >
      {(title || actions) && (
        <header className="flex items-center justify-between gap-2 px-0.5 pb-1.5">
          {title ? (
            <h3 className="text-[12px] font-medium text-muted-foreground">
              {title}
            </h3>
          ) : (
            <span />
          )}
          {actions}
        </header>
      )}
      <div
        data-slot="settings-group-card"
        className="divide-y divide-border/70 rounded-[10px] border border-border bg-card shadow-none"
      >
        {children}
      </div>
      {description && (
        <p className="px-0.5 pt-1.5 text-[11px] text-muted-foreground">
          {description}
        </p>
      )}
    </section>
  );
}

/**
 * C29 标准设置行（`min-h-[44px] px-4 py-2.5`）：
 * 支持搜索关键词自动过滤；未命中时返回 `null`，配合 `SettingsGroup` 自动隐藏空组。
 */
export function SettingsRow({
  title,
  description,
  control,
  searchText,
  children,
  className,
  'data-testid': testId,
}: {
  title: ReactNode;
  description?: ReactNode;
  control?: ReactNode;
  searchText?: string;
  children?: ReactNode;
  className?: string;
  'data-testid'?: string;
}) {
  const { query, sectionMatched } = useSettingsSearch();

  if (
    query.trim().length > 0 &&
    !sectionMatched &&
    !matchesSettingsQuery(
      query,
      extractNodeText(title),
      extractNodeText(description),
      searchText,
    )
  ) {
    return null;
  }

  return (
    <div
      data-slot="settings-row"
      data-testid={testId}
      className={cn(
        'flex min-h-[44px] flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-2.5',
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <div className="text-[13px] font-medium text-foreground">{title}</div>
        {description && (
          <div className="mt-0.5 text-[12px] text-muted-foreground">
            {description}
          </div>
        )}
      </div>
      {control && (
        <div className="flex shrink-0 items-center gap-2">{control}</div>
      )}
      {children}
    </div>
  );
}

/** 设置里一页的外框：标题、一句说明、内容（供 Batch 10 尚未迁移的分区复用）。 */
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

/** “要改去哪里改”：这些页面都是只读的，每一页末尾用一句话告诉用户去哪里改。 */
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
  return (
    <AsyncState
      status={status}
      hasContent={status === 'ready'}
      what={what}
      onRetry={onRetry}
      className="pt-0"
    >
      {children}
    </AsyncState>
  );
}

/** 一块说明条：出错用 destructive，异常提醒用 warning。 */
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
