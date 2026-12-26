import { ChevronDown, ChevronUp, Info } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';

import {
  extractNodeText,
  matchesSettingsQuery,
  SettingsSearchContext,
  useSettingsSearch,
} from '../model/settings-search';

import { AsyncState } from '@/components/async-state';
import { CollapsibleRegion } from '@/components/motion';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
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
    <div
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
    </div>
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
  tooltip,
  control,
  searchText,
  children,
  className,
  'data-testid': testId,
}: {
  title: ReactNode;
  description?: ReactNode;
  tooltip?: ReactNode;
  control?: ReactNode;
  searchText?: string;
  children?: ReactNode;
  className?: string;
  'data-testid'?: string;
}) {
  const { query, sectionMatched } = useSettingsSearch();
  const { pick } = useI18n();

  if (
    query.trim().length > 0 &&
    !sectionMatched &&
    !matchesSettingsQuery(
      query,
      extractNodeText(title),
      extractNodeText(description),
      extractNodeText(tooltip),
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
      <div className="min-w-[96px] flex-1">
        <div className="inline-flex items-center gap-1.5 text-sm font-medium text-foreground">
          <span>{title}</span>
          {tooltip ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={pick({ zh: '详细说明', en: 'Details' })}
                  className="inline-flex size-4 shrink-0 items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Info aria-hidden="true" className="size-3" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="top" className="max-w-64">
                {tooltip}
              </TooltipContent>
            </Tooltip>
          ) : null}
        </div>
        {description && (
          <div className="mt-0.5 text-xs text-muted-foreground">
            {description}
          </div>
        )}
      </div>
      {control && (
        <div className="flex max-w-full min-w-0 shrink-0 items-center gap-2">
          {control}
        </div>
      )}
      {children}
    </div>
  );
}

/** 设置里一页的外框：标题、一句说明、内容（供设置分区复用）。 */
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

export type SettingsStatusTone = 'ready' | 'neutral' | 'error';

/**
 * C31 统一 3 档中性状态微标（零花哨大色块）：
 * - `ready`：6px `--success` 微点 + `text-foreground`
 * - `neutral`：6px `bg-muted-foreground/60` + `text-muted-foreground`
 * - `error`：6px `--destructive` 微点 + `text-[var(--destructive)]`
 */
export function SettingsStatusBadge({
  tone,
  children,
  className,
}: {
  tone: SettingsStatusTone;
  children: ReactNode;
  className?: string;
}) {
  return (
    <span
      data-slot="settings-status-badge"
      data-tone={tone}
      className={cn(
        'inline-flex h-5 shrink-0 items-center gap-1.5 rounded-[5px] bg-muted/60 px-1.5 text-[11px] font-medium whitespace-nowrap',
        tone === 'ready' && 'text-foreground',
        tone === 'neutral' && 'text-muted-foreground',
        tone === 'error' && 'text-[var(--destructive)]',
        className,
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          'size-1.5 shrink-0 rounded-full',
          tone === 'ready' && 'bg-[var(--success)]',
          tone === 'neutral' && 'bg-muted-foreground/60',
          tone === 'error' && 'bg-[var(--destructive)]',
        )}
      />
      <span>{children}</span>
    </span>
  );
}

/**
 * C31 长列表超 5 行平滑截断原语：
 * 使用 `ResizeObserver`（首行 `width === 0 || height === 0` 早退防 `w-0 inert` 抖动），
 * 默认展示前 `limit`（5）行，超出部分通过底端轻按钮展开或收起。
 */
export function CollapsibleSettingsList<T>({
  items,
  limit = 5,
  getKey,
  getItemAriaLabel,
  renderItem,
  ariaLabel,
  expandLabel,
  collapseLabel,
  testIdPrefix,
}: {
  items: readonly T[];
  limit?: number;
  getKey: (item: T, index: number) => string;
  getItemAriaLabel?: (item: T, index: number) => string | undefined;
  renderItem: (item: T, index: number) => ReactNode;
  ariaLabel: string;
  expandLabel?: (remaining: number) => string;
  collapseLabel?: string;
  testIdPrefix?: string;
}) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const [measuredHeight, setMeasuredHeight] = useState<number | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);

  const hasOverflow = items.length > limit;
  const visibleItems = hasOverflow ? items.slice(0, limit) : items;
  const overflowItems = hasOverflow ? items.slice(limit) : [];
  const remaining = overflowItems.length;

  useEffect(() => {
    const node = contentRef.current;
    if (!node || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const { width, height } = entry.contentRect;
      if (width === 0 || height === 0) return;
      setMeasuredHeight(Math.round(height));
    });
    observer.observe(node);
    return () => {
      observer.disconnect();
    };
  }, []);

  return (
    <div
      data-slot="collapsible-settings-list"
      data-measured-height={measuredHeight ?? undefined}
      className="flex flex-col"
    >
      <div ref={contentRef} className="overflow-hidden">
        <ul
          aria-label={ariaLabel}
          className="divide-y divide-border/70"
          data-testid={testIdPrefix ? `${testIdPrefix}-list` : undefined}
        >
          {visibleItems.map((item, index) => (
            <li
              key={getKey(item, index)}
              aria-label={getItemAriaLabel?.(item, index)}
            >
              {renderItem(item, index)}
            </li>
          ))}
        </ul>
        {hasOverflow && (
          /* 溢出项独立置入单个 CollapsibleRegion（收起态 0fr 且卸载子节点，彻底杜绝 divide-y border-bottom 堆叠灰块） */
          <CollapsibleRegion
            open={expanded}
            slot="settings-overflow-region"
            testId={testIdPrefix ? `${testIdPrefix}-overflow` : undefined}
          >
            <ul
              aria-label={`${ariaLabel} (more)`}
              className="divide-y divide-border/70 border-t border-border/70"
            >
              {overflowItems.map((item, overflowIndex) => {
                const index = limit + overflowIndex;
                return (
                  <li
                    key={getKey(item, index)}
                    aria-label={getItemAriaLabel?.(item, index)}
                  >
                    {renderItem(item, index)}
                  </li>
                );
              })}
            </ul>
          </CollapsibleRegion>
        )}
      </div>
      {hasOverflow && (
        <div className="flex items-center justify-center border-t border-border/70 px-4 py-1.5">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-expanded={expanded}
            data-testid={testIdPrefix ? `${testIdPrefix}-toggle` : undefined}
            className="h-7 gap-1 text-[12px] text-muted-foreground hover:text-foreground"
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
          >
            {expanded ? (
              <>
                <ChevronUp aria-hidden="true" className="size-3.5" />
                <span>
                  {collapseLabel ?? pick({ zh: '收起', en: 'Collapse' })}
                </span>
              </>
            ) : (
              <>
                <ChevronDown aria-hidden="true" className="size-3.5" />
                <span>
                  {expandLabel
                    ? expandLabel(remaining)
                    : pick({
                        zh: `展开其余 ${remaining} 项`,
                        en:
                          remaining === 1
                            ? 'Show 1 more'
                            : `Show ${remaining} more`,
                      })}
                </span>
              </>
            )}
          </Button>
        </div>
      )}
    </div>
  );
}

/** C31 内联可行动报错条：附带 Batch 1 宽锁防抖动 `Button loading` 重试动作。 */
export function SettingsInlineError({
  message,
  detail,
  retrying = false,
  retryLabel,
  onRetry,
  className,
}: {
  message: string;
  detail?: string;
  retrying?: boolean;
  retryLabel?: string;
  onRetry?: () => void;
  className?: string;
}) {
  const { pick } = useI18n();
  const resolvedRetryLabel = retryLabel ?? pick({ zh: '重试', en: 'Retry' });
  return (
    <div
      role="alert"
      data-slot="settings-inline-error"
      className={cn(
        'flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-[12px]',
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <p className="font-medium text-[var(--destructive)]">{message}</p>
        {detail && (
          <p className="mt-0.5 text-[11px] [overflow-wrap:anywhere] text-muted-foreground">
            {detail}
          </p>
        )}
      </div>
      {onRetry && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          loading={retrying}
          onClick={onRetry}
        >
          {resolvedRetryLabel}
        </Button>
      )}
    </div>
  );
}
