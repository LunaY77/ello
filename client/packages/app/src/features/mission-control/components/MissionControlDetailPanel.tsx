import { useQueryClient } from '@tanstack/react-query';
import { useCallback } from 'react';
import { useNavigate } from 'react-router';

import {
  invalidateWorkItemQueries,
  useWorkItemDetail,
} from '../model/work-item-queries';

import { Skeleton } from '@/components/ui/skeleton';
import { paths } from '@/config/paths';
import { queryKeys } from '@/features/connection';
import { ItemDetailView } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkItemStatus, WorkItemView } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

export interface MissionControlDetailPanelProps {
  itemId: string;
  /** 可选同步缓存（列表已持有的 WorkItemView，用于首帧即时渲染避免闪烁）。 */
  cachedItem?: WorkItemView | null;
  /** 查看子项时的父项标题、ID 与状态（供方案 B 元数据表 Parent 行）。 */
  parentItem?: { id: string; title: string; status?: WorkItemStatus } | null;
  canStepPrev: boolean;
  canStepNext: boolean;
  stepIndex: number;
  stepTotal: number;
  onStepPrev: () => void;
  onStepNext: () => void;
  onClose: () => void;
  onSelectItem: (itemId: string) => void;
  containerRef?: (el: HTMLElement | null) => void;
}

/**
 * Mission Control 右侧同层共享抽屉（100% 复用 Batch 7B 方案 A+ `ItemDetailView` 内核，杜绝双轨漂移）。
 */
export function MissionControlDetailPanel({
  itemId,
  cachedItem = null,
  parentItem = null,
  canStepPrev,
  canStepNext,
  stepIndex,
  stepTotal,
  onStepPrev,
  onStepNext,
  onClose,
  onSelectItem,
  containerRef,
}: MissionControlDetailPanelProps) {
  const { pick } = useI18n();
  const queryClient = useQueryClient();
  const navigate = useNavigate();

  const detailQuery = useWorkItemDetail(itemId);
  const resolvedItem = detailQuery.data ?? cachedItem;

  const handleItemUpdated = useCallback(() => {
    invalidateWorkItemQueries(queryClient, itemId);
  }, [itemId, queryClient]);

  const handleInboxResolved = useCallback(() => {
    invalidateWorkItemQueries(queryClient, itemId);
    void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
  }, [itemId, queryClient]);

  const handleOpenSession = useCallback(
    (targetItem: WorkItemView) => {
      const wb = getWorkbenchActions();
      wb.setPendingItemDetailId(targetItem.id);
      wb.setActiveTab('info');
      getPrefsActions().setRightPanelOpen(true);
      const sessionLink = (targetItem.links ?? []).find(
        (l) => l.link_kind === 'session' && Boolean(l.target_ref),
      );
      const targetSessionId = sessionLink?.target_ref ?? targetItem.session_id;
      if (targetSessionId) {
        void navigate(paths.session.getHref(targetSessionId));
      } else {
        void navigate(paths.bot.getHref(targetItem.owner_bot_id));
      }
    },
    [navigate],
  );

  if (!resolvedItem && detailQuery.isLoading) {
    return (
      <div
        ref={containerRef}
        data-testid="mc-detail-panel"
        className="flex h-full flex-col gap-3 bg-card p-4"
      >
        <Skeleton className="h-5 w-3/4" />
        <Skeleton className="h-4 w-1/2" />
        <Skeleton className="h-24 w-full" />
      </div>
    );
  }

  if (!resolvedItem) {
    return (
      <div
        ref={containerRef}
        data-testid="mc-detail-panel"
        className="flex h-full flex-col items-center justify-center bg-card p-6 text-center text-xs text-muted-foreground"
      >
        {pick({ zh: '未找到该工作项', en: 'Work item not found' })}
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      data-testid="mc-detail-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      <ItemDetailView
        key={resolvedItem.id}
        mode="drawer"
        item={resolvedItem}
        parentItem={parentItem}
        canStepPrev={canStepPrev}
        canStepNext={canStepNext}
        stepIndex={stepIndex}
        stepTotal={stepTotal}
        onBack={onClose}
        onStepPrev={onStepPrev}
        onStepNext={onStepNext}
        onItemUpdated={handleItemUpdated}
        onInboxResolved={handleInboxResolved}
        onSelectChildItem={(child) => {
          onSelectItem(child.id);
        }}
        onSelectParentItem={(parentId) => {
          onSelectItem(parentId);
        }}
        onOpenSession={handleOpenSession}
      />
    </div>
  );
}
