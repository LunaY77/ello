import {
  ArrowRightLeft,
  Copy,
  ExternalLink,
  GitBranch,
  GitPullRequest,
  Globe,
  Moon,
  MoreHorizontal,
  Radio,
  SlidersHorizontal,
  Sun,
} from 'lucide-react';
import { memo, useState } from 'react';
import { toast } from 'sonner';

import type { SidebarWorktree } from '../model/workbench-worktrees';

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
import { useWorktreePorts } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Project } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { navigate } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface WorktreeRowProps {
  worktree: SidebarWorktree;
  ownerBotHandle?: string;
  project?: Project;
  linkedSessionId?: string;
  context: 'bot' | 'project';
  onHandToBot: (worktree: SidebarWorktree) => void;
  onEditDetails: (worktree: SidebarWorktree) => void;
  onToggleSleep: (worktree: SidebarWorktree) => void;
  onNavigate?: () => void;
}

/** 工作树条目：展示分支、休眠状态、PR 关联、按需懒加载的 Live Ports 与右键/更多操作菜单。 */
export const WorktreeRow = memo(function WorktreeRow({
  worktree,
  ownerBotHandle,
  project,
  linkedSessionId,
  context,
  onHandToBot,
  onEditDetails,
  onToggleSleep,
  onNavigate,
}: WorktreeRowProps) {
  const { t } = useI18n();
  const [portsOpen, setPortsOpen] = useState(false);
  const sleeping = worktree.sleep_state === 'sleeping';
  const { ports } = useWorktreePorts(worktree.id, !sleeping);

  const label = worktree.display_name || worktree.name || worktree.branch;
  const fullPath = worktree.path || project?.root_path || '~';

  const handleActivate = () => {
    if (linkedSessionId) {
      navigate(linkedSessionId);
      onNavigate?.();
    } else {
      getPrefsState().setRightPanelOpen(true);
      getUiState().openPanelTab({ id: 'code', kind: 'code' });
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
          {sleeping ? <Sun /> : <Moon />}
          {t(sleeping ? 'wt.wake' : 'wt.sleep')}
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
              worktree.notes_md
                ? `${label} (${worktree.branch}) — ${worktree.notes_md}`
                : `${label} (${worktree.branch})`
            }
            className={cn(
              'flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md py-1 pr-1 text-left text-xs outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              context === 'bot' ? 'pl-6' : 'pl-5',
            )}
          >
            {sleeping ? (
              <Moon
                aria-label={t('status.sleeping')}
                className="size-3 shrink-0 text-muted-foreground"
              />
            ) : (
              <GitBranch
                aria-hidden
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            {worktree.emoji ? (
              <span className="shrink-0 font-mono text-2xs text-foreground">
                {worktree.emoji}
              </span>
            ) : null}
            <span className="min-w-0 flex-1 truncate font-medium text-foreground">
              {label}
            </span>
            {context === 'project' && ownerBotHandle ? (
              <span className="shrink-0 rounded bg-secondary px-1 py-0.5 font-mono text-2xs text-muted-foreground">
                @{ownerBotHandle}
              </span>
            ) : null}
            {context === 'bot' && project ? (
              <span className="shrink-0 rounded bg-sidebar-accent/90 px-1 py-0.5 font-mono text-2xs text-muted-foreground">
                {project.name}
              </span>
            ) : null}
            {worktree.pr_url ? (
              <span className="inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-muted-foreground tabular-nums">
                <GitPullRequest aria-hidden className="size-2.5" />
                PR
              </span>
            ) : null}
          </button>

          {/* Lazy-loaded Live Ports popover */}
          {!sleeping ? (
            <Popover open={portsOpen} onOpenChange={setPortsOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  className={cn(
                    'inline-flex h-5 shrink-0 items-center gap-1 rounded-full border border-border bg-card px-1.5 font-mono text-2xs text-muted-foreground tabular-nums transition-colors hover:border-foreground/30 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                    ports.length === 0 &&
                      'hidden group-focus-within/wt:inline-flex group-hover/wt:inline-flex',
                  )}
                >
                  <Radio
                    aria-hidden
                    className={cn(
                      'size-2.5 shrink-0',
                      ports.length > 0
                        ? 'text-success'
                        : 'text-muted-foreground',
                    )}
                  />
                  <span className="sr-only">
                    {label} · {t('wt.livePorts')}
                    {ports.length > 0 ? ' ' : ''}
                  </span>
                  {ports.length > 0 ? <span>{ports.length}</span> : null}
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-56 p-2">
                <div className="px-1.5 pb-1.5 text-xs font-semibold text-foreground">
                  {t('wt.livePorts')}
                </div>
                {ports.length === 0 ? (
                  <div className="px-2 py-2 text-xs text-muted-foreground">
                    {t('panel.noResults')}
                  </div>
                ) : (
                  <div className="divide-y divide-border rounded-md border border-border bg-card">
                    {ports.map((entry) => {
                      const url = entry.url || `http://127.0.0.1:${entry.port}`;
                      return (
                        <div
                          key={`${entry.port}-${entry.pid}`}
                          className="flex items-center justify-between gap-2 px-2 py-1.5 text-xs"
                        >
                          <span className="font-mono text-foreground tabular-nums">
                            :{entry.port}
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
                              aria-label={`${t('wt.openPort')} :${entry.port}`}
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
                )}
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
