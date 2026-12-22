import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  FolderGit2,
  GitBranch,
  Plus,
  Trash2,
} from 'lucide-react';
import { useEffect, useId, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import { SettingsGroup, SettingsSectionHeader } from './SettingsParts';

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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  queryKeys,
  useProjects,
  useProjectWorktrees,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Project, Worktree } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { getOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';

function ProjectWorktreesPanel({
  project,
  onRequestCreateWorktree,
  onRequestRemoveProject,
  onRequestDeleteWorktree,
  deletingWorktreeId,
}: {
  project: Project;
  onRequestCreateWorktree: () => void;
  onRequestRemoveProject: () => void;
  onRequestDeleteWorktree: (worktree: Worktree) => void;
  deletingWorktreeId: string | null;
}) {
  const { pick } = useI18n();
  const { worktrees, isLoading } = useProjectWorktrees(project.id);

  return (
    <div className="border-t border-border/60 bg-muted/25 px-4 py-3">
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[12px] font-medium text-muted-foreground">
          <GitBranch aria-hidden="true" className="size-3.5" />
          <span>
            {pick({
              zh: `Worktrees（${worktrees.length}）`,
              en: `Worktrees (${worktrees.length})`,
            })}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={onRequestCreateWorktree}
          >
            <Plus aria-hidden="true" className="size-3" />
            <span>{pick({ zh: '新增 Worktree', en: 'New worktree' })}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-destructive hover:bg-destructive/10 hover:text-destructive"
            onClick={onRequestRemoveProject}
          >
            <Trash2 aria-hidden="true" className="size-3" />
            <span>{pick({ zh: '移出列表', en: 'Remove' })}</span>
          </Button>
        </div>
      </div>

      {isLoading ? (
        <div className="py-2 text-[12px] text-muted-foreground">
          {pick({ zh: '正在读取 Worktrees…', en: 'Loading worktrees…' })}
        </div>
      ) : worktrees.length === 0 ? (
        <div className="py-2 text-[12px] text-muted-foreground">
          {pick({
            zh: '该仓库暂无独立 Worktree，可点击上方按钮创建。',
            en: 'No worktrees yet. Create one above.',
          })}
        </div>
      ) : (
        <ul className="divide-y divide-border/50 rounded-[8px] border border-border/80 bg-background">
          {worktrees.map((wt) => (
            <li
              key={wt.id}
              className="flex items-center justify-between gap-3 px-3 py-2 text-[12px]"
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <span className="truncate font-medium text-foreground">
                    {wt.display_name || wt.branch}
                  </span>
                  <span className="rounded-[5px] border border-border bg-muted/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                    {wt.branch}
                  </span>
                  {wt.is_primary && (
                    <span className="rounded-[5px] bg-accent px-1.5 py-0.5 text-[10px] font-medium text-foreground">
                      {pick({ zh: '主目录', en: 'Primary' })}
                    </span>
                  )}
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">
                  {wt.path}
                </div>
              </div>
              {!wt.is_primary && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  loading={deletingWorktreeId === wt.id}
                  aria-label={pick({
                    zh: `移除工作树 ${wt.display_name || wt.branch}`,
                    en: `Remove worktree ${wt.display_name || wt.branch}`,
                  })}
                  onClick={() => {
                    onRequestDeleteWorktree(wt);
                  }}
                >
                  <Trash2
                    aria-hidden="true"
                    className="size-3.5 text-muted-foreground"
                  />
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function WorkspaceRow({
  project,
  expanded,
  onToggleExpand,
  onRequestCreateWorktree,
  onRequestRemoveProject,
  onRequestDeleteWorktree,
  deletingWorktreeId,
}: {
  project: Project;
  expanded: boolean;
  onToggleExpand: () => void;
  onRequestCreateWorktree: () => void;
  onRequestRemoveProject: () => void;
  onRequestDeleteWorktree: (worktree: Worktree) => void;
  deletingWorktreeId: string | null;
}) {
  const { pick } = useI18n();
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);
  const { worktrees } = useProjectWorktrees(project.id);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const handleCopyPath = async () => {
    try {
      await navigator.clipboard.writeText(project.root_path);
      setCopied(true);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1500);
    } catch {
      toast.error(pick({ zh: '复制路径失败', en: 'Failed to copy path' }));
    }
  };

  return (
    <div data-testid={`workspace-row-${project.id}`}>
      <div className="flex min-h-[44px] items-center justify-between gap-3 px-4 py-2.5">
        <button
          type="button"
          onClick={onToggleExpand}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 items-center gap-2.5 text-left outline-none focus-visible:ring-1 focus-visible:ring-ring"
        >
          {expanded ? (
            <ChevronDown
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          ) : (
            <ChevronRight
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          )}
          <FolderGit2
            aria-hidden="true"
            className="size-4 shrink-0 text-muted-foreground"
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="truncate text-[13px] font-medium text-foreground">
                {project.name}
              </span>
              {project.default_branch && (
                <span className="rounded-[5px] border border-border bg-muted/50 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                  {project.default_branch}
                </span>
              )}
            </div>
            <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">
              {project.root_path}
            </div>
          </div>
        </button>

        <div className="flex shrink-0 items-center gap-1.5">
          <span className="rounded-[5px] border border-border px-1.5 py-0.5 text-[11px] text-muted-foreground tabular-nums">
            {pick({
              zh: `${worktrees.length} 工作树`,
              en: `${worktrees.length} worktrees`,
            })}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={pick({
              zh: `复制路径 ${project.root_path}`,
              en: `Copy path ${project.root_path}`,
            })}
            onClick={() => {
              void handleCopyPath();
            }}
          >
            {copied ? (
              <Check aria-hidden="true" className="size-3.5 text-foreground" />
            ) : (
              <Copy
                aria-hidden="true"
                className="size-3.5 text-muted-foreground"
              />
            )}
          </Button>
        </div>
      </div>

      {expanded && (
        <ProjectWorktreesPanel
          project={project}
          onRequestCreateWorktree={onRequestCreateWorktree}
          onRequestRemoveProject={onRequestRemoveProject}
          onRequestDeleteWorktree={onRequestDeleteWorktree}
          deletingWorktreeId={deletingWorktreeId}
        />
      )}
    </div>
  );
}

/** C30 · Workspaces 分区：承接本地工作目录 / 仓库与 Worktree CRUD 管理。 */
export function WorkspacesSection() {
  const { pick } = useI18n();
  const shell = useShell();
  const { projects, isLoading } = useProjects();
  const { query, sectionMatched } = useSettingsSearch();

  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const [createTarget, setCreateTarget] = useState<Project | null>(null);
  const [removeTarget, setRemoveTarget] = useState<Project | null>(null);
  const [removeWorktreeTarget, setRemoveWorktreeTarget] = useState<{
    project: Project;
    worktree: Worktree;
  } | null>(null);

  // 新建 Worktree 弹窗表单状态
  const formId = useId();
  const [wtName, setWtName] = useState('');
  const [wtBaseBranch, setWtBaseBranch] = useState('main');
  const [wtRepoRelPath, setWtRepoRelPath] = useState('.');
  const [wtError, setWtError] = useState<string | null>(null);
  const [creatingWt, setCreatingWt] = useState(false);
  const [removingProject, setRemovingProject] = useState(false);
  const [deletingWorktreeId, setDeletingWorktreeId] = useState<string | null>(
    null,
  );

  const cancelRemoveRef = useRef<HTMLButtonElement>(null);
  const cancelRemoveWtRef = useRef<HTMLButtonElement>(null);

  const filteredProjects =
    query.trim().length > 0 && !sectionMatched
      ? projects.filter((p) =>
          matchesSettingsQuery(query, p.name, p.root_path, p.default_branch),
        )
      : projects;

  const openCreateWorktree = (project: Project) => {
    setCreateTarget(project);
    setWtName('');
    setWtBaseBranch(project.default_branch ?? 'main');
    setWtRepoRelPath('.');
    setWtError(null);
  };

  const handleCreateWorktree = async (
    event: React.SyntheticEvent<HTMLFormElement>,
  ) => {
    event.preventDefault();
    if (!createTarget || !shell) return;
    const trimmed = wtName.trim();
    if (!trimmed) {
      setWtError(
        pick({ zh: '请填写 Worktree 或分支名称', en: 'Enter a worktree name' }),
      );
      return;
    }
    setCreatingWt(true);
    setWtError(null);
    try {
      await shell.api.createWorktree(createTarget.id, {
        branch: trimmed,
        display_name: trimmed,
        create_branch: true,
        start_from_remote: false,
        base_branch:
          wtBaseBranch.trim() || createTarget.default_branch || 'main',
        repo_rel_paths: [wtRepoRelPath],
      });
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.worktrees(createTarget.id),
      });
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.projects(),
      });
      setExpandedIds((prev) => ({ ...prev, [createTarget.id]: true }));
      toast.success(
        pick({
          zh: `已创建工作树 ${trimmed}`,
          en: `Created worktree ${trimmed}`,
        }),
      );
      setCreateTarget(null);
    } catch (error) {
      setWtError(describeError(error).text);
    } finally {
      setCreatingWt(false);
    }
  };

  const handleConfirmRemoveProject = async () => {
    if (!removeTarget || !shell) return;
    setRemovingProject(true);
    try {
      await shell.api.deleteProject(removeTarget.id);
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.projects(),
      });
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.bootstrap(),
      });
      toast.success(
        pick({
          zh: `已将 ${removeTarget.name} 移出工作目录列表`,
          en: `Removed ${removeTarget.name} from workspaces`,
        }),
      );
      setRemoveTarget(null);
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setRemovingProject(false);
    }
  };

  const handleConfirmDeleteWorktree = async () => {
    if (!removeWorktreeTarget || !shell || deletingWorktreeId) return;
    const { project, worktree } = removeWorktreeTarget;
    setDeletingWorktreeId(worktree.id);
    try {
      await shell.api.deleteWorktree(worktree.id);
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.worktrees(project.id),
      });
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.bootstrap(),
      });
      toast.success(
        pick({
          zh: `已移除工作树 ${worktree.display_name || worktree.branch}`,
          en: `Removed worktree ${worktree.display_name || worktree.branch}`,
        }),
      );
      setRemoveWorktreeTarget(null);
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setDeletingWorktreeId(null);
    }
  };

  const nestedRepoChoices = createTarget
    ? ['.', ...createTarget.nested_repos]
    : ['.'];

  return (
    <div className="flex flex-col gap-5 text-sm">
      <SettingsSectionHeader
        title={pick({ zh: '工作目录', en: 'Workspaces' })}
        description={pick({
          zh: '管理本地 Git 仓库、默认分支与并行 Worktrees（不会删除磁盘文件）。',
          en: 'Manage local Git repositories, default branches, and parallel worktrees.',
        })}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              getOverlaysActions().openDialog('add-project');
            }}
          >
            <Plus aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '添加本地仓库', en: 'Add local repo' })}</span>
          </Button>
        }
      />

      {isLoading ? (
        <SettingsGroup
          title={pick({ zh: '本地仓库', en: 'Local repositories' })}
        >
          <div className="px-4 py-6 text-center text-[12px] text-muted-foreground">
            {pick({ zh: '正在读取本地仓库…', en: 'Loading repositories…' })}
          </div>
        </SettingsGroup>
      ) : projects.length === 0 ? (
        query.trim().length === 0 || sectionMatched ? (
          <SettingsGroup
            title={pick({ zh: '本地仓库', en: 'Local repositories' })}
          >
            <div className="flex flex-col items-center justify-center gap-3 px-6 py-10 text-center">
              <FolderGit2
                aria-hidden="true"
                className="size-8 text-muted-foreground/60"
              />
              <div className="space-y-1">
                <p className="text-[13px] font-medium text-foreground">
                  {pick({
                    zh: '尚未添加本地仓库',
                    en: 'No local repositories yet',
                  })}
                </p>
                <p className="text-[12px] text-muted-foreground">
                  {pick({
                    zh: '添加本机代码目录后，即可在这里统一管理 Worktrees 与默认分支。',
                    en: 'Add a local repository to manage worktrees and default branches here.',
                  })}
                </p>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  getOverlaysActions().openDialog('add-project');
                }}
              >
                <Plus aria-hidden="true" className="size-3.5" />
                <span>
                  {pick({ zh: '添加本地仓库', en: 'Add local repo' })}
                </span>
              </Button>
            </div>
          </SettingsGroup>
        ) : null
      ) : (
        <SettingsGroup
          title={pick({
            zh: `本地仓库（${filteredProjects.length}）`,
            en: `Local repositories (${filteredProjects.length})`,
          })}
        >
          {filteredProjects.map((project) => (
            <WorkspaceRow
              key={project.id}
              project={project}
              expanded={Boolean(expandedIds[project.id])}
              onToggleExpand={() => {
                setExpandedIds((prev) => ({
                  ...prev,
                  [project.id]: !prev[project.id],
                }));
              }}
              onRequestCreateWorktree={() => {
                openCreateWorktree(project);
              }}
              onRequestRemoveProject={() => {
                setRemoveTarget(project);
              }}
              onRequestDeleteWorktree={(worktree) => {
                setRemoveWorktreeTarget({ project, worktree });
              }}
              deletingWorktreeId={deletingWorktreeId}
            />
          ))}
        </SettingsGroup>
      )}

      {/* 新增 Worktree 弹窗 */}
      <Dialog
        open={createTarget !== null}
        onOpenChange={(open) => {
          if (!open) setCreateTarget(null);
        }}
      >
        <DialogContent className="max-w-[440px]">
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '新增 Worktree', en: 'Create worktree' })}
            </DialogTitle>
            <DialogDescription>
              {createTarget
                ? pick({
                    zh: `在 ${createTarget.name} 下创建隔离分支与工作树目录。`,
                    en: `Create an isolated branch and worktree under ${createTarget.name}.`,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(event) => {
              void handleCreateWorktree(event);
            }}
            className="flex flex-col gap-3.5"
          >
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${formId}-name`} className="text-xs">
                {pick({ zh: '工作树 / 分支名', en: 'Worktree / branch name' })}
              </Label>
              <Input
                id={`${formId}-name`}
                value={wtName}
                aria-invalid={wtError ? true : undefined}
                placeholder="feat/settings-redesign"
                onChange={(e) => {
                  setWtName(e.target.value);
                  if (wtError) setWtError(null);
                }}
                className="h-8 font-mono text-xs"
              />
              {wtError && (
                <p className="text-[11px] text-destructive">{wtError}</p>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${formId}-base`} className="text-xs">
                {pick({ zh: '基线分支', en: 'Base branch' })}
              </Label>
              <Input
                id={`${formId}-base`}
                value={wtBaseBranch}
                placeholder="main"
                onChange={(e) => {
                  setWtBaseBranch(e.target.value);
                }}
                className="h-8 font-mono text-xs"
              />
            </div>

            {nestedRepoChoices.length > 1 && (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${formId}-repo`} className="text-xs">
                  {pick({ zh: '目标仓库', en: 'Target repository' })}
                </Label>
                <Select value={wtRepoRelPath} onValueChange={setWtRepoRelPath}>
                  <SelectTrigger
                    id={`${formId}-repo`}
                    size="sm"
                    className="w-full"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {nestedRepoChoices.map((relPath) => (
                      <SelectItem key={relPath} value={relPath}>
                        {relPath === '.'
                          ? pick({ zh: '主仓 (.)', en: 'Root repo (.)' })
                          : relPath}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            <DialogFooter className="pt-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  setCreateTarget(null);
                }}
              >
                {pick({ zh: '取消', en: 'Cancel' })}
              </Button>
              <Button type="submit" size="sm" loading={creatingWt}>
                {pick({ zh: '创建', en: 'Create' })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* 移出列表确认弹窗（默认聚焦取消按钮） */}
      <Dialog
        open={removeTarget !== null}
        onOpenChange={(open) => {
          if (!open) setRemoveTarget(null);
        }}
      >
        <DialogContent
          className="max-w-[420px]"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            cancelRemoveRef.current?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '移出工作目录列表', en: 'Remove workspace' })}
            </DialogTitle>
            <DialogDescription className={cn('text-xs')}>
              {removeTarget
                ? pick({
                    zh: `确认将「${removeTarget.name}」从 Ello 工作目录列表中移出？本地磁盘文件不会被删除。`,
                    en: `Remove "${removeTarget.name}" from Ello? Local files on disk will not be deleted.`,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              ref={cancelRemoveRef}
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setRemoveTarget(null);
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              loading={removingProject}
              onClick={() => {
                void handleConfirmRemoveProject();
              }}
            >
              {pick({ zh: '移出列表', en: 'Remove' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 移除 Worktree 二次确认弹窗（默认聚焦取消按钮） */}
      <Dialog
        open={removeWorktreeTarget !== null}
        onOpenChange={(open) => {
          if (!open) setRemoveWorktreeTarget(null);
        }}
      >
        <DialogContent
          className="max-w-[420px]"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            cancelRemoveWtRef.current?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '移除 Worktree', en: 'Remove worktree' })}
            </DialogTitle>
            <DialogDescription className={cn('text-xs')}>
              {removeWorktreeTarget
                ? pick({
                    zh: `确认移除工作树「${removeWorktreeTarget.worktree.display_name || removeWorktreeTarget.worktree.branch}」（${removeWorktreeTarget.worktree.path}）？`,
                    en: `Remove worktree "${removeWorktreeTarget.worktree.display_name || removeWorktreeTarget.worktree.branch}" (${removeWorktreeTarget.worktree.path})?`,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              ref={cancelRemoveWtRef}
              type="button"
              variant="outline"
              size="sm"
              disabled={deletingWorktreeId !== null}
              onClick={() => {
                setRemoveWorktreeTarget(null);
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              loading={deletingWorktreeId !== null}
              onClick={() => {
                void handleConfirmDeleteWorktree();
              }}
            >
              {pick({ zh: '确认移除', en: 'Remove' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
