import {
  AlertCircle,
  Check,
  Clock,
  Code2,
  ExternalLink,
  X,
} from 'lucide-react';

import { baseName } from '../model/panel-helpers';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import {
  useBootstrapWorktrees,
  useWorktreeGitDiff,
  useWorktreePrs,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { PrStatus } from '@/lib/api';
import { useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface PrTabProps {
  prNumber?: string;
  worktreeId?: string | null;
}

function statusPillClass(status: PrStatus): string {
  switch (status) {
    case 'open':
      return 'bg-diff-add-bg text-diff-add-fg';
    case 'draft':
      return 'bg-muted text-muted-foreground';
    case 'merged':
      return 'bg-primary/15 text-primary';
    case 'closed':
      return 'bg-diff-del-bg text-diff-del-fg';
  }
}

function statusLabel(status: PrStatus): string {
  switch (status) {
    case 'open':
      return 'Open';
    case 'draft':
      return 'Draft';
    case 'merged':
      return 'Merged';
    case 'closed':
      return 'Closed';
  }
}

export function PrTab({ prNumber, worktreeId: worktreeIdProp }: PrTabProps) {
  const { t, pick } = useI18n();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const effectiveWorktreeId =
    worktreeIdProp ?? bootstrapWorktrees[0]?.id ?? null;

  const prsQuery = useWorktreePrs(effectiveWorktreeId);
  const diffQuery = useWorktreeGitDiff(effectiveWorktreeId, {
    include_hunks: false,
  });
  const openPanelTab = useWorkbenchActions().openPanelTab;

  const prs = prsQuery.data?.items ?? [];
  const pr =
    (prNumber
      ? prs.find((item) => String(item.number) === prNumber)
      : prs[0]) ??
    prs[0] ??
    null;
  const diffs = diffQuery.data?.files ?? [];
  const totalAdded = diffs.reduce((acc, item) => acc + item.added, 0);
  const totalDeleted = diffs.reduce((acc, item) => acc + item.deleted, 0);

  if (prsQuery.data && !prsQuery.data.available && prs.length === 0) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center text-sm text-muted-foreground">
        <AlertCircle aria-hidden className="size-5 opacity-70" />
        <p className="font-medium text-foreground">
          {pick({
            zh: '无法获取 Pull Requests',
            en: 'Pull Requests unavailable',
          })}
        </p>
        <p className="max-w-xs text-xs">
          {prsQuery.data.reason === 'gh_not_authenticated'
            ? pick({
                zh: '请先在本机完成 gh auth login 认证后刷新。',
                en: 'Authenticate with `gh auth login` and refresh.',
              })
            : prsQuery.data.reason === 'offline'
              ? pick({
                  zh: '当前处于离线状态，无法查询远端 PR。',
                  en: 'Offline — remote PR lookup is unavailable.',
                })
              : pick({
                  zh: '当前仓库远端暂不支持 PR 查询。',
                  en: 'PR lookup is not supported for this repository remote.',
                })}
        </p>
      </div>
    );
  }

  if (!pr) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
        {t('panel.noResults')}
      </div>
    );
  }

  const checks = pr.checks ?? [];
  const allChecksPassed =
    checks.length > 0 && checks.every((c) => c.status === 'passed');

  return (
    <div className="grid h-full content-start gap-3.5 overflow-y-auto overscroll-contain p-4">
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <span
            className={cn(
              'inline-flex items-center rounded-full px-2 py-0.5 text-2xs font-medium',
              statusPillClass(pr.status),
            )}
          >
            {statusLabel(pr.status)}
          </span>
          <span className="font-mono text-foreground">{`#${pr.number}`}</span>
          {pr.updated_at ? <RelativeTime value={pr.updated_at} /> : null}
          {pr.url ? (
            <a
              href={pr.url}
              target="_blank"
              rel="noreferrer"
              className="ml-auto inline-flex items-center gap-1 text-2xs text-link hover:underline"
            >
              <span>GitHub</span>
              <ExternalLink aria-hidden className="size-3" />
            </a>
          ) : null}
        </div>

        <h3 className="text-base leading-snug font-semibold text-foreground">
          {pr.title}
        </h3>

        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <code className="rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-foreground">
            {pr.head_branch}
          </code>
          <span aria-hidden>→</span>
          <code className="rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-foreground">
            {pr.base_branch}
          </code>
          <span className="font-mono text-diff-add-fg tabular-nums">
            +{totalAdded}
          </span>
          <span className="font-mono text-diff-del-fg tabular-nums">
            -{totalDeleted}
          </span>
        </div>
      </div>

      <section className="grid gap-2 rounded-lg border border-border bg-card px-3.5 py-3 shadow-sm">
        <h4 className="text-xs font-semibold text-muted-foreground">Checks</h4>
        {checks.map((check) => (
          <div
            key={check.name}
            className="flex items-center gap-2 text-sm text-foreground"
          >
            {check.status === 'passed' ? (
              <Check aria-hidden className="size-3.5 shrink-0 text-success" />
            ) : check.status === 'failed' ? (
              <X aria-hidden className="size-3.5 shrink-0 text-destructive" />
            ) : (
              <Clock aria-hidden className="size-3.5 shrink-0 text-warning" />
            )}
            {check.url ? (
              <a
                href={check.url}
                target="_blank"
                rel="noreferrer"
                className="min-w-0 truncate hover:underline"
              >
                {check.name}
              </a>
            ) : (
              <span className="min-w-0 truncate">{check.name}</span>
            )}
          </div>
        ))}
        {allChecksPassed ? (
          <div className="flex items-center gap-2 text-sm text-foreground">
            <Check aria-hidden className="size-3.5 shrink-0 text-success" />
            <span>{t('pr.checksPassed')}</span>
          </div>
        ) : null}
      </section>

      <section className="grid gap-1.5 rounded-lg border border-border bg-card px-3.5 py-3 shadow-sm">
        <h4 className="text-xs font-semibold text-muted-foreground">
          {t('panel.projectFiles')}
        </h4>
        <div className="grid gap-0.5">
          {diffs.map((fileDiff) => (
            <button
              key={fileDiff.path}
              type="button"
              onClick={() => {
                openPanelTab({
                  id: `file:${fileDiff.path}`,
                  kind: 'code',
                  file: fileDiff.path,
                });
              }}
              className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left text-sm transition-colors hover:bg-accent"
            >
              <Code2
                aria-hidden
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-foreground">
                {baseName(fileDiff.path)}
              </span>
              <span className="font-mono text-xs text-diff-add-fg tabular-nums">
                +{fileDiff.added}
              </span>
              <span className="font-mono text-xs text-diff-del-fg tabular-nums">
                -{fileDiff.deleted}
              </span>
            </button>
          ))}
        </div>
      </section>

      {pr.url ? (
        <div className="flex flex-wrap gap-2">
          <Button type="button" size="sm" asChild>
            <a
              href={`${pr.url.replace(/\/$/, '')}/files`}
              target="_blank"
              rel="noreferrer"
            >
              <ExternalLink aria-hidden className="size-4" />
              {t('pr.viewDiff')}
            </a>
          </Button>
        </div>
      ) : null}
    </div>
  );
}
