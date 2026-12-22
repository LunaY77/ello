import { useQueryClient } from '@tanstack/react-query';
import {
  Check,
  FolderGit2,
  GitBranch,
  ListEnd,
  Plus,
  Square,
} from 'lucide-react';
import {
  type MouseEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { toast } from 'sonner';

import { STOP_GUARD_WINDOW_MS } from './ComposerActionButton';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { queryKeys, useShell } from '@/features/connection';
import {
  CreateWorktreeDialog,
  type CreateWorktreesInput,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, NestedRepoInfo, Project } from '@/lib/api';
import type { FollowUpDeliveryMode } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { isMac } from '@/lib/platform';
import { getOverlaysActions } from '@/store/overlays';
import type { SendKeyMode } from '@/store/prefs';
import { cn } from '@/utils/cn';

export interface FooterWorktreeOption {
  id: string;
  project_id: string;
  branch: string;
  is_primary?: boolean;
}

export interface ComposerFooterBarProps {
  projects: readonly Project[];
  projectsPending: boolean;
  hasProjectsData: boolean;
  worktrees: readonly FooterWorktreeOption[];
  bots?: readonly Bot[];
  selectedProjectId: string | null;
  selectedWorktreeId: string | null;
  sendKeyMode: SendKeyMode;
  running: boolean;
  hasContent: boolean;
  followUpMode: FollowUpDeliveryMode;
  /** 引擎是否支持运行中热注入；为 `false` 时彻底隐藏假「插队」分段器，原位显示诚实只读排队状态。 */
  supportsLiveSteer?: boolean;
  queuedCount?: number;
  onSelectWorktree: (projectId: string, worktreeId: string | null) => void;
  onToggleFollowUpMode: () => void;
  onSelectFollowUpMode?: (mode: FollowUpDeliveryMode) => void;
  onStop: () => void;
}

/**
 * C13 底部可交互工作目录/分支条（统一收口 C08 冷启动条）：
 * - 零首帧闪烁守卫（`projectsPending && !hasProjectsData` 不渲染 0 项目 CTA）；
 * - `projects.length === 0` 时独立可用（即使上方 Composer 因 0 Bot 被禁用），且运行中仍保留 Steer/Queue 切换入口；
 * - 响应 `ello:open-worktree-picker` 事件（供 CodeBrowserPanel 空态「绑定工作目录」按钮直达）；
 * - `projects.length > 0` 时左侧 `260px` Popover 切换 Project + Worktree，`320px` 窄屏自动隐藏项目名与空闲提示不挤爆。
 */
export function ComposerFooterBar({
  projects,
  projectsPending,
  hasProjectsData,
  worktrees,
  bots = [],
  selectedProjectId,
  selectedWorktreeId,
  sendKeyMode,
  running,
  hasContent,
  followUpMode,
  supportsLiveSteer = true,
  queuedCount = 0,
  onSelectWorktree,
  onToggleFollowUpMode,
  onSelectFollowUpMode,
  onStop,
}: ComposerFooterBarProps) {
  const { locale, t, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const paneActive = usePaneActive();
  const [open, setOpen] = useState(false);
  const [createWtOpen, setCreateWtOpen] = useState(false);
  const [createWtProjectId, setCreateWtProjectId] = useState<string | null>(
    null,
  );
  const [createWtRepos, setCreateWtRepos] = useState<NestedRepoInfo[]>([]);

  const prevRunningRef = useRef(running);
  const runningTransitionAtRef = useRef<number | null>(null);

  useEffect(() => {
    if (!prevRunningRef.current && running) {
      runningTransitionAtRef.current = Date.now();
    } else if (!running) {
      runningTransitionAtRef.current = null;
    }
    prevRunningRef.current = running;
  }, [running]);

  useEffect(() => {
    if (!paneActive) {
      setOpen(false);
    }
  }, [paneActive]);

  useEffect(() => {
    const handleOpenPicker = () => {
      if (!paneActive) return;
      if (projects.length === 0) {
        getOverlaysActions().openDialog('add-project');
        return;
      }
      setOpen(true);
    };
    window.addEventListener('ello:open-worktree-picker', handleOpenPicker);
    return () => {
      window.removeEventListener('ello:open-worktree-picker', handleOpenPicker);
    };
  }, [paneActive, projects.length]);

  const handleStopClick = (event: MouseEvent<HTMLButtonElement>) => {
    if (event.detail > 1) return;
    const startedAt = runningTransitionAtRef.current;
    if (startedAt !== null && Date.now() - startedAt < STOP_GUARD_WINDOW_MS) {
      return;
    }
    onStop();
  };

  const handleChooseFollowUp = (next: FollowUpDeliveryMode) => {
    if (next === followUpMode) return;
    if (onSelectFollowUpMode) {
      onSelectFollowUpMode(next);
    } else {
      onToggleFollowUpMode();
    }
  };

  const activeWorktree = useMemo(
    () => worktrees.find((wt) => wt.id === selectedWorktreeId) ?? null,
    [selectedWorktreeId, worktrees],
  );
  // 严禁在当前会话未绑定（selectedProjectId === null && selectedWorktreeId === null）时兜底伪造 projects[0]
  const activeProject = useMemo(() => {
    const pid = activeWorktree?.project_id ?? selectedProjectId;
    if (!pid) return null;
    return projects.find((p) => p.id === pid) ?? null;
  }, [activeWorktree?.project_id, projects, selectedProjectId]);

  const activeBranch = useMemo(() => {
    if (activeWorktree?.branch) return activeWorktree.branch;
    if (activeProject) {
      const primary = worktrees.find(
        (wt) => wt.project_id === activeProject.id && wt.is_primary,
      );
      if (primary?.branch) return primary.branch;
      const first = worktrees.find((wt) => wt.project_id === activeProject.id);
      if (first?.branch) return first.branch;
    }
    return null;
  }, [activeProject, activeWorktree?.branch, worktrees]);

  const isWorkspaceBound = Boolean(activeProject || activeWorktree);

  const targetCreateProject = useMemo<Project | null>(() => {
    if (!createWtOpen) return null;
    return (
      projects.find((p) => p.id === createWtProjectId) ??
      activeProject ??
      projects[0] ??
      null
    );
  }, [activeProject, createWtOpen, createWtProjectId, projects]);

  useEffect(() => {
    if (!createWtOpen || !targetCreateProject) {
      setCreateWtRepos([]);
      return;
    }
    const fallbackRepo: NestedRepoInfo = {
      rel_path: '.',
      path: targetCreateProject.root_path,
      branch: targetCreateProject.default_branch ?? 'main',
      default_branch: targetCreateProject.default_branch ?? 'main',
      is_dirty: false,
      is_worktree: false,
    };
    if (!shell) {
      setCreateWtRepos([fallbackRepo]);
      return;
    }
    let active = true;
    void shell.api
      .listProjectRepos(targetCreateProject.id)
      .then((res) => {
        if (!active) return;
        setCreateWtRepos(res.items.length > 0 ? res.items : [fallbackRepo]);
      })
      .catch(() => {
        if (active) setCreateWtRepos([fallbackRepo]);
      });
    return () => {
      active = false;
    };
  }, [createWtOpen, shell, targetCreateProject]);

  const handleCreateWorktree = useCallback(
    async (input: CreateWorktreesInput) => {
      if (!shell) return;
      try {
        const created = await shell.api.createWorktree(input.projectId, {
          branch: input.name,
          create_branch: true,
          start_from_remote: false,
          base_branch: input.baseBranch,
          repo_rel_paths: [...input.repos],
          owner_bot_id: input.ownerBotId,
        });
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
          queryClient.invalidateQueries({
            queryKey: queryKeys.worktrees(input.projectId),
          }),
        ]);
        onSelectWorktree(created.worktree.project_id, created.worktree.id);
        setCreateWtOpen(false);
        toast.success(t('wt.created', { n: String(input.repos.length) }));
      } catch (error: unknown) {
        toast.error(describeError(error, locale).text);
      }
    },
    [locale, onSelectWorktree, queryClient, shell, t],
  );

  // 零首帧闪烁守卫：projects 仍在首次加载且无数据时不渲染 0 项目 CTA
  if (projects.length === 0 && projectsPending && !hasProjectsData) {
    return null;
  }

  const sendHint =
    sendKeyMode === 'cmd-enter'
      ? t('composer.sendHintCmdEnter')
      : t('composer.sendHintEnter');
  const invertKeyLabel = isMac()
    ? sendKeyMode === 'cmd-enter'
      ? '⌥⌘↩'
      : '⌘↩'
    : sendKeyMode === 'cmd-enter'
      ? 'Alt+Ctrl+↵'
      : 'Ctrl+↵';
  const recallKeyLabel = isMac() ? '⌥↑' : 'Alt+↑';

  const runningControls = running ? (
    <div className="flex shrink-0 items-center gap-1.5">
      {supportsLiveSteer ? (
        <div
          role="group"
          aria-label={t('composer.followUpDefault')}
          data-testid="composer-followup-toggle"
          className="inline-flex h-5 items-center rounded-[5px] border border-border bg-muted/60 p-[1px] text-[10.5px]"
        >
          <button
            type="button"
            aria-pressed={followUpMode === 'steer'}
            aria-label={`${t('composer.followUpDefault')}: ${t('composer.steer')}`}
            data-testid="composer-followup-steer"
            title={t('composer.steerHint')}
            onClick={() => {
              handleChooseFollowUp('steer');
            }}
            className={cn(
              'inline-flex h-4 items-center rounded-[4px] px-1.5 font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
              followUpMode === 'steer'
                ? 'bg-background text-foreground shadow-2xs'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('composer.steer')}
          </button>
          <button
            type="button"
            aria-pressed={followUpMode === 'queue'}
            aria-label={`${t('composer.followUpDefault')}: ${t('composer.queue')}`}
            data-testid="composer-followup-queue"
            title={t('composer.queueHint')}
            onClick={() => {
              handleChooseFollowUp('queue');
            }}
            className={cn(
              'inline-flex h-4 items-center rounded-[4px] px-1.5 font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
              followUpMode === 'queue'
                ? 'bg-background text-foreground shadow-2xs'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('composer.queue')}
          </button>
        </div>
      ) : (
        <span
          data-testid="composer-followup-readonly-queue"
          className="inline-flex h-5 items-center gap-1 text-[11.5px] text-muted-foreground"
        >
          <ListEnd aria-hidden className="size-[11px] shrink-0" />
          <span>
            {pick({ zh: '排队（下一轮发送）', en: 'Queue (next turn)' })}
          </span>
        </span>
      )}
      {supportsLiveSteer || queuedCount > 0 ? (
        <span
          data-testid="composer-followup-shortcut-hint"
          className="ello-composer-footer-hint hidden shrink-0 font-mono text-[10.5px] text-muted-foreground sm:inline"
        >
          {queuedCount > 0
            ? pick({
                zh: `${recallKeyLabel} 取回编辑`,
                en: `${recallKeyLabel} edit queued`,
              })
            : followUpMode === 'steer'
              ? pick({
                  zh: `${invertKeyLabel} 排队`,
                  en: `${invertKeyLabel} queue`,
                })
              : pick({
                  zh: `${invertKeyLabel} 插队`,
                  en: `${invertKeyLabel} steer`,
                })}
        </span>
      ) : null}
      {hasContent && (
        <button
          type="button"
          aria-label={t('composer.stop')}
          onClick={handleStopClick}
          className="inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-[11px] font-medium text-destructive transition-colors duration-[120ms] hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
        >
          <Square aria-hidden className="size-2.5 fill-current" />
          <span className="ello-composer-footer-stop-label">
            {t('composer.stop')}
          </span>
        </button>
      )}
    </div>
  ) : null;

  return (
    <div
      data-testid="composer-footer-bar"
      className="mt-1.5 flex items-center justify-between gap-2 px-1 text-[11px] text-muted-foreground"
    >
      {projects.length === 0 ? (
        <>
          <div
            data-testid="composer-zero-projects-strip"
            className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden"
          >
            <FolderGit2 aria-hidden className="size-3 shrink-0" />
            <span className="truncate">{t('composer.unboundWorkspace')}</span>
          </div>
          {runningControls}
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={false}
            data-testid="composer-add-project"
            onClick={() => {
              getOverlaysActions().openDialog('add-project');
            }}
            className="shrink-0"
          >
            <Plus aria-hidden className="size-3" />
            <span>{t('composer.addLocalRepo')}</span>
          </Button>
        </>
      ) : (
        <>
          <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="composer-worktree-trigger"
                data-workspace-bound={isWorkspaceBound ? 'true' : 'false'}
                title={t('composer.selectWorktree')}
                className="inline-flex h-6 min-w-0 flex-1 items-center gap-1.5 overflow-hidden rounded-[6px] px-1.5 text-left transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {isWorkspaceBound ? (
                  <>
                    <GitBranch aria-hidden className="size-3 shrink-0" />
                    {activeProject && (
                      <span className="ello-composer-footer-project shrink-0 truncate font-medium text-foreground/80">
                        {activeProject.name}
                        <span className="mx-1 text-muted-foreground">/</span>
                      </span>
                    )}
                    <span
                      data-testid="composer-worktree-branch"
                      className="min-w-0 truncate font-mono"
                    >
                      {activeBranch ?? 'main'}
                    </span>
                  </>
                ) : (
                  <>
                    <FolderGit2 aria-hidden className="size-3 shrink-0" />
                    <span
                      data-testid="composer-worktree-unbound"
                      className="min-w-0 truncate"
                    >
                      {t('composer.unboundWorkspace')}
                    </span>
                  </>
                )}
              </button>
            </PopoverTrigger>
            <PopoverContent
              side="top"
              align="start"
              sideOffset={6}
              collisionPadding={8}
              data-testid="composer-worktree-popover"
              className="w-[260px] max-w-[calc(100vw-16px)] rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
            >
              <div className="flex max-h-60 flex-col gap-1 overflow-y-auto">
                {projects.map((project) => {
                  const projectWts = worktrees.filter(
                    (wt) => wt.project_id === project.id,
                  );
                  return (
                    <div key={project.id} className="flex flex-col gap-0.5">
                      <div className="flex items-center gap-1.5 px-2 py-1 text-[11px] font-medium text-muted-foreground">
                        <FolderGit2 aria-hidden className="size-3 shrink-0" />
                        <span className="truncate">{project.name}</span>
                      </div>
                      {projectWts.length > 0 ? (
                        projectWts.map((wt) => {
                          const isSelected =
                            selectedWorktreeId === wt.id ||
                            (!selectedWorktreeId &&
                              activeProject?.id === project.id &&
                              wt.is_primary);
                          return (
                            <button
                              key={wt.id}
                              type="button"
                              data-worktree-id={wt.id}
                              onClick={() => {
                                onSelectWorktree(project.id, wt.id);
                                setOpen(false);
                              }}
                              className="flex w-full items-center gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
                            >
                              <GitBranch
                                aria-hidden
                                className="size-3 shrink-0 text-muted-foreground"
                              />
                              <span className="min-w-0 flex-1 truncate font-mono">
                                {wt.branch}
                              </span>
                              {isSelected && (
                                <Check
                                  aria-hidden
                                  className="size-3.5 shrink-0 text-foreground"
                                />
                              )}
                            </button>
                          );
                        })
                      ) : (
                        <button
                          type="button"
                          onClick={() => {
                            onSelectWorktree(project.id, null);
                            setOpen(false);
                          }}
                          className="flex w-full items-center gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
                        >
                          <GitBranch
                            aria-hidden
                            className="size-3 shrink-0 text-muted-foreground"
                          />
                          <span className="min-w-0 flex-1 truncate font-mono">
                            main
                          </span>
                          {activeProject?.id === project.id && (
                            <Check
                              aria-hidden
                              className="size-3.5 shrink-0 text-foreground"
                            />
                          )}
                        </button>
                      )}
                    </div>
                  );
                })}
              </div>
              <div className="mt-1 flex flex-col gap-0.5 border-t border-border pt-1">
                <button
                  type="button"
                  data-testid="composer-popover-add-repo"
                  onClick={() => {
                    setOpen(false);
                    getOverlaysActions().openDialog('add-project');
                  }}
                  className="flex w-full items-center gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:outline-none"
                >
                  <Plus aria-hidden className="size-3.5 shrink-0" />
                  <span>{t('composer.addLocalRepoEllipsis')}</span>
                </button>
                <button
                  type="button"
                  data-testid="composer-popover-new-worktree"
                  onClick={() => {
                    setOpen(false);
                    if (projects.length === 0) {
                      getOverlaysActions().openDialog('add-project');
                      return;
                    }
                    setCreateWtProjectId(
                      activeProject?.id ?? projects[0]?.id ?? null,
                    );
                    setCreateWtOpen(true);
                  }}
                  className="flex w-full items-center gap-2 rounded-[6px] px-2 py-1.5 text-left text-xs text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:outline-none"
                >
                  <GitBranch aria-hidden className="size-3.5 shrink-0" />
                  <span>{t('composer.newWorktreeEllipsis')}</span>
                </button>
              </div>
            </PopoverContent>
          </Popover>

          {runningControls ?? (
            <div className="flex shrink-0 items-center gap-1.5">
              <span
                data-testid="composer-send-hint"
                className="ello-composer-footer-hint shrink-0 font-mono text-[11px] text-muted-foreground"
              >
                {sendHint}
              </span>
            </div>
          )}

          <CreateWorktreeDialog
            open={createWtOpen}
            onOpenChange={setCreateWtOpen}
            project={targetCreateProject}
            projects={projects}
            onSelectProject={setCreateWtProjectId}
            repos={createWtRepos}
            bots={bots}
            onCreate={handleCreateWorktree}
          />
        </>
      )}
    </div>
  );
}
