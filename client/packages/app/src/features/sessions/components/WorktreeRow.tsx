import {
  ArrowRightLeft,
  Copy,
  ExternalLink,
  GitBranch,
  GitPullRequest,
  Globe,
  Loader2,
  Moon,
  MoreHorizontal,
  Radio,
  SlidersHorizontal,
  Sun,
} from 'lucide-react';
import { memo } from 'react';
import { toast } from 'sonner';

import type { WorktreeItem } from '../model/workbench-worktrees';

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchProject } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { navigate } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface WorktreeRowProps {
  worktree: WorktreeItem;
  project?: WorkbenchProject;
  context: 'bot' | 'project';
  onHandToBot: (worktree: WorktreeItem) => void;
  onEditDetails: (worktree: WorktreeItem) => void;
  onToggleSleep: (worktree: WorktreeItem) => void;
  onNavigate?: () => void;
}

/** 工作树条目：展示分支、休眠状态、PR 关联、Live Ports 胶囊与右键/更多操作菜单。 */
export const WorktreeRow = memo(function WorktreeRow({
  worktree,
  project,
  context,
  onHandToBot,
  onEditDetails,
  onToggleSleep,
  onNavigate,
}: WorktreeRowProps) {
  const { t } = useI18n();
  const label = worktree.displayName || worktree.name;
  const basePath = project?.path ?? '~/code/ello';
  const fullPath =
    worktree.repoRelPath === '.'
      ? `${basePath}/worktrees/${worktree.name}`
      : `${basePath}/${worktree.repoRelPath}/worktrees/${worktree.name}`;

  const handleActivate = () => {
    if (worktree.linkedSessionId) {
      navigate(worktree.linkedSessionId);
      onNavigate?.();
    } else {
      getPrefsState().setRightPanelOpen(true);
      getUiState().openPanelTab({ id: 'diff', kind: 'diff' });
    }
  };

  const handleOpenIn = (target: string) => {
    void copyText(fullPath);
    toast(t('session.openedIn', { target }));
  };

  const renderMenuItems = (variant: 'dropdown' | 'context') => {
    const Item = variant === 'dropdown' ? DropdownMenuItem : ContextMenuItem;
    const Sep =
      variant === 'dropdown' ? DropdownMenuSeparator : ContextMenuSeparator;
    const Sub = variant === 'dropdown' ? DropdownMenuSub : ContextMenuSub;
    const SubTrigger =
      variant === 'dropdown' ? DropdownMenuSubTrigger : ContextMenuSubTrigger;
    const SubContent =
      variant === 'dropdown' ? DropdownMenuSubContent : ContextMenuSubContent;

    return (
      <>
        <Item
          onSelect={() => {
            onHandToBot(worktree);
          }}
        >
          <ArrowRightLeft />
          {t('bot.handToBot')}
        </Item>
        <Item
          onSelect={() => {
            onEditDetails(worktree);
          }}
        >
          <SlidersHorizontal />
          {t('wt.editDetails')}
        </Item>
        <Item
          onSelect={() => {
            onToggleSleep(worktree);
          }}
        >
          {worktree.sleeping ? <Sun /> : <Moon />}
          {t(worktree.sleeping ? 'wt.wake' : 'wt.sleep')}
        </Item>
        <Sep />
        <Sub>
          <SubTrigger className="gap-2">
            <Copy />
            {t('session.copy')}
          </SubTrigger>
          <SubContent className="w-36">
            <Item
              onSelect={() => {
                void copyText(worktree.branch);
                toast(t('msg.copied'));
              }}
            >
              {t('session.copyBranch')}
            </Item>
            <Item
              onSelect={() => {
                void copyText(fullPath);
                toast(t('bot.pathCopied'));
              }}
            >
              {t('session.copyPath')}
            </Item>
          </SubContent>
        </Sub>
        <Sub>
          <SubTrigger className="gap-2">
            <ExternalLink />
            {t('session.openIn')}
          </SubTrigger>
          <SubContent className="w-36">
            <Item
              onSelect={() => {
                handleOpenIn(t('session.finder'));
              }}
            >
              {t('session.finder')}
            </Item>
            <Item
              onSelect={() => {
                handleOpenIn(t('session.terminal'));
              }}
            >
              {t('session.terminal')}
            </Item>
            <Item
              onSelect={() => {
                handleOpenIn(t('session.editor'));
              }}
            >
              {t('session.editor')}
            </Item>
          </SubContent>
        </Sub>
      </>
    );
  };

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-worktree-id={worktree.id}
          className="group/wt relative mx-1.5 flex min-h-7.5 items-center gap-1 rounded-md text-sidebar-foreground transition-colors duration-[120ms] hover:bg-sidebar-accent/70"
        >
          <button
            type="button"
            onClick={handleActivate}
            title={
              worktree.notes
                ? `${label} (${worktree.branch}) — ${worktree.notes}`
                : `${label} (${worktree.branch})`
            }
            className={cn(
              'flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md py-1 pr-1 text-left text-xs outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              context === 'bot' ? 'pl-6' : 'pl-5',
            )}
          >
            {worktree.sleeping ? (
              <Moon
                aria-label={t('status.sleeping')}
                className="size-3 shrink-0 text-muted-foreground"
              />
            ) : worktree.running ? (
              <Loader2
                aria-label={t('status.running')}
                className="size-3 shrink-0 animate-spin text-running"
              />
            ) : (
              <GitBranch
                aria-hidden
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            {worktree.tag ? (
              <span className="shrink-0 font-mono text-2xs text-foreground">
                {worktree.tag}
              </span>
            ) : null}
            <span className="min-w-0 flex-1 truncate font-medium text-foreground">
              {label}
            </span>
            {context === 'project' && worktree.ownerBotId ? (
              <span className="shrink-0 rounded bg-secondary px-1 py-0.5 font-mono text-2xs text-muted-foreground">
                @{worktree.ownerBotId}
              </span>
            ) : null}
            {context === 'bot' && project ? (
              <span className="shrink-0 rounded bg-sidebar-accent/90 px-1 py-0.5 font-mono text-2xs text-muted-foreground">
                {project.name}
              </span>
            ) : null}
            {worktree.linkedPr ? (
              <span className="inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-muted-foreground tabular-nums">
                <GitPullRequest aria-hidden className="size-2.5" />
                {worktree.linkedPr}
              </span>
            ) : null}
          </button>

          {/* Live Ports pill */}
          {worktree.livePorts.length > 0 ? (
            <Popover>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  aria-label={`${label} · ${t('wt.livePorts')} ${worktree.livePorts.length}`}
                  className="inline-flex h-5 shrink-0 items-center gap-1 rounded-full border border-border bg-card px-1.5 font-mono text-2xs text-muted-foreground tabular-nums transition-colors hover:border-foreground/30 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Radio
                    aria-hidden
                    className="size-2.5 shrink-0 text-success"
                  />
                  <span aria-hidden>{worktree.livePorts.length}</span>
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-56 p-2">
                <div className="px-1.5 pb-1.5 text-xs font-semibold text-foreground">
                  {t('wt.livePorts')}
                </div>
                <div className="divide-y divide-border rounded-md border border-border bg-card">
                  {worktree.livePorts.map((port) => {
                    const url = `http://127.0.0.1:${port}`;
                    return (
                      <div
                        key={port}
                        className="flex items-center justify-between gap-2 px-2 py-1.5 text-xs"
                      >
                        <span className="font-mono text-foreground tabular-nums">
                          :{port}
                        </span>
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            onClick={() => {
                              void copyText(url);
                              toast(t('msg.copied'));
                            }}
                            className="rounded px-1.5 py-0.5 text-2xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          >
                            {t('wt.copyPortUrl')}
                          </button>
                          <button
                            type="button"
                            aria-label={`${t('wt.openPort')} :${port}`}
                            onClick={() => {
                              getPrefsState().setRightPanelOpen(true);
                              getUiState().openPanelTab({
                                id: 'browser',
                                kind: 'browser',
                              });
                            }}
                            className="inline-flex size-5 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          >
                            <Globe aria-hidden className="size-3" />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </PopoverContent>
            </Popover>
          ) : null}

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                aria-label={`${label} · ${t('wt.moreActions')}`}
                className={cn(
                  'mr-1 hidden size-5.5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  'group-focus-within/wt:flex group-hover/wt:flex data-[state=open]:flex [@media(pointer:coarse)]:flex',
                )}
              >
                <MoreHorizontal className="size-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-44">
              {renderMenuItems('dropdown')}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </ContextMenuTrigger>

      <ContextMenuContent className="w-44">
        {renderMenuItems('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
