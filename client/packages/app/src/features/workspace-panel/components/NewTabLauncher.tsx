import {
  BookOpen,
  Brain,
  ChevronRight,
  Columns2,
  FileCode2,
  FileDiff,
  GitPullRequest,
  Globe,
  MessageSquare,
  MessageSquarePlus,
  Search,
  Settings,
  Terminal,
  Workflow,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { useNavigate } from 'react-router';

import {
  baseName,
  isUrlLike,
  normalizeBrowserUrl,
} from '../model/panel-helpers';

import { formatCompactAge, pureBotName } from './items-helpers';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { paths } from '@/config/paths';
import {
  useBootstrap,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSessions,
  useWorkflows,
  useWorktreePrs,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeNode } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { buildLocalFileUrl } from '@/lib/desktop';
import { navigate as navigateSession } from '@/lib/navigation';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  useLauncherQuery,
  useWorkbenchActions,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const HTML_EXT_RE = /\.(html|htm)$/i;
const MARKDOWN_EXT_RE = /\.(md|mdx)$/i;

export interface NewTabLauncherProps {
  botId: string | null;
  /** Current launcher tab ID in the Space pane (enables in-place promotion). */
  launcherTabId?: string;
  /** Pane hosting this launcher (`primary` or `secondary`). */
  targetPane?: SpacePaneKey;
  /** Context session ID inherited from the originating/active session tab. */
  contextSessionId?: string | null;
  worktreeId?: string | null;
  worktreePath?: string | null;
  /** Optional compatibility callback retained for Storybook fixtures. */
  browserUrl?: string;
  onOpenBrowserUrl?: (url: string) => void;
}

interface LauncherRow {
  id: string;
  icon: ReactNode;
  label: string;
  sub?: string;
  monoLabel?: boolean;
  monoSub?: boolean;
  badge?: string;
  statusDot?: 'needs-you' | 'running';
  canSplit?: boolean;
  onSelect: (openInRightSplit?: boolean) => void;
}

function collectFiles(nodes: readonly TreeNode[], max = 40): string[] {
  const out: string[] = [];
  const walk = (items: readonly TreeNode[]) => {
    for (const node of items) {
      if (out.length >= max) return;
      if (node.kind === 'file') {
        out.push(node.path);
      } else if (node.children.length) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

function shortenPath(rawPath: string): string {
  const normalized = rawPath.replaceAll('\\', '/');
  const homeMatch = /^\/(?:Users|home)\/[^/]+(\/.*)?$/.exec(normalized);
  if (homeMatch) {
    return `~${homeMatch[1] ?? ''}`;
  }
  return normalized;
}

function isUrlOrFileUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (/^file:\/\//i.test(trimmed)) return true;
  return isUrlLike(trimmed);
}

function normalizeOmniboxUrl(raw: string): string {
  const trimmed = raw.trim();
  if (/^file:\/\//i.test(trimmed)) return trimmed;
  return normalizeBrowserUrl(trimmed);
}

function LauncherSectionHeader({
  title,
  count,
}: {
  title: string;
  count: number;
}) {
  return (
    <div className="mt-6 mb-1 flex items-center gap-1.5 px-3">
      <span className="text-xs font-medium text-muted-foreground">{title}</span>
      <span className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-muted px-1.5 font-mono text-2xs text-muted-foreground tabular-nums">
        {count}
      </span>
    </div>
  );
}

/**
 * Antigravity-style full-page New Tab Launcher (activated by top-bar `+`):
 * - Auto-focused pill Omnibox (`520px` centered column) filtering quick actions, recent chats,
 *   workspace files, PRs, bot resources, and workflows, plus dynamic `Open URL` on URL input;
 * - Selecting any entry performs in-place promotion (`promoteLauncherTab`), replacing the transient
 *   `launcher` slot without leaving stale blank tabs; `⌘Click` or trailing `Columns2` opens in right split;
 * - Zero color literals, zero `"沙箱预览"`, `0ms` keyboard `↑/↓` selection.
 */
export function NewTabLauncher({
  botId,
  launcherTabId,
  targetPane = 'primary',
  contextSessionId = null,
  worktreeId: worktreeIdProp,
  worktreePath: worktreePathProp,
  browserUrl = '',
  onOpenBrowserUrl,
}: NewTabLauncherProps) {
  const { t, pick } = useI18n();
  const routerNavigate = useNavigate();

  const { data: bootstrap } = useBootstrap();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const effectiveWorktreeId = worktreeIdProp ?? null;

  const botDetailQuery = useBotDetail(botId);
  const { bots } = useBots({ include_paused: true });
  const { sessions } = useSessions(
    botId ? { bot_id: botId, include_home: false, limit: 20 } : { limit: 1 },
  );
  const { workflows } = useWorkflows();
  const treeQuery = useWorktreeTree(effectiveWorktreeId);
  const prsQuery = useWorktreePrs(effectiveWorktreeId);

  const launcherQuery = useLauncherQuery();
  const wbActions = useWorkbenchActions();

  const inputRef = useRef<HTMLInputElement>(null);
  const rowRefs = useRef<Map<string, HTMLButtonElement>>(new Map());
  const [activeIndex, setActiveIndex] = useState(0);

  // Auto-focus Omnibox immediately (0ms) on mount
  useEffect(() => {
    inputRef.current?.focus();
  }, [launcherTabId, targetPane]);

  const boundWorktree = effectiveWorktreeId
    ? bootstrapWorktrees.find((wt) => wt.id === effectiveWorktreeId)
    : undefined;
  const effectiveWorktreePath = worktreePathProp ?? boundWorktree?.path ?? null;
  const defaultProjectPath =
    effectiveWorktreePath ?? bootstrap?.projects[0]?.root_path ?? '';

  const filePaths = useMemo(
    () => collectFiles(treeQuery.data?.entries ?? [], 40),
    [treeQuery.data],
  );
  const firstFilePath = filePaths[0] ?? 'README.md';

  const bot =
    botDetailQuery.data ??
    (botId ? (bots.find((b) => b.id === botId) ?? null) : null);
  const botById = useMemo(() => new Map(bots.map((b) => [b.id, b])), [bots]);

  const promoteOrOpen = useCallback(
    (nextTab: SpaceTab, openInRightSplit = false) => {
      if (!botId) return;
      const resolvedPane: SpacePaneKey = openInRightSplit
        ? 'secondary'
        : targetPane;
      if (launcherTabId) {
        wbActions.promoteLauncherTab(botId, launcherTabId, nextTab, {
          targetPane: resolvedPane,
        });
        return;
      }
      if (nextTab.kind === 'session' && nextTab.sessionId) {
        wbActions.openSessionTab({
          botId,
          sessionId: nextTab.sessionId,
          title: nextTab.title,
          pane: resolvedPane,
        });
      } else if (nextTab.kind === 'draft') {
        wbActions.openDraftTab(botId, nextTab.title, resolvedPane);
      } else if (
        nextTab.kind === 'terminal' ||
        nextTab.kind === 'browser' ||
        nextTab.kind === 'file' ||
        nextTab.kind === 'fork'
      ) {
        wbActions.openToolTab(
          botId,
          {
            kind: nextTab.kind,
            id: nextTab.id,
            title: nextTab.title,
            sessionId: nextTab.sessionId,
            worktreeId: nextTab.worktreeId,
            url: nextTab.url,
            filePath: nextTab.filePath,
            viewMode: nextTab.viewMode,
            allowedLocalRoot: nextTab.allowedLocalRoot,
            terminalId: nextTab.terminalId,
            browserTabId: nextTab.browserTabId,
          },
          resolvedPane,
        );
      }
    },
    [botId, launcherTabId, targetPane, wbActions],
  );

  const openBrowser = useCallback(
    (
      url: string,
      options?: {
        title?: string;
        filePath?: string;
        openInRightSplit?: boolean;
      },
    ) => {
      if (onOpenBrowserUrl && !botId) {
        onOpenBrowserUrl(url);
        return;
      }
      const seq = Date.now().toString(36);
      const btabId = `btab_${botId ?? 'default'}_${seq}`;
      promoteOrOpen(
        {
          id: options?.filePath
            ? `browser:file:${options.filePath}`
            : `browser:${btabId}`,
          kind: 'browser',
          browserTabId: btabId,
          title:
            options?.title ||
            (options?.filePath
              ? baseName(options.filePath)
              : url || pick({ zh: '内置浏览器', en: 'Browser' })),
          url,
          filePath: options?.filePath,
          sessionId: contextSessionId ?? undefined,
          worktreeId: effectiveWorktreeId ?? undefined,
          allowedLocalRoot:
            /^file:\/\//i.test(url.trim()) && effectiveWorktreePath
              ? effectiveWorktreePath
              : undefined,
        },
        options?.openInRightSplit,
      );
    },
    [
      botId,
      contextSessionId,
      effectiveWorktreeId,
      effectiveWorktreePath,
      onOpenBrowserUrl,
      pick,
      promoteOrOpen,
    ],
  );

  const openWorkspaceFile = useCallback(
    (
      filePath: string,
      options?: {
        viewMode?: 'preview' | 'source' | 'diff';
        openTree?: boolean;
        openInRightSplit?: boolean;
      },
    ) => {
      if (options?.openTree) {
        wbActions.setCodeTreeOpen(true);
      }
      if (
        HTML_EXT_RE.test(filePath) &&
        options?.viewMode !== 'diff' &&
        options?.viewMode !== 'source'
      ) {
        const localUrl =
          buildLocalFileUrl(effectiveWorktreePath, filePath) ?? '';
        openBrowser(localUrl, {
          title: baseName(filePath),
          filePath,
          openInRightSplit: options?.openInRightSplit,
        });
        return;
      }
      const viewMode =
        options?.viewMode ??
        (MARKDOWN_EXT_RE.test(filePath) ? 'preview' : 'source');
      promoteOrOpen(
        {
          id: `file:${filePath}`,
          kind: 'file',
          title: baseName(filePath),
          filePath,
          viewMode,
          sessionId: contextSessionId ?? undefined,
          worktreeId: effectiveWorktreeId ?? undefined,
        },
        options?.openInRightSplit,
      );
    },
    [
      contextSessionId,
      effectiveWorktreeId,
      effectiveWorktreePath,
      openBrowser,
      promoteOrOpen,
      wbActions,
    ],
  );

  const query = launcherQuery.trim();
  const needle = query.toLowerCase();
  const matches = useCallback(
    (haystack: string) => !needle || haystack.toLowerCase().includes(needle),
    [needle],
  );

  const urlRow: LauncherRow | null = useMemo(() => {
    if (!isUrlOrFileUrl(query)) return null;
    const normalized = normalizeOmniboxUrl(query);
    return {
      id: 'open-url',
      icon: <Globe aria-hidden className="size-4" />,
      label: pick({ zh: '打开网址', en: 'Open URL' }),
      sub: normalized,
      monoSub: true,
      canSplit: true,
      onSelect: (split) => {
        openBrowser(normalized, { openInRightSplit: split });
      },
    };
  }, [openBrowser, pick, query]);

  const botHarnessLabel = bot ? harnessText(bot.default_harness_id) : '';
  const botSubtitle = bot
    ? [pureBotName(bot.name), botHarnessLabel, bot.default_model]
        .filter(Boolean)
        .join(' · ')
    : undefined;

  const quickActionRows: LauncherRow[] = useMemo(() => {
    const items: LauncherRow[] = [
      {
        id: 'new-chat',
        icon: <MessageSquarePlus aria-hidden className="size-4" />,
        label: pick({ zh: '新建对话', en: 'New Chat' }),
        sub: botSubtitle,
        canSplit: true,
        onSelect: (split) => {
          const seq = Date.now().toString(36);
          promoteOrOpen(
            {
              id: `draft:${botId ?? 'default'}:${seq}`,
              kind: 'draft',
              title: pick({ zh: '新子会话', en: 'New chat' }),
              botId: botId ?? undefined,
            },
            split,
          );
        },
      },
    ];

    if (effectiveWorktreeId) {
      items.push({
        id: 'review-changes',
        icon: <FileDiff aria-hidden className="size-4" />,
        label: pick({ zh: '变更审查', en: 'Review Changes' }),
        sub: boundWorktree?.branch || undefined,
        monoSub: true,
        canSplit: true,
        onSelect: (split) => {
          openWorkspaceFile(firstFilePath, {
            viewMode: 'diff',
            openTree: true,
            openInRightSplit: split,
          });
        },
      });
    }

    items.push(
      {
        id: 'open-file',
        icon: <FileCode2 aria-hidden className="size-4" />,
        label: pick({ zh: '打开文件', en: 'Open File' }),
        sub: baseName(firstFilePath),
        monoSub: true,
        canSplit: true,
        onSelect: (split) => {
          openWorkspaceFile(firstFilePath, {
            viewMode: 'source',
            openTree: true,
            openInRightSplit: split,
          });
        },
      },
      {
        id: 'terminal',
        icon: <Terminal aria-hidden className="size-4" />,
        label: pick({ zh: '终端', en: 'Terminal' }),
        sub: defaultProjectPath ? shortenPath(defaultProjectPath) : undefined,
        monoSub: true,
        canSplit: true,
        onSelect: (split) => {
          const seq = Date.now().toString(36);
          const tid = `term_${botId ?? 'default'}_${seq}`;
          promoteOrOpen(
            {
              id: `term:${tid}`,
              kind: 'terminal',
              terminalId: tid,
              title: pick({ zh: '终端', en: 'Terminal' }),
              sessionId: contextSessionId ?? undefined,
              worktreeId: effectiveWorktreeId ?? undefined,
            },
            split,
          );
        },
      },
      {
        id: 'browser',
        icon: <Globe aria-hidden className="size-4" />,
        label: pick({ zh: '内置浏览器', en: 'Browser' }),
        sub: browserUrl || undefined,
        monoSub: true,
        canSplit: true,
        onSelect: (split) => {
          openBrowser(browserUrl, { openInRightSplit: split });
        },
      },
    );

    return items.filter((row) => matches(`${row.label} ${row.sub ?? ''}`));
  }, [
    botId,
    botSubtitle,
    boundWorktree?.branch,
    browserUrl,
    contextSessionId,
    defaultProjectPath,
    effectiveWorktreeId,
    firstFilePath,
    matches,
    openBrowser,
    openWorkspaceFile,
    pick,
    promoteOrOpen,
  ]);

  const botSubSessions = useMemo(
    () =>
      sessions
        .filter(
          (s) =>
            s.bot_id === botId && s.session_kind !== 'home' && !s.archived_at,
        )
        .sort(
          (a, b) =>
            new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime(),
        ),
    [botId, sessions],
  );

  const filteredSessions = useMemo(
    () =>
      botSubSessions.filter((s) =>
        matches(`${s.title} ${s.last_suggestion ?? ''}`),
      ),
    [botSubSessions, matches],
  );

  const recentChatRows: LauncherRow[] = useMemo(
    () =>
      filteredSessions.slice(0, 4).map((s) => {
        const runStatus = s.active_run?.status;
        const statusDot =
          runStatus === 'waiting_for_user'
            ? 'needs-you'
            : runStatus === 'running' || runStatus === 'queued'
              ? 'running'
              : undefined;
        return {
          id: `chat:${s.id}`,
          icon: <MessageSquare aria-hidden className="size-3.5" />,
          label: s.title.trim() || pick({ zh: '新对话', en: 'New chat' }),
          badge: formatCompactAge(s.updated_at),
          statusDot,
          canSplit: true,
          onSelect: (split) => {
            promoteOrOpen(
              {
                id: `session:${s.id}`,
                kind: 'session',
                sessionId: s.id,
                title: s.title.trim() || pick({ zh: '新对话', en: 'New chat' }),
                botId: botId ?? undefined,
              },
              split,
            );
            if (!split && targetPane === 'primary') {
              navigateSession(s.id);
            }
          },
        };
      }),
    [botId, filteredSessions, pick, promoteOrOpen, targetPane],
  );

  const fileRows: LauncherRow[] = useMemo(() => {
    const filtered = filePaths.filter((filePath) =>
      matches(`${baseName(filePath)} ${filePath}`),
    );
    const limit = query ? 12 : 6;
    return filtered.slice(0, limit).map((filePath) => {
      const name = baseName(filePath);
      const dir = filePath.includes('/')
        ? filePath.slice(0, filePath.lastIndexOf('/'))
        : '';
      return {
        id: `file:${filePath}`,
        icon: <FileCode2 aria-hidden className="size-3.5" />,
        label: name,
        sub: dir || undefined,
        monoLabel: true,
        monoSub: true,
        canSplit: true,
        onSelect: (split) => {
          openWorkspaceFile(filePath, { openInRightSplit: split });
        },
      };
    });
  }, [filePaths, matches, openWorkspaceFile, query]);

  const prRows: LauncherRow[] = useMemo(
    () =>
      (prsQuery.data?.items ?? [])
        .map((pr) => {
          const label = `#${pr.number} ${pr.title}`;
          const sub = `${pr.head_branch} → ${pr.base_branch}`;
          return {
            id: `pr:${pr.number}`,
            icon: <GitPullRequest aria-hidden className="size-3.5" />,
            label,
            sub,
            monoLabel: true,
            onSelect: () => {
              wbActions.openPanelTab({
                id: `pr:${pr.number}`,
                kind: 'pr',
                pr: String(pr.number),
              });
            },
          } satisfies LauncherRow;
        })
        .filter((row) => matches(`${row.label} ${row.sub}`)),
    [matches, prsQuery.data?.items, wbActions],
  );

  const botMemoryCount = botDetailQuery.data?.memory_stats.topic_count ?? 0;
  const botResourceRows: LauncherRow[] = useMemo(() => {
    if (!bot) return [];
    const items: LauncherRow[] = [
      {
        id: `soul:${bot.id}`,
        icon: <BookOpen aria-hidden className="size-3.5" />,
        label: 'SOUL.md',
        sub: pureBotName(bot.name),
        monoLabel: true,
        onSelect: () => {
          getPrefsActions().setRightPanelOpen(true);
          wbActions.setInspectorTab('memory');
        },
      },
      {
        id: `memory:${bot.id}`,
        icon: <Brain aria-hidden className="size-3.5" />,
        label: t('bot.memory'),
        sub: `${botMemoryCount} ${t('bot.items')}`,
        onSelect: () => {
          getPrefsActions().setRightPanelOpen(true);
          wbActions.setInspectorTab('memory');
        },
      },
      {
        id: `settings:${bot.id}`,
        icon: <Settings aria-hidden className="size-3.5" />,
        label: t('bot.agentAndModel'),
        sub: `${botHarnessLabel}${bot.default_model ? ` · ${bot.default_model}` : ''}`,
        onSelect: () => {
          getPrefsActions().setRightPanelOpen(true);
          wbActions.setInspectorTab('settings');
        },
      },
    ];
    return items.filter((row) => matches(`${row.label} ${row.sub ?? ''}`));
  }, [bot, botHarnessLabel, botMemoryCount, matches, t, wbActions]);

  const workflowRows: LauncherRow[] = useMemo(
    () =>
      workflows
        .map((wf) => {
          const wfBot = botById.get(wf.bot_id);
          return {
            id: `wf:${wf.id}`,
            icon: <Workflow aria-hidden className="size-3.5" />,
            label: wf.name,
            sub: wf.schedule_expr ?? wf.trigger_kind,
            badge: pureBotName(wfBot?.name ?? wf.bot_id),
            onSelect: () => {
              void routerNavigate(paths.workflows.getHref());
            },
          } satisfies LauncherRow;
        })
        .filter((row) => matches(`${row.label} ${row.sub} ${row.badge}`)),
    [botById, matches, routerNavigate, workflows],
  );

  const orderedRows: LauncherRow[] = useMemo(
    () => [
      ...(urlRow ? [urlRow] : []),
      ...quickActionRows,
      ...recentChatRows,
      ...fileRows,
      ...prRows,
      ...botResourceRows,
      ...workflowRows,
    ],
    [
      botResourceRows,
      fileRows,
      prRows,
      quickActionRows,
      recentChatRows,
      urlRow,
      workflowRows,
    ],
  );

  // Clamp activeIndex whenever filtered results change
  const clampedActiveIndex =
    orderedRows.length === 0
      ? -1
      : Math.min(Math.max(0, activeIndex), orderedRows.length - 1);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  useEffect(() => {
    const activeRow =
      clampedActiveIndex >= 0 ? orderedRows[clampedActiveIndex] : undefined;
    if (!activeRow) return;
    const node = rowRefs.current.get(activeRow.id);
    if (node && typeof node.scrollIntoView === 'function') {
      node.scrollIntoView({ block: 'nearest' });
    }
  }, [clampedActiveIndex, orderedRows]);

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      if (orderedRows.length > 0) {
        setActiveIndex((prev) => (prev + 1) % orderedRows.length);
      }
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      if (orderedRows.length > 0) {
        setActiveIndex(
          (prev) => (prev - 1 + orderedRows.length) % orderedRows.length,
        );
      }
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      if (query) {
        wbActions.setLauncherQuery('');
        return;
      }
      if (botId && launcherTabId) {
        wbActions.closeSpaceTab(botSpaceKey(botId), targetPane, launcherTabId);
      }
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      const split = event.metaKey || event.ctrlKey;
      const targetRow =
        clampedActiveIndex >= 0
          ? orderedRows[clampedActiveIndex]
          : orderedRows[0];
      targetRow?.onSelect(split);
    }
  };

  const indexById = useMemo(() => {
    const map = new Map<string, number>();
    orderedRows.forEach((row, idx) => {
      map.set(row.id, idx);
    });
    return map;
  }, [orderedRows]);

  const renderRow = (row: LauncherRow) => {
    const rowIndex = indexById.get(row.id) ?? -1;
    const isActive = rowIndex === clampedActiveIndex;
    return (
      <div
        key={row.id}
        data-active={isActive ? 'true' : 'false'}
        onMouseEnter={() => {
          if (rowIndex >= 0 && rowIndex !== clampedActiveIndex) {
            setActiveIndex(rowIndex);
          }
        }}
        className={cn(
          'group flex h-[34px] w-full min-w-0 items-center rounded-[7px] pr-1.5 transition-none',
          isActive
            ? 'bg-accent text-foreground'
            : 'text-foreground hover:bg-accent/65',
        )}
      >
        <button
          ref={(node) => {
            if (node) rowRefs.current.set(row.id, node);
            else rowRefs.current.delete(row.id);
          }}
          type="button"
          data-testid={`launcher-row-${row.id}`}
          onClick={(event) => {
            event.preventDefault();
            row.onSelect(event.metaKey || event.ctrlKey);
          }}
          className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-3 px-3 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
        >
          <span className="inline-flex size-4 shrink-0 items-center justify-center text-muted-foreground group-data-[active=true]:text-foreground">
            {row.statusDot === 'needs-you' ? (
              <span
                aria-hidden
                className="size-2 rounded-full bg-warning-dot"
              />
            ) : row.statusDot === 'running' ? (
              <span aria-hidden className="size-2 rounded-full bg-running" />
            ) : (
              row.icon
            )}
          </span>
          <span
            className={cn(
              'shrink-0 truncate text-sm font-medium text-foreground',
              !row.sub && 'min-w-0 flex-1',
              row.monoLabel && 'font-mono text-xs',
            )}
          >
            {row.label}
          </span>
          {row.sub ? (
            <span
              className={cn(
                'ml-auto min-w-0 truncate text-xs text-muted-foreground',
                row.monoSub ? 'max-w-[240px] font-mono' : 'max-w-[220px]',
              )}
            >
              {row.sub}
            </span>
          ) : null}
          {row.badge ? (
            <span className="ml-auto shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
              {row.badge}
            </span>
          ) : null}
        </button>

        {row.canSplit ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                data-testid={`launcher-split-${row.id}`}
                aria-label={pick({
                  zh: `在右分屏打开 ${row.label}`,
                  en: `Open ${row.label} in right split`,
                })}
                onClick={(event) => {
                  event.stopPropagation();
                  row.onSelect(true);
                }}
                className={cn(
                  'inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-[5px] text-muted-foreground hover:bg-background/80 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  isActive
                    ? 'opacity-100'
                    : 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100',
                )}
              >
                <Columns2 aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="right">
              {pick({ zh: '在右分屏打开', en: 'Open in right split' })}
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>
    );
  };

  return (
    <div
      data-testid="new-tab-launcher"
      data-launcher-pane={targetPane}
      className="h-full w-full overflow-x-hidden overflow-y-auto overscroll-contain bg-background"
    >
      <div className="mx-auto flex w-full max-w-[520px] min-w-0 flex-col px-6 pt-[min(11vh,72px)] pb-12">
        {/* Top Pill Omnibox */}
        <label className="flex h-10 w-full min-w-0 items-center gap-2.5 rounded-full border border-border bg-card px-4 text-muted-foreground focus-within:border-ring focus-within:bg-background focus-within:text-foreground">
          <Search aria-hidden className="size-4 shrink-0" />
          <span className="sr-only">
            {pick({
              zh: '搜索文件、对话，或输入网址…',
              en: 'Search files, chats, or enter a URL…',
            })}
          </span>
          <input
            ref={inputRef}
            type="text"
            data-testid="new-tab-launcher-input"
            value={launcherQuery}
            onChange={(event) => {
              wbActions.setLauncherQuery(event.target.value);
            }}
            onKeyDown={handleKeyDown}
            placeholder={pick({
              zh: '搜索文件、对话，或输入网址…',
              en: 'Search files, chats, or enter a URL…',
            })}
            autoComplete="off"
            spellCheck={false}
            className="min-w-0 flex-1 border-0 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
        </label>

        {/* Dynamic URL Row + Quick Actions */}
        {urlRow || quickActionRows.length > 0 ? (
          <div className="mt-4 flex min-w-0 flex-col gap-0.5">
            {urlRow ? renderRow(urlRow) : null}
            {quickActionRows.map((row) => renderRow(row))}
          </div>
        ) : null}

        {/* Section A: Recent Chats */}
        {recentChatRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={pick({ zh: '最近对话', en: 'Recent Chats' })}
              count={filteredSessions.length}
            />
            {recentChatRows.map((row) => renderRow(row))}
            {filteredSessions.length > 4 ? (
              <button
                type="button"
                data-testid="launcher-see-all-chats"
                onClick={() => {
                  getPrefsActions().setRightPanelOpen(true);
                  wbActions.setInspectorTab('chats');
                }}
                className="mt-0.5 flex h-8 w-full cursor-pointer items-center gap-1.5 rounded-[7px] px-3 text-left text-xs font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground"
              >
                <span>{pick({ zh: '查看全部会话', en: 'See all chats' })}</span>
                <ChevronRight aria-hidden className="size-3.5" />
              </button>
            ) : null}
          </section>
        ) : null}

        {/* Section B: Project Files */}
        {fileRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={pick({ zh: '项目文件', en: 'Files' })}
              count={fileRows.length}
            />
            {fileRows.map((row) => renderRow(row))}
          </section>
        ) : null}

        {/* Section C: Pull Requests */}
        {prRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('panel.pullRequests')}
              count={prRows.length}
            />
            {prRows.map((row) => renderRow(row))}
          </section>
        ) : null}

        {/* Section D: Bot Resources */}
        {botResourceRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('panel.botResources')}
              count={botResourceRows.length}
            />
            {botResourceRows.map((row) => renderRow(row))}
          </section>
        ) : null}

        {/* Section E: Workflows */}
        {workflowRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('nav.workflows')}
              count={workflowRows.length}
            />
            {workflowRows.map((row) => renderRow(row))}
          </section>
        ) : null}

        {orderedRows.length === 0 ? (
          <div className="mt-6 px-3 text-xs text-muted-foreground">
            {pick({
              zh: '未找到匹配的文件或对话',
              en: 'No matching files or chats',
            })}
          </div>
        ) : null}
      </div>
    </div>
  );
}
