import { Check, GitBranch, FolderGit2 } from 'lucide-react';
import { useEffect, useState } from 'react';

import type {
  CreateWorktreesInput,
  NestedRepo,
} from '../model/workbench-worktrees';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchBot, WorkbenchProject } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface CreateWorktreeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  project: WorkbenchProject | null;
  repos: readonly NestedRepo[];
  bots: readonly WorkbenchBot[];
  onCreate: (input: CreateWorktreesInput) => void;
}

/** 多仓协调新建工作树弹窗：自动列出嵌套子仓供多选，支持指定基线分支与归属 Bot。 */
export function CreateWorktreeDialog({
  open,
  onOpenChange,
  project,
  repos,
  bots,
  onCreate,
}: CreateWorktreeDialogProps) {
  const { t, pick } = useI18n();
  const [selectedRepos, setSelectedRepos] = useState<string[]>([]);
  const [name, setName] = useState('');
  const [nameTouched, setNameTouched] = useState(false);
  const [baseBranch, setBaseBranch] = useState('dev');
  const [ownerBotId, setOwnerBotId] = useState<string>('');

  useEffect(() => {
    if (!open) return;
    setSelectedRepos(repos[0] ? [repos[0].relPath] : []);
    setName('');
    setNameTouched(false);
    setBaseBranch(repos[0]?.defaultBranch ?? 'dev');
    setOwnerBotId('');
  }, [open, repos]);

  if (!project) return null;

  const toggleRepo = (relPath: string) => {
    setSelectedRepos((prev) =>
      prev.includes(relPath)
        ? prev.filter((item) => item !== relPath)
        : [...prev, relPath],
    );
  };

  const nameError = nameTouched && !name.trim() ? t('wt.nameReq') : null;
  const reposError = selectedRepos.length === 0 ? t('wt.reposReq') : null;

  const handleSubmit = (event: React.SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!name.trim()) {
      setNameTouched(true);
      return;
    }
    if (selectedRepos.length === 0) return;
    onCreate({
      projectId: project.id,
      repos: selectedRepos,
      name: name.trim(),
      baseBranch: baseBranch.trim() || 'dev',
      ownerBotId: ownerBotId || null,
    });
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[460px]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base">
            <GitBranch aria-hidden className="size-4 text-primary" />
            <span>
              {t('wt.createTitle')} · {project.name}
            </span>
          </DialogTitle>
          <DialogDescription>{t('wt.createDesc')}</DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="grid gap-3.5">
          {/* Auto-discovered nested repositories multi-picker */}
          <div className="grid gap-1.5">
            <Label className="text-xs">{t('wt.reposLabel')}</Label>
            <div className="max-h-40 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-card">
              {repos.map((repo) => {
                const checked = selectedRepos.includes(repo.relPath);
                return (
                  <button
                    key={repo.relPath}
                    type="button"
                    role="checkbox"
                    aria-checked={checked}
                    onClick={() => {
                      toggleRepo(repo.relPath);
                    }}
                    className="flex w-full items-center gap-2.5 px-3 py-2 text-left text-xs transition-colors hover:bg-accent/50 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
                  >
                    <span
                      className={cn(
                        'grid size-4 shrink-0 place-items-center rounded-[4px] border transition-colors',
                        checked
                          ? 'border-transparent bg-primary text-primary-foreground'
                          : 'border-muted-foreground/60 bg-transparent text-transparent',
                      )}
                    >
                      <Check aria-hidden className="size-3 stroke-[2.5]" />
                    </span>
                    <FolderGit2
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="min-w-0 flex-1 truncate font-mono font-medium text-foreground">
                      {repo.relPath === '.' ? repo.name : repo.relPath}
                    </span>
                    <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                      {repo.defaultBranch}
                    </span>
                  </button>
                );
              })}
            </div>
            {reposError ? (
              <p role="alert" className="text-xs text-destructive">
                {reposError}
              </p>
            ) : null}
          </div>

          {/* Worktree name + base branch */}
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="grid gap-1.5 sm:col-span-2">
              <Label htmlFor="wt-create-name" className="text-xs">
                {t('wt.nameLabel')}
              </Label>
              <Input
                id="wt-create-name"
                value={name}
                onChange={(event) => {
                  setName(event.target.value);
                  if (event.target.value.trim()) setNameTouched(false);
                }}
                onBlur={() => {
                  setNameTouched(true);
                }}
                aria-invalid={Boolean(nameError)}
                placeholder={t('wt.namePh')}
              />
              {nameError ? (
                <p role="alert" className="text-xs text-destructive">
                  {nameError}
                </p>
              ) : null}
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="wt-create-base" className="text-xs">
                {t('wt.baseBranch')}
              </Label>
              <Input
                id="wt-create-base"
                value={baseBranch}
                onChange={(event) => {
                  setBaseBranch(event.target.value);
                }}
                className="font-mono text-xs"
              />
            </div>
          </div>

          {/* Optional Bot ownership */}
          <div className="grid gap-1.5">
            <Label htmlFor="wt-create-bot" className="text-xs">
              {t('wt.assignBot')}
            </Label>
            <select
              id="wt-create-bot"
              value={ownerBotId}
              onChange={(event) => {
                setOwnerBotId(event.target.value);
              }}
              className="h-8 w-full rounded-md border border-border bg-background px-2.5 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <option value="">{t('wt.assignNone')}</option>
              {bots
                .filter((b) => b.enabled)
                .map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    @{bot.id} · {pick(bot.role)}
                  </option>
                ))}
            </select>
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              disabled={!name.trim() || selectedRepos.length === 0}
            >
              {t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
