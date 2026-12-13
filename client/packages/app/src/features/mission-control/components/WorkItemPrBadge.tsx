import {
  AlertTriangle,
  Check,
  Clock,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  MessageSquare,
  X,
} from 'lucide-react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { GitHubLinkSnapshotView } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface WorkItemPrBadgeProps {
  snapshot: GitHubLinkSnapshotView;
  /** 紧凑模式用于 Mission Control 列表行或详情页 Link Pill 内部嵌入。 */
  compact?: boolean;
  className?: string;
}

/**
 * 实时 GitHub PR 状态/合并/CI 徽标组件：
 * 全程使用语义 CSS Token（零硬编码颜色字面量、零大面积琥珀底色、高度 `<= 18px`），
 * 供 `WorkItemRow` 与 `ItemDetailView` 零额外请求直接渲染。
 */
export function WorkItemPrBadge({
  snapshot,
  compact = false,
  className,
}: WorkItemPrBadgeProps) {
  const { pick } = useI18n();

  const stateLabel =
    snapshot.state === 'merged'
      ? 'MERGED'
      : snapshot.state === 'closed'
        ? 'CLOSED'
        : snapshot.state === 'draft'
          ? 'DRAFT'
          : 'OPEN';

  const stateTone =
    snapshot.state === 'merged'
      ? 'bg-primary/12 text-primary border-primary/25'
      : snapshot.state === 'closed'
        ? 'bg-secondary text-muted-foreground border-border'
        : snapshot.state === 'draft'
          ? 'bg-secondary text-muted-foreground border-border'
          : 'bg-diff-add-bg text-diff-add-fg border-border';

  const showConflict =
    snapshot.state === 'open' && snapshot.mergeable === 'conflicted';
  const showMergeable =
    !compact && snapshot.state === 'open' && snapshot.mergeable === 'mergeable';

  const ciTone =
    snapshot.ci_status === 'passed'
      ? 'text-diff-add-fg'
      : snapshot.ci_status === 'failed'
        ? 'text-destructive'
        : 'text-muted-foreground';

  const ciLabel =
    snapshot.ci_status === 'passed' ||
    snapshot.ci_status === 'failed' ||
    snapshot.ci_status === 'pending'
      ? 'CI'
      : null;

  const ciAriaLabel =
    snapshot.ci_status === 'passed'
      ? 'CI passed'
      : snapshot.ci_status === 'failed'
        ? 'CI failed'
        : snapshot.ci_status === 'pending'
          ? 'CI pending'
          : undefined;

  const tooltipText = [
    `${snapshot.owner}/${snapshot.repo}#${snapshot.number}`,
    snapshot.title,
    snapshot.ci_summary,
    showConflict
      ? pick({ zh: '存在合并冲突', en: 'Merge conflicts detected' })
      : null,
    snapshot.unresolved_threads > 0
      ? pick({
          zh: `${snapshot.unresolved_threads} 条未解决审阅`,
          en: `${snapshot.unresolved_threads} unresolved review(s)`,
        })
      : null,
  ]
    .filter(Boolean)
    .join(' · ');

  const StateIcon =
    snapshot.state === 'merged'
      ? GitMerge
      : snapshot.state === 'closed'
        ? GitPullRequestClosed
        : GitPullRequest;

  const badge = (
    <span
      data-slot="work-item-pr-badge"
      data-pr-state={snapshot.state}
      data-ci-status={snapshot.ci_status}
      data-mergeable={snapshot.mergeable}
      className={cn(
        'inline-flex h-[18px] max-w-[220px] shrink-0 items-center gap-1 rounded-[4px] border px-1.5 font-mono text-[10.5px] leading-none tabular-nums',
        stateTone,
        className,
      )}
    >
      <StateIcon aria-hidden="true" className="size-2.5 shrink-0" />
      <span className="truncate">#{snapshot.number}</span>
      {!compact && <span className="shrink-0">{stateLabel}</span>}

      {showConflict && (
        <span
          data-slot="pr-conflict-chip"
          className="inline-flex shrink-0 items-center gap-0.5 font-semibold text-destructive"
        >
          <AlertTriangle aria-hidden="true" className="size-2.5 shrink-0" />
          <span>CONFLICT</span>
        </span>
      )}

      {showMergeable && (
        <span className="shrink-0 text-diff-add-fg">MERGEABLE</span>
      )}

      {ciLabel &&
        snapshot.state !== 'merged' &&
        snapshot.state !== 'closed' && (
          <span
            data-slot="pr-ci-chip"
            aria-label={ciAriaLabel}
            className={cn('inline-flex shrink-0 items-center gap-0.5', ciTone)}
          >
            {snapshot.ci_status === 'passed' ? (
              <Check aria-hidden="true" className="size-2.5 shrink-0" />
            ) : snapshot.ci_status === 'failed' ? (
              <X aria-hidden="true" className="size-2.5 shrink-0" />
            ) : (
              <Clock aria-hidden="true" className="size-2.5 shrink-0" />
            )}
            <span>{ciLabel}</span>
          </span>
        )}

      {snapshot.unresolved_threads > 0 && (
        <span
          data-slot="pr-threads-chip"
          className="inline-flex shrink-0 items-center gap-0.5 text-muted-foreground"
        >
          <MessageSquare aria-hidden="true" className="size-2.5 shrink-0" />
          <span>{snapshot.unresolved_threads}</span>
        </span>
      )}
    </span>
  );

  return (
    <Tooltip>
      <TooltipTrigger asChild>{badge}</TooltipTrigger>
      <TooltipContent side="top" className="max-w-[320px] break-words">
        {tooltipText}
      </TooltipContent>
    </Tooltip>
  );
}
