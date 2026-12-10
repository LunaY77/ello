import { Search, X } from 'lucide-react';
import type { RefObject } from 'react';

import type { MissionControlScope } from '../model/work-item-helpers';

import { PageHeader } from '@/components/layouts';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface MissionControlHeaderProps {
  activeCount: number;
  searchText: string;
  onSearchChange: (next: string) => void;
  scope: MissionControlScope;
  onScopeChange: (scope: MissionControlScope) => void;
  searchInputRef: RefObject<HTMLInputElement | null>;
}

/**
 * 单层极简顶栏（经 Batch 2 `PageHeader` 槽位挂载，严格去表单化：无 `+ New Item` 按钮）：
 * - 左：`Mission Control` + 实时计数（`{N} missions`）；
 * - 中：`flex-1 min-w-[24px] h-full app-drag-region` 窗口拖拽区；
 * - 右：搜索框（`搜索事项…`）+ `Active | All` 极简分段切换（全部 `app-no-drag`）。
 */
export function MissionControlHeader({
  activeCount,
  searchText,
  onSearchChange,
  scope,
  onScopeChange,
  searchInputRef,
}: MissionControlHeaderProps) {
  const { t, pick } = useI18n();

  return (
    <PageHeader>
      <div className="flex h-full min-w-0 flex-1 items-center gap-2">
        {/* Left: Title + live missions count */}
        <div className="flex shrink-0 items-center gap-2">
          <h1 className="text-[13px] font-semibold whitespace-nowrap text-foreground">
            {t('mc.title')}
          </h1>
          <span
            data-testid="mc-active-count"
            className="font-mono text-[11px] whitespace-nowrap text-muted-foreground tabular-nums"
          >
            {activeCount}{' '}
            {pick({
              zh: '项任务',
              en: activeCount === 1 ? 'mission' : 'missions',
            })}
          </span>
        </div>

        {/* Middle: Window drag spacer */}
        <div
          data-slot="mc-drag-spacer"
          className="app-drag-region h-full min-w-[24px] flex-1"
        />

        {/* Right: Search + Active | All segmented toggle (ZERO + New Item button) */}
        <div className="app-no-drag flex shrink-0 items-center gap-1.5">
          <div className="relative flex items-center">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute left-2 size-3.5 text-muted-foreground"
            />
            <input
              ref={searchInputRef}
              type="search"
              value={searchText}
              onChange={(event) => {
                onSearchChange(event.target.value);
              }}
              placeholder={t('mc.searchPlaceholder')}
              aria-label={t('mc.searchPlaceholder')}
              data-testid="mc-search-input"
              className="h-[26px] w-[156px] min-w-[84px] rounded-[6px] border border-border bg-background pr-6 pl-7 text-[12px] text-foreground transition-colors outline-none placeholder:text-muted-foreground hover:border-[var(--input)] focus-visible:border-[var(--ring)] focus-visible:ring-1 focus-visible:ring-ring"
            />
            {searchText && (
              <button
                type="button"
                aria-label={t('common.clearAll')}
                onClick={() => {
                  onSearchChange('');
                }}
                className="absolute right-1.5 inline-flex size-4 items-center justify-center rounded text-muted-foreground hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3" />
              </button>
            )}
          </div>

          <div
            role="group"
            aria-label={pick({ zh: '状态范围', en: 'Status scope' })}
            data-testid="mc-scope-toggle"
            className="inline-flex h-[26px] items-center rounded-[7px] border border-border bg-muted p-[2px] text-[11px]"
          >
            <button
              type="button"
              aria-pressed={scope === 'active'}
              onClick={() => {
                onScopeChange('active');
              }}
              className={cn(
                'h-[20px] rounded-[5px] px-2 font-medium transition-colors',
                scope === 'active'
                  ? 'bg-background text-foreground shadow-2xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t('mc.filterActive')}
            </button>
            <button
              type="button"
              aria-pressed={scope === 'all'}
              onClick={() => {
                onScopeChange('all');
              }}
              className={cn(
                'h-[20px] rounded-[5px] px-2 font-medium transition-colors',
                scope === 'all'
                  ? 'bg-background text-foreground shadow-2xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t('mc.filterAll')}
            </button>
          </div>
        </div>
      </div>
    </PageHeader>
  );
}
