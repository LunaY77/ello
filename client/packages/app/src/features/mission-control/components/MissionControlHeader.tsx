import { Filter, Plus, Search, X } from 'lucide-react';
import type { RefObject } from 'react';

import type { MissionControlScope } from '../model/work-item-helpers';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface MissionControlHeaderProps {
  activeCount: number;
  searchText: string;
  onSearchChange: (next: string) => void;
  ownerBotId: string | null;
  onOwnerBotChange: (botId: string | null) => void;
  scope: MissionControlScope;
  onScopeChange: (scope: MissionControlScope) => void;
  bots: Bot[];
  compactHeader: boolean;
  filterPopoverOpen: boolean;
  onFilterPopoverOpenChange: (open: boolean) => void;
  searchInputRef: RefObject<HTMLInputElement | null>;
  popoverSearchInputRef: RefObject<HTMLInputElement | null>;
  onOpenCreate: () => void;
}

const ALL_BOTS_VALUE = '__all__';

/**
 * 单层 36px 顶部页头与筛选栏（经 Batch 2 `PageHeader` 槽位直接挂载 Top Chrome Main Zone）：
 * - 左：标题 "Mission Control" + 活跃总数微标；
 * - 中：`flex-1 min-w-[24px] h-full app-drag-region` 窗口拖拽区；
 * - 右：全部交互控件显式 `app-no-drag` 且统一 `h-7 (28px)`；`<900px` 收敛为单枚 `Filter` Popover 钮。
 */
export function MissionControlHeader({
  activeCount,
  searchText,
  onSearchChange,
  ownerBotId,
  onOwnerBotChange,
  scope,
  onScopeChange,
  bots,
  compactHeader,
  filterPopoverOpen,
  onFilterPopoverOpenChange,
  searchInputRef,
  popoverSearchInputRef,
  onOpenCreate,
}: MissionControlHeaderProps) {
  const { t } = useI18n();
  const hasActiveFilters =
    searchText.trim().length > 0 || ownerBotId !== null || scope === 'all';

  const botSelect = (
    <Select
      value={ownerBotId ?? ALL_BOTS_VALUE}
      onValueChange={(val) => {
        onOwnerBotChange(val === ALL_BOTS_VALUE ? null : val);
      }}
    >
      <SelectTrigger
        size="sm"
        aria-label={t('mc.allBots')}
        data-testid="mc-bot-filter"
        className="h-7 max-w-[152px] min-w-[104px]"
      >
        <SelectValue placeholder={t('mc.allBots')} />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={ALL_BOTS_VALUE}>{t('mc.allBots')}</SelectItem>
        {bots.map((bot) => (
          <SelectItem key={bot.id} value={bot.id}>
            @{bot.handle}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );

  const scopeToggle = (
    <div
      role="group"
      aria-label="Status scope"
      data-testid="mc-scope-toggle"
      className="inline-flex h-7 items-center rounded-[6px] border border-border bg-muted/50 p-0.5 text-[12px]"
    >
      <button
        type="button"
        aria-pressed={scope === 'active'}
        onClick={() => {
          onScopeChange('active');
        }}
        className={cn(
          'h-full rounded-[4px] px-2 font-medium transition-colors',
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
          'h-full rounded-[4px] px-2 font-medium transition-colors',
          scope === 'all'
            ? 'bg-background text-foreground shadow-2xs'
            : 'text-muted-foreground hover:text-foreground',
        )}
      >
        {t('mc.filterAll')}
      </button>
    </div>
  );

  return (
    <PageHeader>
      <div className="flex h-full min-w-0 flex-1 items-center gap-2">
        {/* 左侧标题与活跃总数微标 */}
        <div className="flex shrink-0 items-center gap-2">
          <h1 className="text-[13px] font-medium text-foreground">
            {t('mc.title')}
          </h1>
          <span
            data-testid="mc-active-count"
            className="font-mono text-[11px] text-muted-foreground tabular-nums"
          >
            {activeCount}
          </span>
        </div>

        {/* 中部窗口拖拽区：保证 macOS 窗口任意宽度下可顺畅拖动 */}
        <div
          data-slot="mc-drag-spacer"
          className="app-drag-region h-full min-w-[24px] flex-1"
        />

        {/* 右侧筛选与动作组：全部 no-drag 且统一 h-7 (28px) */}
        <div className="app-no-drag flex shrink-0 items-center gap-1.5">
          {compactHeader ? (
            <Popover
              open={filterPopoverOpen}
              onOpenChange={onFilterPopoverOpenChange}
            >
              <PopoverTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="mc-filter-popover-trigger"
                  className="relative h-7 gap-1.5 px-2 text-[12px]"
                >
                  <Filter aria-hidden="true" className="size-3.5" />
                  <span>{t('mc.filterButton')}</span>
                  {hasActiveFilters && (
                    <span
                      data-slot="mc-filter-active-dot"
                      aria-hidden="true"
                      className="size-1.5 rounded-full bg-warning-dot"
                    />
                  )}
                </Button>
              </PopoverTrigger>
              <PopoverContent
                align="end"
                className="flex w-[260px] flex-col gap-2.5 p-3"
              >
                <div className="relative flex items-center">
                  <Search
                    aria-hidden="true"
                    className="pointer-events-none absolute left-2 size-3.5 text-muted-foreground"
                  />
                  <input
                    ref={popoverSearchInputRef}
                    type="search"
                    value={searchText}
                    onChange={(event) => {
                      onSearchChange(event.target.value);
                    }}
                    placeholder={t('mc.searchPlaceholder')}
                    aria-label={t('mc.searchPlaceholder')}
                    data-testid="mc-popover-search-input"
                    className="h-7 w-full rounded-[6px] border border-border bg-background pr-6 pl-7 text-[12px] text-foreground transition-colors outline-none placeholder:text-muted-foreground hover:border-[var(--input)] focus-visible:border-[var(--ring)] focus-visible:ring-1 focus-visible:ring-ring"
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
                <div className="flex items-center justify-between gap-2">
                  {botSelect}
                  {scopeToggle}
                </div>
              </PopoverContent>
            </Popover>
          ) : (
            <>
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
                  className="h-7 w-[180px] rounded-[6px] border border-border bg-background pr-6 pl-7 text-[12px] text-foreground transition-colors outline-none placeholder:text-muted-foreground hover:border-[var(--input)] focus-visible:border-[var(--ring)] focus-visible:ring-1 focus-visible:ring-ring"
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
              {botSelect}
              {scopeToggle}
            </>
          )}

          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="mc-new-item-btn"
            onClick={onOpenCreate}
            className="h-7 gap-1 px-2 text-[12px]"
          >
            <Plus aria-hidden="true" className="size-3.5" />
            <span>{t('mc.newItem')}</span>
          </Button>
        </div>
      </div>
    </PageHeader>
  );
}
