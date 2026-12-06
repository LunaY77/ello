import { Check, FolderGit2, GitBranch } from 'lucide-react';
import { useEffect, useId, useState } from 'react';

import type { CreateWorktreesInput } from '../model/workbench-worktrees';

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
import type { Bot, NestedRepoInfo, Project } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface CreateWorktreeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  project: Project | null;
  /** 可选多项目列表；当存在多个项目且提供 onSelectProject 时允许在弹窗内切换目标仓库。 */
  projects?: readonly Project[];
  onSelectProject?: (projectId: string) => void;
  repos: readonly NestedRepoInfo[];
  bots: readonly Bot[];
  onCreate: (input: CreateWorktreesInput) => Promise<void> | void;
}

/** 多仓协调新建工作树弹窗：展示 `GET /v1/projects/{pid}/repos` 发现的子仓，支持指定基线分支与归属 Bot。 */
export function CreateWorktreeDialog({
  open,
  onOpenChange,
  project,
  projects,
  onSelectProject,
  repos,
  bots,
  onCreate,
}: CreateWorktreeDialogProps) {
  const { t } = useI18n();
  const baseId = useId();
  const nameId = `${baseId}-name`;
  const branchId = `${baseId}-base`;
  const botId = `${baseId}-bot`;
  const [selectedRepos, setSelectedRepos] = useState<string[]>([]);
  const [name, setName] = useState('');
  const [nameTouched, setNameTouched] = useState(false);
  const [baseBranch, setBaseBranch] = useState('main');
  const [ownerBotId, setOwnerBotId] = useState<string>('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    setSelectedRepos(repos[0] ? [repos[0].rel_path] : ['.']);
    setName('');
    setNameTouched(false);
    setBaseBranch(
      repos[0]?.default_branch ?? project?.default_branch ?? 'main',
    );
    setOwnerBotId('');
    setSubmitting(false);
  }, [open, project?.default_branch, repos]);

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

  const handleSubmit = async (event: React.SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!name.trim()) {
      setNameTouched(true);
      return;
    }
    if (selectedRepos.length === 0 || submitting) return;
    setSubmitting(true);
    try {
      await onCreate({
        projectId: project.id,
        repos: selectedRepos,
        name: name.trim(),
        baseBranch: baseBranch.trim() || 'main',
        ownerBotId: ownerBotId || null,
      });
      onOpenChange(false);
    } finally {
      setSubmitting(false);
    }
  };

  const titleText = `${t('wt.createTitle')} · ${project.name}`;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[460px]">
        <DialogHeader className="min-w-0">
          <DialogTitle
            title={titleText}
            className="flex min-w-0 items-center gap-2 pr-6 text-base"
          >
            <GitBranch aria-hidden className="size-4 shrink-0 text-primary" />
            <span className="min-w-0 flex-1 truncate">{titleText}</span>
          </DialogTitle>
          <DialogDescription className="min-w-0 break-words">
            {t('wt.createDesc')}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(event) => {
            void handleSubmit(event);
          }}
          className="grid min-w-0 gap-3.5"
        >
          {projects && projects.length > 1 && onSelectProject ? (
            <div className="grid gap-1.5">
              <Label htmlFor={`${baseId}-project`} className="text-xs">
                {t('nav.projects')}
              </Label>
              <select
                id={`${baseId}-project`}
                value={project.id}
                onChange={(e) => {
                  onSelectProject(e.target.value);
                }}
                className="flex h-8 w-full rounded-md border border-input bg-background px-2 text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </div>
          ) : null}

          {/* Auto-discovered nested repositories multi-picker */}
          <div className="grid gap-1.5">
            <Label className="text-xs">{t('wt.reposLabel')}</Label>
            <div className="max-h-40 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-card">
              {repos.map((repo) => {
                const checked = selectedRepos.includes(repo.rel_path);
                return (
                  <button
                    key={repo.rel_path}
                    type="button"
                    role="checkbox"
                    aria-checked={checked}
                    onClick={() => {
                      toggleRepo(repo.rel_path);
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
                      {repo.rel_path === '.' ? project.name : repo.rel_path}
                    </span>
                    <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                      {repo.default_branch ?? repo.branch}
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
          <div className="grid min-w-0 gap-3 sm:grid-cols-3">
            <div className="grid min-w-0 gap-1.5 sm:col-span-2">
              <Label htmlFor={nameId} className="text-xs">
                {t('wt.nameLabel')}
              </Label>
              <Input
                id={nameId}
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
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor={branchId} className="text-xs">
                {t('wt.baseBranch')}
              </Label>
              <Input
                id={branchId}
                value={baseBranch}
                onChange={(event) => {
                  setBaseBranch(event.target.value);
                }}
                className="font-mono text-xs"
              />
            </div>
          </div>

          {/* Optional Bot ownership */}
          <div className="grid min-w-0 gap-1.5">
            <Label htmlFor={botId} className="text-xs">
              {t('wt.assignBot')}
            </Label>
            <select
              id={botId}
              value={ownerBotId}
              onChange={(event) => {
                setOwnerBotId(event.target.value);
              }}
              className="h-8 w-full rounded-md border border-border bg-background px-2.5 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <option value="">{t('wt.assignNone')}</option>
              {bots
                .filter((b) => b.enabled && !b.archived_at)
                .map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    @{bot.handle} · {bot.role}
                  </option>
                ))}
            </select>
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={submitting}
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              disabled={
                submitting || !name.trim() || selectedRepos.length === 0
              }
            >
              {t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
