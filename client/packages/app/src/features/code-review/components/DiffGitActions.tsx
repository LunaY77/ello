import { Check, GitCommitHorizontal, GitMerge } from 'lucide-react';
import { useId, useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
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
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

export interface DiffGitActionsProps {
  stagedCount: number;
  totalCount: number;
  allStaged: boolean;
  onToggleStageAll: () => void;
  onCommit: (message: string) => Promise<void> | void;
  onMerge: (
    targetBranch: string,
    stripAiCoAuthors: boolean,
  ) => Promise<void> | void;
}

const TARGET_BRANCHES = ['dev', 'main', 'master'] as const;

/** Diff 顶栏的 Git 操作弹层：支持全选暂存、校验提交信息与合并分支（统一使用 Batch 1 ui/select，默认勾选剥离 AI Co-Authored-By）。 */
export function DiffGitActions({
  stagedCount,
  totalCount,
  allStaged,
  onToggleStageAll,
  onCommit,
  onMerge,
}: DiffGitActionsProps) {
  const { t } = useI18n();
  const baseId = useId();
  const commitMsgId = `${baseId}-commit-msg`;
  const mergeTargetId = `${baseId}-merge-target`;
  const [open, setOpen] = useState(false);
  const [commitMessage, setCommitMessage] = useState('');
  const [commitTouched, setCommitTouched] = useState(false);
  const [targetBranch, setTargetBranch] = useState<string>('dev');
  /** 契约默认勾选：合并时剥离 Agent 生成的 Co-Authored-By 署名行。 */
  const [stripAiCoAuthors, setStripAiCoAuthors] = useState(true);
  const [busy, setBusy] = useState(false);

  const commitError =
    commitTouched && !commitMessage.trim() ? t('diff.commitMsgReq') : null;

  const handleCommit = async (event: React.SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!commitMessage.trim()) {
      setCommitTouched(true);
      return;
    }
    if (busy) return;
    const count = stagedCount > 0 ? stagedCount : totalCount;
    setBusy(true);
    try {
      await onCommit(commitMessage.trim());
      toast.success(t('diff.committedToast', { n: count }));
      setCommitMessage('');
      setCommitTouched(false);
      setOpen(false);
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setBusy(false);
    }
  };

  const handleMerge = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await onMerge(targetBranch, stripAiCoAuthors);
      toast.success(
        t('diff.mergedToast', {
          branch: targetBranch,
          stripped: stripAiCoAuthors
            ? t('diff.coAuthorStripped')
            : t('diff.coAuthorKept'),
        }),
      );
      setOpen(false);
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={totalCount === 0}
          className="gap-1.5"
        >
          <GitCommitHorizontal aria-hidden className="size-3.5" />
          <span>{t('diff.gitActions')}</span>
          {stagedCount > 0 ? (
            <span className="rounded-full bg-primary/15 px-1.5 font-mono text-2xs text-primary tabular-nums">
              {stagedCount}
            </span>
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-3.5">
        <div className="grid gap-3.5">
          {/* Stage summary + Commit form */}
          <form
            onSubmit={(event) => {
              void handleCommit(event);
            }}
            className="grid gap-2"
          >
            <div className="flex items-center justify-between gap-2">
              <Label
                htmlFor={commitMsgId}
                className="text-xs font-semibold text-foreground"
              >
                {t('diff.commitTitle')}
              </Label>
              <button
                type="button"
                disabled={busy}
                onClick={onToggleStageAll}
                className="text-2xs text-link underline-offset-2 hover:underline"
              >
                {allStaged ? t('diff.unstage') : t('diff.stageAll')} (
                {stagedCount}/{totalCount})
              </button>
            </div>
            <Input
              id={commitMsgId}
              value={commitMessage}
              onChange={(event) => {
                setCommitMessage(event.target.value);
                if (event.target.value.trim()) setCommitTouched(false);
              }}
              onBlur={() => {
                setCommitTouched(true);
              }}
              aria-invalid={Boolean(commitError)}
              placeholder={t('diff.commitPh')}
              className="h-8 text-xs"
            />
            {commitError ? (
              <p role="alert" className="text-2xs text-destructive">
                {commitError}
              </p>
            ) : null}
            <Button
              type="submit"
              size="xs"
              loading={busy}
              disabled={!commitMessage.trim() || totalCount === 0}
              className="w-full"
            >
              <GitCommitHorizontal aria-hidden className="size-3.5" />
              <span>{t('diff.commitBtn')}</span>
            </Button>
          </form>

          {/* Merge section with Strip AI Co-Authored-By default checked */}
          <div className="grid gap-2 border-t border-border pt-3">
            <div className="flex items-center justify-between gap-2">
              <Label
                htmlFor={mergeTargetId}
                className="text-xs font-semibold text-foreground"
              >
                {t('diff.mergeTitle')}
              </Label>
              <Select value={targetBranch} onValueChange={setTargetBranch}>
                <SelectTrigger
                  id={mergeTargetId}
                  size="sm"
                  aria-label={t('diff.mergeTarget')}
                  className="w-28 font-mono"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TARGET_BRANCHES.map((branch) => (
                    <SelectItem
                      key={branch}
                      value={branch}
                      className="font-mono text-xs"
                    >
                      {branch}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <button
              type="button"
              role="checkbox"
              aria-checked={stripAiCoAuthors}
              onClick={() => {
                setStripAiCoAuthors((prev) => !prev);
              }}
              className="flex items-start gap-2 rounded-md px-1 py-1 text-left text-xs text-foreground transition-colors hover:bg-accent/60 focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span
                className={cn(
                  'mt-0.5 grid size-4 shrink-0 place-items-center rounded-[4px] border transition-colors',
                  stripAiCoAuthors
                    ? 'border-transparent bg-primary text-primary-foreground'
                    : 'border-muted-foreground/60 bg-transparent text-transparent',
                )}
              >
                <Check aria-hidden className="size-3 stroke-[2.5]" />
              </span>
              <span className="leading-snug">{t('diff.stripCoAuthors')}</span>
            </button>

            <Button
              type="button"
              variant="secondary"
              size="xs"
              loading={busy}
              onClick={() => {
                void handleMerge();
              }}
              className="w-full"
            >
              <GitMerge aria-hidden className="size-3.5" />
              <span>{t('diff.mergeBtn', { branch: targetBranch })}</span>
            </Button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
