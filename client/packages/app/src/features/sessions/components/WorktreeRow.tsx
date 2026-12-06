import {
  ArrowRightLeft,
  Copy,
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
  context?: 'bot' | 'project';
  onHandToBot: (worktree: SidebarWorktree) => void;
  onEditDetails: (worktree: SidebarWorktree) => void;
  onToggleSleep: (worktree: SidebarWorktree) => void;
  onNavigate?: () => void;
}

/**
 * C12：子执行器 Worktree 轻挂行（pl-10 缩进、h-6 24px 行高、PR 轻标与诚实复制菜单）。
 */
export const WorktreeRow = memo(function WorktreeRow({
  worktree,
  project,
  linkedSessionId,
  onHandToBot,
  onEditDetails,
  onToggleSleep,
  onNavigate,
}: WorktreeRowProps) {
  const { t } = useI18n();
  const [portsOpen, setPortsOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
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
      </>
    );
  };

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-worktree-id={worktree.id}
          data-slot="worktree-row"
          className={cn(
            'group/wt relative mx-1.5 flex h-6 items-center gap-1 rounded-[6px] text-sidebar-foreground transition-colors duration-[120ms] hover:bg-accent/60',
            sleeping && 'opacity-70',
          )}
        >
          <button
            type="button"
            onClick={handleActivate}
            title={
              worktree.notes_md
                ? `${label} (${worktree.branch}) — ${worktree.notes_md}`
                : `${label} (${worktree.branch})`
            }
            className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-[6px] pr-1 pl-10 text-left text-[12px] outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          >
            {sleeping ? (
              <Moon
                aria-label={t('status.sleeping')}
                className="size-3 shrink-0 text-muted-foreground/75"
              />
            ) : (
              <GitBranch
                aria-hidden="true"
                className="size-3 shrink-0 text-muted-foreground/75"
              />
            )}
            <span className="min-w-0 flex-1 truncate text-foreground/80">
              {label}
            </span>
            {worktree.pr_url ? (
              <span className="inline-flex shrink-0 items-center gap-0.5 rounded-[4px] bg-secondary px-1 py-px font-mono text-[10px] text-muted-foreground tabular-nums">
                <GitPullRequest aria-hidden="true" className="size-2.5" />
                PR
              </span>
            ) : null}
          </button>

          {ports.length > 0 ? (
            <Popover open={portsOpen} onOpenChange={setPortsOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  aria-label={t('wt.livePorts')}
                  className="inline-flex h-4 shrink-0 items-center gap-0.5 rounded-[4px] bg-secondary px-1 font-mono text-[10px] text-foreground tabular-nums hover:bg-accent"
                >
                  <Radio aria-hidden="true" className="size-2.5 text-running" />
                  {ports.length}
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-56 p-2">
                <div className="mb-1.5 text-xs font-medium text-foreground">
                  {t('wt.livePorts')}
                </div>
                <div className="space-y-1">
                  {ports.map((entry) => (
                    <button
                      key={`${entry.port}-${entry.pid}`}
                      type="button"
                      onClick={() => {
                        const url = `http://127.0.0.1:${entry.port}`;
                        getPrefsState().setRightPanelOpen(true);
                        getUiState().openPanelTab({
                          id: 'browser',
                          kind: 'browser',
                        });
                        getUiState().requestBrowserNavigate(url);
                        setPortsOpen(false);
                      }}
                      className="flex w-full items-center justify-between rounded-md px-2 py-1 text-xs hover:bg-accent"
                    >
                      <span className="flex items-center gap-1.5 font-mono">
                        <Globe className="size-3 text-muted-foreground" />:
                        {entry.port}
                      </span>
                      <span className="truncate text-[11px] text-muted-foreground">
                        {entry.process_name || 'http'}
                      </span>
                    </button>
                  ))}
                </div>
              </PopoverContent>
            </Popover>
          ) : null}

          <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                aria-label={`${t('bot.moreActions')} ${label}`}
                className={cn(
                  'mr-1 flex size-5 shrink-0 items-center justify-center rounded-[5px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  menuOpen
                    ? 'opacity-100'
                    : 'opacity-0 group-focus-within/wt:opacity-100 group-hover/wt:opacity-100 [@media(pointer:coarse)]:opacity-100',
                )}
              >
                <MoreHorizontal aria-hidden="true" className="size-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44">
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
