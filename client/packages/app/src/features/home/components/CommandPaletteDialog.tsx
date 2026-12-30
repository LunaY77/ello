import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  BarChart3,
  BellOff,
  CalendarClock,
  Folder,
  FolderPlus,
  GitBranch,
  GitBranchPlus,
  Globe,
  Home,
  Keyboard,
  Layers,
  LayoutGrid,
  MessageSquare,
  MessageSquarePlus,
  Moon,
  Plug,
  Plus,
  Search,
  Server,
  Settings,
  Sun,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent as ReactClipboardEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from 'react';
import { createPortal, flushSync } from 'react-dom';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { StatusDot } from '@/components/status';
import { useResolvedTheme } from '@/components/theme';
import { RelativeTime } from '@/components/time';
import { Kbd } from '@/components/ui/kbd';
import { paths } from '@/config/paths';
import {
  buildAttentionDeckQueueOrder,
  formatAttentionKindLabel,
  useAttention,
} from '@/features/approvals';
import {
  queryKeys,
  useBootstrap,
  useBootstrapWorktrees,
  useBots,
  useProjects,
  useSessions,
  useShell,
} from '@/features/connection';
import { resolveDefaultSessionWorkspace } from '@/features/session';
import {
  CreateWorktreeDialog,
  type CreateWorktreesInput,
} from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { Bot, NestedRepoInfo, Project, Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, navigateTo } from '@/lib/navigation';
import { useDialog, useOverlaysActions } from '@/store/overlays';
import { useIsDndActive, usePrefsActions } from '@/store/prefs';
import { cn } from '@/utils/cn';

type PaletteGroup =
  'needs_you' | 'bots' | 'sessions' | 'workspaces' | 'commands';

type FilterChip = { kind: 'bots' } | { kind: 'bot'; bot: Bot };

interface PaletteItem {
  id: string;
  group: PaletteGroup;
  label: string;
  subtitle?: string;
  kindBadge?: string;
  shortcutBadge?: string;
  accentLink?: boolean;
  archived?: boolean;
  timestamp?: string;
  icon: ReactNode;
  onSelect: () => void | Promise<void>;
}

const DEBOUNCE_MS = 120;
const MAX_UNFILTERED_NEEDS_YOU = 3;
const AT_BOT_PREFIX_RE = /^@([a-zA-Z0-9_-]+)(?:\s+(.*)|\s*)$/;

/**
 * 匹配输入框键入或粘贴的 `^@([a-zA-Z0-9_-]+)\s*` 前缀，命中已知未归档 Bot 时自动转为单 Bot 过滤芯片。
 */
function parsePastedBotMention(
  rawValue: string,
  bots: readonly Bot[],
): { bot: Bot; remainder: string } | null {
  const match = AT_BOT_PREFIX_RE.exec(rawValue);
  if (!match) return null;
  const token = (match[1] ?? '').trim().toLowerCase();
  if (!token) return null;
  const remainder = (match[2] ?? '').trimStart();

  const matched = bots.find((bot) => {
    if (bot.archived_at) return false;
    const cleanName = bot.name.trim().replace(/^@+/, '').toLowerCase();
    const compactName = cleanName.replace(/\s+/g, '-');
    return (
      cleanName === token ||
      compactName === token ||
      bot.id.toLowerCase() === token
    );
  });
  return matched ? { bot: matched, remainder } : null;
}

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

export interface CommandPaletteDialogProps {
  /** 供 Storybook 受控展示，避免依赖全局 uiStore。 */
  openOverride?: boolean;
  onCloseOverride?: () => void;
  /** 供 Storybook 禁用 Portal 以便在画布内居中展示。 */
  disablePortal?: boolean;
}

/**
 * C28：0ms 瞬开全局命令面板（⌘K）。
 * - 独立 Portal 零动画表面，对称维护 nativeBrowserOccludedCount 避让 Electron WebContentsView；
 * - 手工 Focus Trap + 关闭后 rAF 还原焦点；
 * - rAF 延迟挂列表 + onKeyDown 内 flushSync 防丢键（绝不在 useEffect/渲染体调用 flushSync）；
 * - 接入 GET /v1/sessions（include_archived=true, include_home=true, bot_id）；
 * - `@` 过滤芯片、5 大有序分组、onMouseMove 坐标防抢焦、⌘1–9 直达与 Raycast 双区 Hint Footer。
 */
export function CommandPaletteDialog({
  openOverride,
  onCloseOverride,
  disablePortal = false,
}: CommandPaletteDialogProps = {}) {
  const storeOpen = useDialog() === 'palette';
  const open = openOverride ?? storeOpen;
  const openDialog = useOverlaysActions().openDialog;
  const openDeckItem = useOverlaysActions().openDeckItem;
  const openSettings = useOverlaysActions().openSettings;

  // 命令面板打开期间对称避让原生浏览器 WebContentsView
  useNativeBrowserOcclusion(open);

  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots } = useBots({ include_paused: true });
  const { projects } = useProjects();
  const { data: bootstrap } = useBootstrap();
  const worktrees = useBootstrapWorktrees();
  const attention = useAttention();
  const { sessions: cachedSessions } = useSessions({
    include_archived: true,
    include_home: true,
    limit: 50,
  });

  const { locale, setLocale, t, pick } = useI18n();
  const resolvedTheme = useResolvedTheme();
  const setTheme = usePrefsActions().setTheme;
  const dndActive = useIsDndActive();
  const setDnd = usePrefsActions().setDnd;

  const [query, setQuery] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [chip, setChip] = useState<FilterChip | null>(null);
  const [activeIndex, setActiveIndex] = useState(0);
  const [listReady, setListReady] = useState(false);

  // Create Worktree modal state (zero-disconnect after removing sidebar Projects tree)
  const [createWtOpen, setCreateWtOpen] = useState(false);
  const [createWtProjectId, setCreateWtProjectId] = useState<string | null>(
    null,
  );
  const [createWtRepos, setCreateWtRepos] = useState<NestedRepoInfo[]>([]);

  const panelRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const lastMousePosRef = useRef<{ x: number; y: number } | null>(null);

  const close = useCallback(() => {
    setQuery('');
    setDebouncedQuery('');
    setChip(null);
    setActiveIndex(0);
    setListReady(false);
    if (onCloseOverride) {
      onCloseOverride();
    } else {
      openDialog(null);
    }
  }, [onCloseOverride, openDialog]);

  // 120ms 防抖（空查询即时清空复用缓存）
  useEffect(() => {
    if (!query.trim()) {
      setDebouncedQuery('');
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(query.trim());
    }, DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [query]);

  // 焦点保存与 rAF 还原 + rAF 延迟挂列表
  useEffect(() => {
    if (!open) return;

    previousFocusRef.current =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    inputRef.current?.focus();

    let cancelled = false;
    const rafId = window.requestAnimationFrame(() => {
      if (!cancelled) {
        setListReady(true);
      }
    });

    return () => {
      cancelled = true;
      window.cancelAnimationFrame(rafId);
      const prev = previousFocusRef.current;
      previousFocusRef.current = null;
      if (prev && prev.isConnected) {
        window.requestAnimationFrame(() => {
          prev.focus();
        });
      }
    };
  }, [open]);

  // 接入 GET /v1/sessions（全量含归档 + Home + bot_id）
  const activeBotFilterId = chip?.kind === 'bot' ? chip.bot.id : undefined;
  const shouldFetchRemote =
    open &&
    shell !== null &&
    (debouncedQuery.length > 0 || activeBotFilterId !== undefined);

  const remoteSessionsQuery = useQuery({
    queryKey: [
      'palette-sessions',
      debouncedQuery,
      activeBotFilterId ?? null,
    ] as const,
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('disconnected');
      return shell.api.listSessions(
        {
          q: debouncedQuery || undefined,
          bot_id: activeBotFilterId,
          include_archived: true,
          include_home: true,
          limit: 50,
        },
        signal,
      );
    },
    enabled: shouldFetchRemote,
    staleTime: 5_000,
  });

  const effectiveSessions: readonly Session[] = useMemo(() => {
    if (shouldFetchRemote && remoteSessionsQuery.data) {
      return remoteSessionsQuery.data.items;
    }
    if (activeBotFilterId) {
      return cachedSessions.filter((s) => s.bot_id === activeBotFilterId);
    }
    return cachedSessions;
  }, [
    activeBotFilterId,
    cachedSessions,
    remoteSessionsQuery.data,
    shouldFetchRemote,
  ]);

  // 懒加载项目嵌套子仓供 CreateWorktreeDialog 使用
  const selectedCreateProject: Project | null = useMemo(() => {
    if (!createWtOpen) return null;
    return (
      projects.find((p) => p.id === createWtProjectId) ?? projects[0] ?? null
    );
  }, [createWtOpen, createWtProjectId, projects]);

  useEffect(() => {
    if (!createWtOpen || !selectedCreateProject) {
      setCreateWtRepos([]);
      return;
    }
    const fallbackRepo: NestedRepoInfo = {
      rel_path: '.',
      path: selectedCreateProject.root_path,
      branch: selectedCreateProject.default_branch ?? 'main',
      default_branch: selectedCreateProject.default_branch ?? 'main',
      is_dirty: false,
      is_worktree: false,
    };
    if (!shell) {
      setCreateWtRepos([fallbackRepo]);
      return;
    }
    let active = true;
    void shell.api
      .listProjectRepos(selectedCreateProject.id)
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
  }, [createWtOpen, selectedCreateProject, shell]);

  const handleOpenProject = useCallback(
    async (
      projectId: string,
      defaultBotId: string | null | undefined,
      specificWorktreeId?: string | null,
    ) => {
      close();
      const latest = cachedSessions.find((session) => {
        if (session.session_kind !== 'project' || session.archived_at) {
          return false;
        }
        if (specificWorktreeId) {
          return session.worktree_id === specificWorktreeId;
        }
        return session.project_id === projectId;
      });
      if (latest) {
        navigate(latest.id);
        return;
      }
      if (!shell) return;
      const targetBotId = defaultBotId || bots[0]?.id;
      if (!targetBotId) {
        toast.info(t('home.needBot'));
        return;
      }
      const projSummary = bootstrap?.projects.find((p) => p.id === projectId);
      const targetWorktreeId =
        specificWorktreeId !== undefined
          ? specificWorktreeId
          : ((
              projSummary?.worktrees.find((w) => w.is_primary) ??
              projSummary?.worktrees[0]
            )?.id ?? null);
      try {
        const created = await shell.api.createSession({
          bot_id: targetBotId,
          project_id: projectId,
          worktree_id: targetWorktreeId,
          session_kind: 'project',
          title: '',
        });
        void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
        navigate(created.id);
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [bootstrap?.projects, bots, cachedSessions, close, queryClient, shell, t],
  );

  const handleTriggerCreateWorktree = useCallback(() => {
    close();
    if (projects.length === 0) {
      toast.info(t('palette.needProjectFirst'));
      openDialog('add-project');
      return;
    }
    setCreateWtProjectId(projects[0]?.id ?? null);
    setCreateWtOpen(true);
  }, [close, openDialog, projects, t]);

  const handleCreateWorktrees = useCallback(
    async (input: CreateWorktreesInput) => {
      if (!shell) return;
      try {
        await shell.api.createWorktree(input.projectId, {
          branch: input.name,
          create_branch: true,
          start_from_remote: false,
          base_branch: input.baseBranch,
          repo_rel_paths: [...input.repos],
          owner_bot_id: input.ownerBotId,
        });
        await queryClient.invalidateQueries({
          queryKey: queryKeys.bootstrap(),
        });
        setCreateWtOpen(false);
        toast.success(t('wt.created', { n: String(input.repos.length) }));
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [queryClient, shell, t],
  );

  const handleQuickNewChat = useCallback(async () => {
    close();
    if (!shell) return;
    const targetBot = chip?.kind === 'bot' ? chip.bot : bots[0];
    if (!targetBot) {
      toast.info(t('home.needBot'));
      return;
    }
    const workspace = resolveDefaultSessionWorkspace({
      bot: targetBot,
      worktrees,
    });
    try {
      const created = await shell.api.createSession({
        bot_id: targetBot.id,
        project_id: workspace.projectId,
        worktree_id: workspace.worktreeId,
        session_kind: 'project',
        title: '',
      });
      await queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
      navigate(created.id);
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    }
  }, [bots, chip, close, queryClient, shell, t, worktrees]);

  const [focusInputSeq, setFocusInputSeq] = useState(0);

  useEffect(() => {
    if (open && focusInputSeq > 0) {
      inputRef.current?.focus();
    }
  }, [focusInputSeq, open]);

  // 组装 5 大有序分组
  const items = useMemo<PaletteItem[]>(() => {
    const q = query.trim().toLowerCase();
    const result: PaletteItem[] = [];
    const botLabelById = new Map<string, string>(
      bots.map((b) => [b.id, b.name]),
    );
    const resolveSessionBotLabel = (session: {
      bot_id: string | null;
      bot_name: string;
    }) =>
      (session.bot_id ? botLabelById.get(session.bot_id) : undefined) ??
      session.bot_name;

    // `@` 处于 Bots 选择芯片时，优先只列出可收窄的 Bots（展示纯名，保留 `@` 触发芯片交互）
    if (chip?.kind === 'bots') {
      for (const bot of bots) {
        if (bot.archived_at) continue;
        const botName = bot.name;
        const hay = `${botName} ${bot.role}`.toLowerCase();
        if (q && !hay.includes(q)) continue;
        result.push({
          id: `pick-bot:${bot.id}`,
          group: 'bots',
          label: botName,
          subtitle: bot.role,
          icon: (
            <BotAvatar
              botId={bot.id}
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              name={botName}
              size="xs"
            />
          ),
          onSelect: () => {
            setChip({ kind: 'bot', bot });
            setQuery('');
            setActiveIndex(0);
            setFocusInputSeq((seq) => seq + 1);
          },
        });
      }
      return result;
    }

    // 1. Needs you（由统一 useAttention() 去重并按等待最久排前提供；无搜索词时最多展示 3 条 + 第 4 行「查看全部 N 项」）
    const attentionQueueOrder = buildAttentionDeckQueueOrder(attention.items);
    const seenNeedsYou = new Set<string>();
    const allNeedsYouItems: PaletteItem[] = [];
    for (const entry of attention.items) {
      if (chip?.kind === 'bot' && entry.botId !== chip.bot.id) continue;
      const botLabel = botLabelById.get(entry.botId) ?? entry.botName ?? '';
      const kindBadge = formatAttentionKindLabel(entry.inboxKind, locale);
      const label =
        entry.title.trim() || entry.summary.trim() || t('palette.needsYou');
      const hay =
        `${label} ${entry.summary} ${kindBadge} ${entry.workItem?.description ?? ''} ${botLabel}`.toLowerCase();
      if (q && !hay.includes(q)) continue;
      if (entry.sessionId) seenNeedsYou.add(entry.sessionId);
      allNeedsYouItems.push({
        id: entry.id,
        group: 'needs_you',
        label,
        kindBadge,
        subtitle: botLabel || entry.summary || undefined,
        timestamp: entry.waitingSince,
        icon: <StatusDot status="needs_you" />,
        onSelect: () => {
          close();
          openDeckItem(entry.deckTargetId, attentionQueueOrder);
        },
      });
    }
    for (const session of effectiveSessions) {
      if (session.active_run?.status !== 'waiting_for_user') continue;
      if (seenNeedsYou.has(session.id)) continue;
      const botLabel = resolveSessionBotLabel(session);
      const label = session.title.trim() || botLabel;
      const hay = `${label} ${botLabel} ${session.bot_name}`.toLowerCase();
      if (q && !hay.includes(q)) continue;
      allNeedsYouItems.push({
        id: `waiting:${session.id}`,
        group: 'needs_you',
        label,
        subtitle: botLabel || undefined,
        timestamp: session.updated_at,
        icon: <StatusDot status="needs_you" />,
        onSelect: () => {
          close();
          navigate(session.id);
        },
      });
    }

    if (!q && allNeedsYouItems.length > MAX_UNFILTERED_NEEDS_YOU) {
      const totalNeedsYou = allNeedsYouItems.length;
      result.push(...allNeedsYouItems.slice(0, MAX_UNFILTERED_NEEDS_YOU));
      result.push({
        id: 'needs_you:view-all-deck',
        group: 'needs_you',
        label: pick({
          zh: `查看全部 ${totalNeedsYou} 项（打开一叠集中批阅 ↵）`,
          en: `View all ${totalNeedsYou} items (Open review deck ↵)`,
        }),
        shortcutBadge: '⌘⇧D',
        accentLink: true,
        icon: <Layers aria-hidden="true" className="size-3.5 text-link" />,
        onSelect: () => {
          close();
          const firstTarget = attentionQueueOrder[0];
          if (firstTarget) {
            openDeckItem(firstTarget, attentionQueueOrder);
          } else {
            navigateTo(paths.root.getHref());
          }
        },
      });
    } else {
      result.push(...allNeedsYouItems);
    }

    // 2. Bots（未收窄到具体 Bot 时展示纯名）
    if (chip === null) {
      for (const bot of bots) {
        if (bot.archived_at) continue;
        const botName = bot.name;
        const hay = `${botName} ${bot.role}`.toLowerCase();
        if (q && !hay.includes(q)) continue;
        result.push({
          id: `bot:${bot.id}`,
          group: 'bots',
          label: botName,
          subtitle: bot.role,
          icon: (
            <BotAvatar
              botId={bot.id}
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              name={botName}
              size="xs"
            />
          ),
          onSelect: () => {
            close();
            navigateBot(bot.id);
          },
        });
      }
    }

    // 3. Sessions（全量含 Home 与归档会话）
    for (const session of effectiveSessions) {
      if (session.session_kind === 'btw') continue;
      const botLabel = resolveSessionBotLabel(session);
      const title =
        session.title.trim() ||
        (session.session_kind === 'home' ? botLabel : t('nav.newChat'));
      const hay =
        `${title} ${botLabel} ${session.bot_name} ${session.branch ?? ''}`.toLowerCase();
      if (q && !shouldFetchRemote && !hay.includes(q)) continue;
      result.push({
        id: `session:${session.id}`,
        group: 'sessions',
        label: title,
        subtitle: botLabel || undefined,
        archived: Boolean(session.archived_at),
        timestamp: session.updated_at,
        icon:
          session.session_kind === 'home' ? (
            <Home
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ) : (
            <MessageSquare
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
        onSelect: () => {
          close();
          navigate(session.id);
        },
      });
    }

    // 4. Workspaces & Worktrees（未收窄到具体 Bot 时展示）
    if (chip === null) {
      for (const project of projects) {
        const hay = `${project.name} ${project.root_path}`.toLowerCase();
        if (q && !hay.includes(q)) continue;
        result.push({
          id: `project:${project.id}`,
          group: 'workspaces',
          label: project.name,
          subtitle: project.root_path,
          icon: (
            <Folder
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
          onSelect: () => handleOpenProject(project.id, project.default_bot_id),
        });
      }
      for (const wt of worktrees) {
        if (wt.is_primary) continue;
        const label = wt.display_name || wt.name || wt.branch;
        const hay = `${label} ${wt.branch} ${wt.path}`.toLowerCase();
        if (q && !hay.includes(q)) continue;
        const linked = cachedSessions.find(
          (s) => !s.archived_at && s.worktree_id === wt.id,
        );
        result.push({
          id: `wt:${wt.id}`,
          group: 'workspaces',
          label,
          subtitle: wt.branch,
          icon: (
            <GitBranch
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
          onSelect: () => {
            close();
            if (linked) {
              navigate(linked.id);
            } else {
              void handleOpenProject(wt.project_id, wt.owner_bot_id, wt.id);
            }
          },
        });
      }

      const workspaceActions: Omit<PaletteItem, 'group'>[] = [
        {
          id: 'ws:add-project',
          label: t('palette.addProjectEllipsis'),
          icon: (
            <FolderPlus
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
          onSelect: () => {
            close();
            openDialog('add-project');
          },
        },
        {
          id: 'ws:create-worktree',
          label: t('palette.createWorktree'),
          icon: (
            <GitBranchPlus
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
          onSelect: handleTriggerCreateWorktree,
        },
      ];
      for (const action of workspaceActions) {
        if (q && !action.label.toLowerCase().includes(q)) continue;
        result.push({ ...action, group: 'workspaces' });
      }
    }

    // 5. Commands
    const commands: Omit<PaletteItem, 'group'>[] = [
      {
        id: 'cmd:new-bot',
        label: t('nav.newBot'),
        icon: (
          <Plus aria-hidden="true" className="size-3.5 text-muted-foreground" />
        ),
        onSelect: () => {
          close();
          openDialog('new-bot');
        },
      },
      {
        id: 'cmd:new-chat',
        label: t('palette.newChat'),
        icon: (
          <MessageSquarePlus
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: handleQuickNewChat,
      },
      {
        id: 'cmd:mission-control',
        label: pick({ zh: '全局指挥舞台', en: 'Command Stage' }),
        icon: (
          <LayoutGrid
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          navigateTo(paths.root.getHref());
        },
      },
      {
        id: 'cmd:automations',
        label: pick({ zh: '打开自动化', en: 'Open Automations' }),
        icon: (
          <CalendarClock
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          navigateTo(paths.automations.getHref());
        },
      },
      {
        id: 'cmd:connectors',
        label: pick({ zh: '打开连接器', en: 'Open Connectors' }),
        icon: (
          <Plug aria-hidden="true" className="size-3.5 text-muted-foreground" />
        ),
        onSelect: () => {
          close();
          navigateTo(paths.connectors.getHref());
        },
      },
      {
        id: 'cmd:usage',
        label: pick({ zh: '打开用量与成本', en: 'Open Usage & Cost' }),
        icon: (
          <BarChart3
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          openSettings('usage');
        },
      },
      {
        id: 'cmd:shortcuts',
        label: pick({ zh: '键盘快捷键', en: 'Keyboard Shortcuts' }),
        icon: (
          <Keyboard
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          openDialog('shortcuts');
        },
      },
      {
        id: 'cmd:hosts',
        label: pick({
          zh: '切换或添加服务主机',
          en: 'Switch or Add Server Host',
        }),
        icon: (
          <Server
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          openSettings('connections');
        },
      },
      {
        id: 'cmd:theme',
        label: t(
          resolvedTheme === 'dark' ? 'palette.toLight' : 'palette.toDark',
        ),
        icon:
          resolvedTheme === 'dark' ? (
            <Sun
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ) : (
            <Moon
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
          ),
        onSelect: () => {
          setTheme(resolvedTheme === 'dark' ? 'light' : 'dark');
          close();
        },
      },
      {
        id: 'cmd:lang',
        label: t(locale === 'zh-CN' ? 'palette.toEn' : 'palette.toZh'),
        icon: (
          <Globe
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          setLocale(locale === 'zh-CN' ? 'en' : 'zh-CN');
          close();
        },
      },
      {
        id: 'cmd:dnd',
        label: t('palette.toggleDnd'),
        icon: (
          <BellOff
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          const next = !dndActive;
          setDnd({ enabled: next, untilIso: null });
          toast(t(next ? 'palette.dndOn' : 'palette.dndOff'));
          close();
        },
      },
      {
        id: 'cmd:settings',
        label: t('palette.openSettings'),
        icon: (
          <Settings
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
        ),
        onSelect: () => {
          close();
          openSettings('general');
        },
      },
    ];

    if (chip === null) {
      for (const cmd of commands) {
        if (q && !cmd.label.toLowerCase().includes(q)) continue;
        result.push({ ...cmd, group: 'commands' });
      }
    }

    return result;
  }, [
    attention.items,
    bots,
    cachedSessions,
    chip,
    close,
    dndActive,
    effectiveSessions,
    handleOpenProject,
    handleQuickNewChat,
    handleTriggerCreateWorktree,
    locale,
    openDeckItem,
    openDialog,
    openSettings,
    pick,
    projects,
    query,
    resolvedTheme,
    setDnd,
    setLocale,
    setTheme,
    shouldFetchRemote,
    t,
    worktrees,
  ]);

  const safeIndex = items.length > 0 ? activeIndex % items.length : 0;

  const grouped = useMemo(() => {
    const order: PaletteGroup[] = [
      'needs_you',
      'bots',
      'sessions',
      'workspaces',
      'commands',
    ];
    const labels: Record<PaletteGroup, string> = {
      needs_you: t('palette.needsYou'),
      bots: t('nav.bots'),
      sessions: t('palette.sessions'),
      workspaces: t('palette.workspaces'),
      commands: t('palette.commands'),
    };
    return order
      .map((group) => ({
        group,
        label: labels[group],
        items: items
          .map((item, flatIndex) => ({ item, flatIndex }))
          .filter((entry) => entry.item.group === group),
      }))
      .filter((section) => section.items.length > 0);
  }, [items, t]);

  // 面板级键盘处理：Focus Trap、Esc、⌘1–9、@ 芯片、flushSync 防丢键
  const handlePanelKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLDivElement>) => {
      if (event.nativeEvent.isComposing) return;

      if (event.key === 'Escape') {
        event.preventDefault();
        close();
        return;
      }

      // Focus Trap（Tab / Shift+Tab 锁定在面板内）
      if (event.key === 'Tab' && panelRef.current) {
        const focusables = Array.from(
          panelRef.current.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
        );
        if (focusables.length === 0) {
          event.preventDefault();
          return;
        }
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (!first || !last) return;
        const current = document.activeElement;
        if (
          event.shiftKey &&
          (current === first || !panelRef.current.contains(current))
        ) {
          event.preventDefault();
          last.focus();
        } else if (
          !event.shiftKey &&
          (current === last || !panelRef.current.contains(current))
        ) {
          event.preventDefault();
          first.focus();
        }
        return;
      }

      // ⌘1–9 直达前 9 条可见结果
      if (
        (event.metaKey || event.ctrlKey) &&
        event.key >= '1' &&
        event.key <= '9'
      ) {
        const idx = Number(event.key) - 1;
        if (!listReady) {
          flushSync(() => {
            setListReady(true);
          });
        }
        const target = items[idx];
        if (target) {
          event.preventDefault();
          void target.onSelect();
        }
        return;
      }

      // 首帧尚未挂出列表时按下方向键或回车：仅在 onKeyDown 回调内 flushSync 同步挂出
      if (
        event.key === 'ArrowDown' ||
        event.key === 'ArrowUp' ||
        event.key === 'Enter'
      ) {
        if (!listReady) {
          flushSync(() => {
            setListReady(true);
          });
        }
      }

      if (event.key === 'ArrowDown') {
        event.preventDefault();
        if (items.length > 0) {
          setActiveIndex((prev) => (prev + 1) % items.length);
        }
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        if (items.length > 0) {
          setActiveIndex((prev) => (prev - 1 + items.length) % items.length);
        }
        return;
      }
      if (event.key === 'Enter') {
        const target = items[safeIndex];
        if (target) {
          event.preventDefault();
          void target.onSelect();
        }
      }
    },
    [close, items, listReady, safeIndex],
  );

  const handleInputValueChange = useCallback(
    (nextValue: string) => {
      if (chip === null) {
        const parsed = parsePastedBotMention(nextValue, bots);
        if (parsed) {
          setChip({ kind: 'bot', bot: parsed.bot });
          setQuery(parsed.remainder);
          setActiveIndex(0);
          return;
        }
      }
      setQuery(nextValue);
      setActiveIndex(0);
    },
    [bots, chip],
  );

  const handleInputPaste = useCallback(
    (event: ReactClipboardEvent<HTMLInputElement>) => {
      if (chip !== null) return;
      const pasted = event.clipboardData.getData('text');
      if (!pasted) return;
      const input = event.currentTarget;
      const start = input.selectionStart ?? query.length;
      const end = input.selectionEnd ?? query.length;
      const combined = `${query.slice(0, start)}${pasted}${query.slice(end)}`;
      const parsed = parsePastedBotMention(combined, bots);
      if (!parsed) return;
      event.preventDefault();
      setChip({ kind: 'bot', bot: parsed.bot });
      setQuery(parsed.remainder);
      setActiveIndex(0);
    },
    [bots, chip, query],
  );

  const handleInputKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLInputElement>) => {
      if (event.nativeEvent.isComposing) return;
      if (event.key === '@' && query === '' && chip === null) {
        event.preventDefault();
        setChip({ kind: 'bots' });
        setActiveIndex(0);
        return;
      }
      if (event.key === 'Backspace' && query === '' && chip !== null) {
        event.preventDefault();
        setChip(null);
        setActiveIndex(0);
      }
    },
    [chip, query],
  );

  // 防指针抢焦：仅坐标真实移动时更新 activeIndex
  const handleItemMouseMove = useCallback(
    (flatIndex: number, event: ReactMouseEvent<HTMLButtonElement>) => {
      const prev = lastMousePosRef.current;
      if (prev && prev.x === event.clientX && prev.y === event.clientY) {
        return;
      }
      lastMousePosRef.current = { x: event.clientX, y: event.clientY };
      if (flatIndex !== safeIndex) {
        setActiveIndex(flatIndex);
      }
    },
    [safeIndex],
  );

  const paletteOverlay = open ? (
    <div
      data-slot="command-palette-backdrop"
      className={cn(
        disablePortal ? 'relative' : 'fixed inset-0 z-50',
        !disablePortal && 'bg-foreground/15 dark:bg-black/45',
      )}
      onMouseDown={(event) => {
        if (!disablePortal && event.target === event.currentTarget) {
          close();
        }
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label={t('palette.dialogLabel')}
        data-slot="command-palette"
        onKeyDown={handlePanelKeyDown}
        className={cn(
          disablePortal
            ? 'mx-auto w-[min(600px,100%)]'
            : 'fixed inset-x-0 top-[14vh] z-50 mx-auto w-[min(600px,calc(100vw-32px))]',
          'overflow-hidden rounded-[10px] border border-border bg-popover text-popover-foreground shadow-[0_12px_36px_-8px_color-mix(in_srgb,var(--foreground)_18%,transparent)] dark:shadow-[0_16px_48px_-8px_color-mix(in_srgb,black_62%,transparent)]',
        )}
      >
        {/* 顶部输入槽 + @ 过滤芯片 */}
        <div className="flex h-11 items-center gap-2 border-b border-border px-3">
          <Search
            aria-hidden="true"
            className="size-4 shrink-0 text-muted-foreground"
          />
          {chip ? (
            <span
              data-testid="palette-filter-chip"
              className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[var(--r-sm)] bg-secondary px-1.5 text-xs font-medium text-foreground"
            >
              <span>
                {chip.kind === 'bots'
                  ? t('palette.filterBotsChip')
                  : chip.bot.name}
              </span>
              <button
                type="button"
                aria-label={t('common.clearAll')}
                onClick={() => {
                  setChip(null);
                  setActiveIndex(0);
                  inputRef.current?.focus();
                }}
                className="inline-flex size-3.5 items-center justify-center rounded text-muted-foreground hover:text-foreground"
              >
                <X aria-hidden="true" className="size-2.5" />
              </button>
            </span>
          ) : null}
          <input
            ref={inputRef}
            type="text"
            role="combobox"
            aria-expanded={listReady}
            aria-controls="command-palette-listbox"
            aria-autocomplete="list"
            autoFocus
            value={query}
            placeholder={t('palette.placeholder')}
            aria-label={t('palette.placeholder')}
            onChange={(event) => {
              handleInputValueChange(event.target.value);
            }}
            onPaste={handleInputPaste}
            onKeyDown={handleInputKeyDown}
            className="min-w-0 flex-1 bg-transparent text-[13px] text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
        </div>

        {/* 结果列表（rAF 后一帧挂载，首帧按键 via flushSync 瞬挂） */}
        <div
          id="command-palette-listbox"
          role="listbox"
          aria-label={t('palette.dialogLabel')}
          className="max-h-[min(56vh,400px)] overflow-y-auto p-1.5"
        >
          {!listReady ? (
            <div className="h-12" />
          ) : grouped.length === 0 ? (
            <div className="px-3 py-8 text-center text-xs text-muted-foreground">
              {t('palette.empty')}
            </div>
          ) : (
            grouped.map((section) => (
              <div key={section.group} className="mb-1.5 last:mb-0">
                <div className="px-2 py-1 text-xs font-medium text-muted-foreground">
                  {section.label}
                </div>
                <div className="space-y-px">
                  {section.items.map(({ item, flatIndex }) => {
                    const selected = flatIndex === safeIndex;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-palette-index={flatIndex}
                        data-palette-group={section.group}
                        data-palette-item-id={item.id}
                        onMouseMove={(event) => {
                          handleItemMouseMove(flatIndex, event);
                        }}
                        onClick={() => {
                          void item.onSelect();
                        }}
                        className={cn(
                          'flex h-8 w-full items-center gap-2 rounded-[6px] px-2 text-left text-[13px] outline-none',
                          selected
                            ? 'bg-[color-mix(in_srgb,var(--foreground)_13%,var(--popover))] text-foreground shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--foreground)_12%,transparent)] dark:bg-accent dark:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--foreground)_10%,transparent)]'
                            : 'text-foreground/90',
                        )}
                      >
                        <span className="flex size-5 shrink-0 items-center justify-center">
                          {item.icon}
                        </span>
                        <span
                          className={cn(
                            'min-w-0 flex-1 truncate font-medium',
                            item.accentLink && 'text-link',
                          )}
                        >
                          {item.label}
                        </span>
                        {item.kindBadge ? (
                          <span className="inline-flex h-5 shrink-0 items-center rounded-[var(--radius-sm)] bg-muted px-1.5 text-xs font-medium text-muted-foreground">
                            {item.kindBadge}
                          </span>
                        ) : null}
                        {item.subtitle ? (
                          <span className="max-w-[160px] shrink-0 truncate text-xs text-muted-foreground">
                            {item.subtitle}
                          </span>
                        ) : null}
                        {item.archived ? (
                          <span className="shrink-0 rounded-[var(--r-sm)] bg-secondary px-1 py-px text-xs text-muted-foreground">
                            {t('palette.archivedTag')}
                          </span>
                        ) : null}
                        {item.timestamp ? (
                          <RelativeTime
                            value={item.timestamp}
                            className="shrink-0 text-xs text-muted-foreground tabular-nums"
                          />
                        ) : null}
                        {item.shortcutBadge ? (
                          <Kbd aria-hidden="true" className="shrink-0">
                            {item.shortcutBadge}
                          </Kbd>
                        ) : null}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))
          )}
        </div>

        {/* Raycast 风格双区 Hint Footer */}
        <div className="flex h-8 items-center justify-between border-t border-border bg-sidebar/70 px-3 text-xs text-muted-foreground">
          <div className="flex items-center gap-2">
            <span className="inline-flex items-center gap-1">
              <Kbd>↵</Kbd>
              <span>{t('palette.hintOpen')}</span>
            </span>
            <span aria-hidden="true">·</span>
            <span className="inline-flex items-center gap-1">
              <span
                aria-hidden="true"
                className="pointer-events-none inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-[var(--radius-xs)] border border-foreground/[0.12] bg-paper-inset px-1 font-mono text-xs font-medium text-muted-foreground select-none"
              >
                @
              </span>
              <span>{t('palette.hintFilterBot')}</span>
            </span>
          </div>
          <div className="flex items-center gap-2">
            <span className="inline-flex items-center gap-1">
              <Kbd>↑↓</Kbd>
              <span>{t('palette.hintSelect')}</span>
            </span>
            <span aria-hidden="true">·</span>
            <span className="inline-flex items-center gap-1">
              <Kbd>⌘1–9</Kbd>
              <span>{t('palette.hintJump')}</span>
            </span>
            <span aria-hidden="true">·</span>
            <span className="inline-flex items-center gap-1">
              <Kbd>Esc</Kbd>
              <span>{t('palette.hintClose')}</span>
            </span>
          </div>
        </div>
      </div>
    </div>
  ) : null;

  return (
    <>
      {paletteOverlay
        ? disablePortal
          ? paletteOverlay
          : createPortal(paletteOverlay, document.body)
        : null}

      <CreateWorktreeDialog
        open={createWtOpen}
        onOpenChange={setCreateWtOpen}
        project={selectedCreateProject}
        projects={projects}
        onSelectProject={setCreateWtProjectId}
        repos={createWtRepos}
        bots={bots}
        onCreate={handleCreateWorktrees}
      />
    </>
  );
}
