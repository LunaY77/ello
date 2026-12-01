import { useQuery } from '@tanstack/react-query';
import {
  Folder,
  Globe,
  Inbox,
  MessageSquare,
  Moon,
  Plus,
  Search,
  Sun,
} from 'lucide-react';
import {
  useCallback,
  useMemo,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { useResolvedTheme } from '@/components/theme';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import { paths } from '@/config/paths';
import { queryKeys, useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Page, Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, navigateTo } from '@/lib/navigation';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface PaletteItem {
  id: string;
  group: 'bots' | 'sessions' | 'projects' | 'actions';
  label: string;
  subtitle?: string;
  icon: ReactNode;
  onSelect: () => void | Promise<void>;
}

const ROOT_QUERY = { parent: 'root' } as const;

/** 命令面板（⌘K）：支持对 Bots、对话、项目与快捷操作的即时搜索与键盘导航。 */
export function CommandPaletteDialog() {
  const open = useUiStore((state) => state.dialog === 'palette');
  const openDialog = useUiStore((state) => state.openDialog);
  const shell = useShell();
  const workbench = useWorkbench();
  const { locale, setLocale, t, pick } = useI18n();
  const resolvedTheme = useResolvedTheme();
  const setTheme = usePrefsStore((state) => state.setTheme);

  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);

  const sessionsQuery = useQuery<Page<Session>>({
    queryKey: queryKeys.sessions(ROOT_QUERY),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listSessions({ ...ROOT_QUERY, limit: 50 }, signal);
    },
    enabled: open && shell !== null,
  });

  const close = useCallback(() => {
    openDialog(null);
    setQuery('');
    setActiveIndex(0);
  }, [openDialog]);

  const handleOpenProject = useCallback(
    async (projectId: string, defaultBot: string) => {
      close();
      const allSessions = sessionsQuery.data?.items ?? [];
      const metaMap = workbench.data?.sessionMeta;
      const latest = allSessions.find((session) => {
        const meta = metaMap?.[session.id];
        return (
          meta && !meta.isHome && !meta.archived && meta.projectId === projectId
        );
      });
      if (latest) {
        navigate(latest.id);
        return;
      }
      if (!shell) return;
      try {
        const created = await shell.api.createWorkbenchSession({
          botId: defaultBot || workbench.data?.bots[0]?.id || 'dev-lead',
          projectId,
        });
        await workbench.refresh();
        navigate(created.id);
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      }
    },
    [close, sessionsQuery.data?.items, shell, workbench],
  );

  const items = useMemo<PaletteItem[]>(() => {
    const q = query.trim().toLowerCase();
    const bots = workbench.data?.bots ?? [];
    const projects = workbench.data?.projects ?? [];
    const metaMap = workbench.data?.sessionMeta;
    const sessions = sessionsQuery.data?.items ?? [];

    const result: PaletteItem[] = [];

    for (const bot of bots) {
      const role = pick(bot.role);
      const hay = `@${bot.id} ${bot.role.zh} ${bot.role.en}`.toLowerCase();
      if (q && !hay.includes(q)) continue;
      result.push({
        id: `bot:${bot.id}`,
        group: 'bots',
        label: `@${bot.id}`,
        subtitle: role,
        icon: (
          <BotAvatar
            icon={bot.icon}
            color={bot.color}
            avatar={bot.avatar}
            size="xs"
          />
        ),
        onSelect: () => {
          close();
          navigateBot(bot.id);
        },
      });
    }

    for (const session of sessions) {
      const meta = metaMap?.[session.id];
      if (meta?.isHome || meta?.archived || session.id.startsWith('home-')) {
        continue;
      }
      const title = session.title?.trim() || t('nav.newChat');
      const botId = meta?.botId ?? '';
      const branch = meta?.branch ?? '';
      const hay = `${title} ${botId} ${branch}`.toLowerCase();
      if (q && !hay.includes(q)) continue;
      result.push({
        id: `session:${session.id}`,
        group: 'sessions',
        label: title,
        subtitle: botId ? `@${botId}` : undefined,
        icon: <MessageSquare className="size-3.5 text-muted-foreground" />,
        onSelect: () => {
          close();
          navigate(session.id);
        },
      });
    }

    for (const project of projects) {
      const hay = `${project.name} ${project.path}`.toLowerCase();
      if (q && !hay.includes(q)) continue;
      result.push({
        id: `project:${project.id}`,
        group: 'projects',
        label: project.name,
        subtitle: project.path,
        icon: <Folder className="size-3.5 text-muted-foreground" />,
        onSelect: () => handleOpenProject(project.id, project.defaultBot),
      });
    }

    const actions: Omit<PaletteItem, 'group'>[] = [
      {
        id: 'act:inbox',
        label: t('palette.openInbox'),
        icon: <Inbox className="size-3.5 text-muted-foreground" />,
        onSelect: () => {
          close();
          navigateTo(paths.root.getHref());
        },
      },
      {
        id: 'act:new-bot',
        label: t('nav.newBot'),
        icon: <Plus className="size-3.5 text-muted-foreground" />,
        onSelect: () => {
          setQuery('');
          setActiveIndex(0);
          openDialog('new-bot');
        },
      },
      {
        id: 'act:add-project',
        label: t('nav.addProject'),
        icon: <Folder className="size-3.5 text-muted-foreground" />,
        onSelect: () => {
          setQuery('');
          setActiveIndex(0);
          openDialog('add-project');
        },
      },
      {
        id: 'act:theme',
        label: t(
          resolvedTheme === 'dark' ? 'palette.toLight' : 'palette.toDark',
        ),
        icon:
          resolvedTheme === 'dark' ? (
            <Sun className="size-3.5 text-muted-foreground" />
          ) : (
            <Moon className="size-3.5 text-muted-foreground" />
          ),
        onSelect: () => {
          setTheme(resolvedTheme === 'dark' ? 'light' : 'dark');
          close();
        },
      },
      {
        id: 'act:lang',
        label: t(locale === 'zh-CN' ? 'palette.toEn' : 'palette.toZh'),
        icon: <Globe className="size-3.5 text-muted-foreground" />,
        onSelect: () => {
          setLocale(locale === 'zh-CN' ? 'en' : 'zh-CN');
          close();
        },
      },
    ];

    for (const action of actions) {
      if (q && !action.label.toLowerCase().includes(q)) continue;
      result.push({ ...action, group: 'actions' });
    }

    return result;
  }, [
    close,
    handleOpenProject,
    locale,
    openDialog,
    pick,
    query,
    resolvedTheme,
    sessionsQuery.data?.items,
    setLocale,
    setTheme,
    t,
    workbench.data?.bots,
    workbench.data?.projects,
    workbench.data?.sessionMeta,
  ]);

  const safeIndex = items.length > 0 ? activeIndex % items.length : 0;

  const grouped = useMemo(() => {
    const order: PaletteItem['group'][] = [
      'bots',
      'sessions',
      'projects',
      'actions',
    ];
    const labels: Record<PaletteItem['group'], string> = {
      bots: t('nav.bots'),
      sessions: t('palette.sessions'),
      projects: t('nav.projects'),
      actions: t('palette.actions'),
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

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.nativeEvent.isComposing) return;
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
        event.preventDefault();
        const chosen = items[safeIndex];
        if (chosen) void chosen.onSelect();
      }
    },
    [items, safeIndex],
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) close();
      }}
    >
      <DialogContent
        showCloseButton={false}
        className="gap-0 overflow-hidden p-0 sm:max-w-lg"
      >
        <DialogTitle className="sr-only">{t('nav.search')}</DialogTitle>
        <DialogDescription className="sr-only">
          {t('palette.placeholder')}
        </DialogDescription>

        <div className="flex items-center gap-2.5 border-b border-border px-3.5 py-3">
          <Search
            aria-hidden
            className="size-4 shrink-0 text-muted-foreground"
          />
          <input
            autoFocus
            type="text"
            role="combobox"
            aria-expanded="true"
            aria-controls="command-palette-list"
            aria-activedescendant={
              items[safeIndex]
                ? `palette-item-${items[safeIndex].id}`
                : undefined
            }
            aria-label={t('palette.placeholder')}
            value={query}
            placeholder={t('palette.placeholder')}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(0);
            }}
            onKeyDown={handleKeyDown}
            className="min-w-0 flex-1 bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
          />
        </div>

        <div
          id="command-palette-list"
          role="listbox"
          aria-label={t('nav.search')}
          className="max-h-80 overflow-y-auto p-1.5"
        >
          {grouped.length === 0 ? (
            <p className="py-8 text-center text-sm text-muted-foreground">
              {t('panel.noResults')}
            </p>
          ) : (
            grouped.map((section) => (
              <div key={section.group} className="mb-1 last:mb-0">
                <div className="px-2.5 py-1 text-2xs font-semibold tracking-wide text-muted-foreground uppercase">
                  {section.label}
                </div>
                {section.items.map(({ item, flatIndex }) => {
                  const active = flatIndex === safeIndex;
                  return (
                    <button
                      key={item.id}
                      id={`palette-item-${item.id}`}
                      type="button"
                      role="option"
                      aria-selected={active}
                      onMouseEnter={() => {
                        setActiveIndex(flatIndex);
                      }}
                      onClick={() => {
                        void item.onSelect();
                      }}
                      className={cn(
                        'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm transition-colors',
                        active
                          ? 'bg-accent text-accent-foreground'
                          : 'text-foreground hover:bg-accent/60',
                      )}
                    >
                      <span className="inline-flex size-5 shrink-0 items-center justify-center">
                        {item.icon}
                      </span>
                      <span className="min-w-0 flex-1 truncate font-medium">
                        {item.label}
                      </span>
                      {item.subtitle && (
                        <span className="max-w-44 shrink-0 truncate font-mono text-2xs text-muted-foreground">
                          {item.subtitle}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
