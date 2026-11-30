import { Check, Code2, GitCompareArrows } from 'lucide-react';

import { baseName } from '../model/panel-helpers';

import { Button } from '@/components/ui/button';
import { useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useUiStore } from '@/store/ui';

export interface PrTabProps {
  prNumber?: string;
}

export function PrTab({ prNumber }: PrTabProps) {
  const { t, pick } = useI18n();
  const { data: workbench } = useWorkbench();
  const openPanelTab = useUiStore((s) => s.openPanelTab);

  const prs = workbench?.prs ?? [];
  const pr =
    (prNumber ? prs.find((item) => item.number === prNumber) : prs[0]) ??
    prs[0] ??
    null;
  const diffs = workbench?.diffs ?? [];
  const totalAdded = diffs.reduce((acc, item) => acc + item.added, 0);
  const totalDeleted = diffs.reduce((acc, item) => acc + item.deleted, 0);

  if (!pr) {
    return (
      <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
        {t('panel.noResults')}
      </div>
    );
  }

  return (
    <div className="grid h-full content-start gap-3.5 overflow-y-auto overscroll-contain p-4">
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <span className="inline-flex items-center rounded-full bg-diff-add-bg px-2 py-0.5 text-2xs font-medium text-diff-add-fg">
            {pr.status === 'merged' ? 'Merged' : 'Open'}
          </span>
          <span className="font-mono text-foreground">{`#${pr.number}`}</span>
          <span>@{pr.authorBot}</span>
        </div>

        <h3 className="text-base leading-snug font-semibold text-foreground">
          {pick(pr.title)}
        </h3>

        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <code className="rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-foreground">
            {pr.sourceBranch}
          </code>
          <span aria-hidden>→</span>
          <code className="rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-foreground">
            {pr.targetBranch}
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
        {pr.checks.map((check) => (
          <div
            key={check}
            className="flex items-center gap-2 text-sm text-foreground"
          >
            <Check aria-hidden className="size-3.5 shrink-0 text-success" />
            <span className="min-w-0 truncate">{check}</span>
          </div>
        ))}
        <div className="flex items-center gap-2 text-sm text-foreground">
          <Check aria-hidden className="size-3.5 shrink-0 text-success" />
          <span>{t('pr.checksPassed')}</span>
        </div>
      </section>

      <section className="grid gap-1.5 rounded-lg border border-border bg-card px-3.5 py-3 shadow-sm">
        <h4 className="text-xs font-semibold text-muted-foreground">
          {t('panel.projectFiles')}
        </h4>
        <div className="grid gap-0.5">
          {diffs.map((fileDiff) => (
            <button
              key={fileDiff.file}
              type="button"
              onClick={() => {
                openPanelTab({
                  id: `file:${fileDiff.file}`,
                  kind: 'code',
                  file: fileDiff.file,
                });
              }}
              className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left text-sm transition-colors hover:bg-accent"
            >
              <Code2
                aria-hidden
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-foreground">
                {baseName(fileDiff.file)}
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

      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          onClick={() => {
            openPanelTab({ id: 'diff', kind: 'diff' });
          }}
        >
          <GitCompareArrows aria-hidden className="size-4" />
          {t('pr.viewDiff')}
        </Button>
      </div>
    </div>
  );
}
