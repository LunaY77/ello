import { useQueryClient } from '@tanstack/react-query';
import {
  ArrowUp,
  AtSign,
  Check,
  ChevronDown,
  FileCode2,
  Folder,
  ListChecks,
  Loader2,
  SearchCheck,
  Shield,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  usePrimaryWorktreeId,
  useShell,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, Project, SessionPermissionMode, TreeNode } from '@/lib/api';
import { COMPOSER_PERMISSION_SPECS, getPermissionSpec } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const COMPOSER_KEY = '__new__';

interface MentionMatch {
  kind: 'mention' | 'slash';
  start: number;
  end: number;
  query: string;
}

const HOME_SLASH_COMMANDS = [
  { command: '/review', descKey: 'composer.cmdReview' as const },
  { command: '/plan', descKey: 'composer.cmdPlan' as const },
] as const;

function baseName(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx >= 0 ? path.slice(idx + 1) : path;
}

function flattenTreeFiles(
  nodes: readonly TreeNode[],
  out: string[] = [],
): string[] {
  for (const node of nodes) {
    if (node.kind === 'file') {
      out.push(node.path);
    } else if (node.children?.length) {
      flattenTreeFiles(node.children, out);
    }
    if (out.length >= 200) break;
  }
  return out;
}

function findMentionAtCursor(
  text: string,
  cursor: number,
): MentionMatch | null {
  const before = text.slice(0, cursor);
  const mention = /(?:^|\s)@([a-zA-Z0-9._/-]*)$/.exec(before);
  if (mention) {
    const query = mention[1] ?? '';
    return {
      kind: 'mention',
      start: cursor - query.length - 1,
      end: cursor,
      query,
    };
  }
  const slash = /(?:^|\s)\/([a-zA-Z0-9-]*)$/.exec(before);
  if (slash) {
    const query = slash[1] ?? '';
    return {
      kind: 'slash',
      start: cursor - query.length - 1,
      end: cursor,
      query,
    };
  }
  return null;
}

interface DispatchComposerProps {
  bots: readonly Bot[];
  projects: readonly Project[];
}

/** 首页 @Bot 派单台：@Bot 芯片、键盘可导航 @ 提及弹窗、目标项目与四级权限选择器。 */
export function DispatchComposer({ bots, projects }: DispatchComposerProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t } = useI18n();

  const chips = useUiStore((state) => state.composerChips[COMPOSER_KEY]);
  const addComposerChip = useUiStore((state) => state.addComposerChip);
  const removeComposerChip = useUiStore((state) => state.removeComposerChip);

  const [text, setText] = useState('');
  const [projectId, setProjectId] = useState<string | null>(
    () => projects[0]?.id ?? null,
  );
  const [perm, setPerm] = useState<SessionPermissionMode>('accept_edits');
  const [mention, setMention] = useState<MentionMatch | null>(null);
  const [mentionOpenManual, setMentionOpenManual] = useState(false);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [submitting, setSubmitting] = useState(false);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const effectiveProjectId = useMemo(() => {
    if (projectId && projects.some((p) => p.id === projectId)) return projectId;
    return projects[0]?.id ?? null;
  }, [projectId, projects]);

  const primaryWorktreeId = usePrimaryWorktreeId(effectiveProjectId);
  const mentionVisible = mention !== null || mentionOpenManual;
  const mentionKind = mention?.kind ?? 'mention';

  const treeQuery = useWorktreeTree(
    primaryWorktreeId,
    '',
    mentionVisible && mentionKind === 'mention' && !mentionOpenManual,
  );

  const workspaceFiles = useMemo(
    () => flattenTreeFiles(treeQuery.data?.entries ?? []),
    [treeQuery.data?.entries],
  );

  const activeBotChip = useMemo(
    () => (chips ?? []).find((chip) => chip.type === 'bot') ?? null,
    [chips],
  );

  const activeBot = useMemo(
    () =>
      activeBotChip?.botId
        ? (bots.find((bot) => bot.id === activeBotChip.botId) ?? null)
        : null,
    [activeBotChip?.botId, bots],
  );

  const selectedProject = useMemo(
    () => projects.find((p) => p.id === effectiveProjectId) ?? null,
    [effectiveProjectId, projects],
  );

  const activeFileChips = useMemo(
    () => (chips ?? []).filter((chip) => chip.type === 'file'),
    [chips],
  );

  const filteredBots = useMemo(() => {
    if (mentionKind !== 'mention') return [];
    const query = (mention?.query ?? '').trim().toLowerCase();
    if (!query) return bots;
    return bots.filter(
      (bot) =>
        bot.handle.toLowerCase().includes(query) ||
        bot.display_name.toLowerCase().includes(query) ||
        bot.role.toLowerCase().includes(query),
    );
  }, [bots, mention?.query, mentionKind]);

  const filteredFiles = useMemo(() => {
    if (mentionKind !== 'mention' || mentionOpenManual) return [];
    const query = (mention?.query ?? '').trim().toLowerCase();
    return workspaceFiles
      .filter(
        (path) =>
          !query ||
          path.toLowerCase().includes(query) ||
          baseName(path).toLowerCase().includes(query),
      )
      .slice(0, 20);
  }, [mention?.query, mentionKind, mentionOpenManual, workspaceFiles]);

  const filteredCommands = useMemo(() => {
    if (mentionKind !== 'slash') return [];
    const query = (mention?.query ?? '').trim().toLowerCase();
    return HOME_SLASH_COMMANDS.filter(
      (item) => !query || item.command.slice(1).toLowerCase().includes(query),
    );
  }, [mention?.query, mentionKind]);

  const totalSuggestCount =
    mentionKind === 'slash'
      ? filteredCommands.length
      : filteredBots.length + filteredFiles.length;

  const safeMentionIndex =
    totalSuggestCount > 0 ? mentionIndex % totalSuggestCount : 0;

  const selectBot = useCallback(
    (bot: Bot) => {
      addComposerChip(COMPOSER_KEY, {
        id: `bot:${bot.id}`,
        type: 'bot',
        label: `@${bot.handle}`,
        botId: bot.id,
      });
      if (mention) {
        setText((prev) => {
          const next = `${prev.slice(0, mention.start)}${prev.slice(mention.end)}`;
          return next.replace(/^\s+/, '');
        });
      }
      setMention(null);
      setMentionOpenManual(false);
      setMentionIndex(0);
      requestAnimationFrame(() => textareaRef.current?.focus());
    },
    [addComposerChip, mention],
  );

  const selectFile = useCallback(
    (path: string) => {
      addComposerChip(COMPOSER_KEY, {
        id: `file:${path}`,
        type: 'file',
        label: `@${baseName(path)}`,
      });
      if (mention) {
        setText((prev) => {
          const next = `${prev.slice(0, mention.start)}${prev.slice(mention.end)}`;
          return next.replace(/^\s+/, '');
        });
      }
      setMention(null);
      setMentionOpenManual(false);
      setMentionIndex(0);
      requestAnimationFrame(() => textareaRef.current?.focus());
    },
    [addComposerChip, mention],
  );

  const selectCommand = useCallback(
    (command: string) => {
      if (mention) {
        setText(
          (prev) =>
            `${prev.slice(0, mention.start)}${command} ${prev.slice(mention.end)}`,
        );
      } else {
        setText(`${command} `);
      }
      setMention(null);
      setMentionOpenManual(false);
      setMentionIndex(0);
      requestAnimationFrame(() => textareaRef.current?.focus());
    },
    [mention],
  );

  const handleChange = useCallback((value: string, cursor: number) => {
    setText(value);
    const match = findMentionAtCursor(value, cursor);
    setMention(match);
    if (match) {
      setMentionOpenManual(false);
      setMentionIndex(0);
    }
  }, []);

  const handleSubmit = useCallback(async () => {
    const trimmed = text.trim();
    if (!trimmed) {
      textareaRef.current?.focus();
      return;
    }
    if (!shell || submitting) return;

    const targetBot =
      activeBot ??
      (selectedProject?.default_bot_id
        ? bots.find((b) => b.id === selectedProject.default_bot_id)
        : undefined) ??
      bots[0];

    if (!targetBot) {
      toast.info(t('home.needBot'));
      return;
    }

    setSubmitting(true);
    try {
      const created = await shell.api.createSession({
        bot_id: targetBot.id,
        project_id: selectedProject?.id ?? null,
        worktree_id: primaryWorktreeId,
        session_kind: selectedProject ? 'project' : 'home',
        title: trimmed.slice(0, 48),
        permission_mode_override: perm,
      });
      await shell.send(created.id, trimmed);
      void queryClient.invalidateQueries({ queryKey: queryKeys.sessions() });
      if (!mountedRef.current) return;
      setText('');
      setMention(null);
      setMentionOpenManual(false);
      toast(`${t('home.dispatched')} @${targetBot.handle}`);
      navigate(created.id);
    } catch (error: unknown) {
      if (mountedRef.current) {
        toast.error(describeError(error).text);
      }
    } finally {
      if (mountedRef.current) {
        setSubmitting(false);
      }
    }
  }, [
    activeBot,
    bots,
    perm,
    primaryWorktreeId,
    queryClient,
    selectedProject,
    shell,
    submitting,
    t,
    text,
  ]);

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLTextAreaElement>) => {
      if (event.nativeEvent.isComposing) return;

      if (mentionVisible) {
        if (event.key === 'ArrowDown') {
          event.preventDefault();
          if (totalSuggestCount > 0) {
            setMentionIndex((prev) => (prev + 1) % totalSuggestCount);
          }
          return;
        }
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          if (totalSuggestCount > 0) {
            setMentionIndex(
              (prev) => (prev - 1 + totalSuggestCount) % totalSuggestCount,
            );
          }
          return;
        }
        if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
          event.preventDefault();
          if (mentionKind === 'slash') {
            const cmd = filteredCommands[safeMentionIndex];
            if (cmd) selectCommand(cmd.command);
          } else if (safeMentionIndex < filteredBots.length) {
            const chosen = filteredBots[safeMentionIndex];
            if (chosen) selectBot(chosen);
          } else {
            const file = filteredFiles[safeMentionIndex - filteredBots.length];
            if (file) selectFile(file);
          }
          return;
        }
        if (event.key === 'Escape') {
          event.preventDefault();
          setMention(null);
          setMentionOpenManual(false);
          return;
        }
      }

      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault();
        void handleSubmit();
      }
    },
    [
      filteredBots,
      filteredCommands,
      filteredFiles,
      handleSubmit,
      mentionKind,
      mentionVisible,
      safeMentionIndex,
      selectBot,
      selectCommand,
      selectFile,
      totalSuggestCount,
    ],
  );

  const activePermSpec = getPermissionSpec(perm);

  return (
    <div className="relative rounded-2xl border border-border bg-card shadow-sm transition-shadow focus-within:border-ring/60 focus-within:shadow-md">
      {/* Mention & Slash Command popover — opens downward to never clip above the viewport */}
      {mentionVisible && (
        <div
          role="listbox"
          aria-label={
            mentionKind === 'slash'
              ? t('composer.slashCommands')
              : t('composer.pickBot')
          }
          className="absolute top-full left-3 z-40 mt-1.5 max-h-72 w-80 max-w-[calc(100%-24px)] overflow-y-auto rounded-xl border border-border bg-popover p-1 text-popover-foreground shadow-lg"
        >
          {mentionKind === 'slash' ? (
            <>
              <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                {t('composer.slashCommands')}
              </div>
              {filteredCommands.length > 0 ? (
                filteredCommands.map((cmd, idx) => {
                  const highlighted = idx === safeMentionIndex;
                  return (
                    <button
                      key={cmd.command}
                      type="button"
                      role="option"
                      aria-selected={highlighted}
                      onMouseEnter={() => {
                        setMentionIndex(idx);
                      }}
                      onMouseDown={(event) => {
                        event.preventDefault();
                        selectCommand(cmd.command);
                      }}
                      className={cn(
                        'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                        highlighted
                          ? 'bg-accent text-accent-foreground'
                          : 'hover:bg-accent/60',
                      )}
                    >
                      {cmd.command === '/review' ? (
                        <SearchCheck
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                      ) : (
                        <ListChecks
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                      )}
                      <span className="shrink-0 font-mono text-xs font-medium">
                        {cmd.command}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                        {t(cmd.descKey)}
                      </span>
                    </button>
                  );
                })
              ) : (
                <div className="px-2 py-2 text-xs text-muted-foreground">
                  {t('composer.noMatches')}
                </div>
              )}
            </>
          ) : (
            <>
              <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                {t('composer.pickBot')}
              </div>
              {filteredBots.length > 0 ? (
                filteredBots.map((bot, idx) => {
                  const highlighted = idx === safeMentionIndex;
                  return (
                    <button
                      key={bot.id}
                      type="button"
                      role="option"
                      aria-selected={highlighted}
                      onMouseEnter={() => {
                        setMentionIndex(idx);
                      }}
                      onMouseDown={(event) => {
                        event.preventDefault();
                        selectBot(bot);
                      }}
                      className={cn(
                        'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                        highlighted
                          ? 'bg-accent text-accent-foreground'
                          : 'hover:bg-accent/60',
                      )}
                    >
                      <BotAvatar
                        icon={bot.icon}
                        color={bot.color}
                        avatar={bot.avatar_ref}
                        size="sm"
                      />
                      <span className="shrink-0 font-mono text-xs font-medium">
                        @{bot.handle}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                        {bot.role}
                      </span>
                    </button>
                  );
                })
              ) : (
                <div className="px-2 py-2 text-xs text-muted-foreground">
                  {t('composer.noMatchBot')}
                </div>
              )}

              {filteredFiles.length > 0 && (
                <div className="mt-1 border-t border-border pt-1">
                  <div className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                    {t('composer.mentionFiles')}
                  </div>
                  {filteredFiles.map((path, fileIdx) => {
                    const idx = filteredBots.length + fileIdx;
                    const highlighted = idx === safeMentionIndex;
                    return (
                      <button
                        key={path}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseEnter={() => {
                          setMentionIndex(idx);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          selectFile(path);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors',
                          highlighted
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/60',
                        )}
                      >
                        <FileCode2
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="shrink-0 font-mono text-xs font-medium">
                          {baseName(path)}
                        </span>
                        <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
                          {path}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>
      )}

      {/* Chip row */}
      <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3">
        {activeBotChip ? (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-secondary/80 py-0.5 pr-1 pl-1.5 text-xs font-medium text-foreground">
            {activeBot && (
              <BotAvatar
                icon={activeBot.icon}
                color={activeBot.color}
                avatar={activeBot.avatar_ref}
                size="xs"
                className="size-4 rounded-full [&>svg]:size-2.5"
              />
            )}
            <button
              type="button"
              onClick={() => {
                setMentionOpenManual((prev) => !prev);
                setMentionIndex(0);
              }}
              className="font-mono hover:text-primary focus-visible:outline-2 focus-visible:outline-ring"
            >
              {activeBot ? `@${activeBot.handle}` : activeBotChip.label}
            </button>
            <button
              type="button"
              aria-label={`${t('composer.removeChip')} ${activeBotChip.label}`}
              onClick={() => {
                removeComposerChip(COMPOSER_KEY, activeBotChip.id);
              }}
              className="inline-grid size-4 place-items-center rounded-full text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <X className="size-3" />
            </button>
          </span>
        ) : (
          <button
            type="button"
            onClick={() => {
              setMentionOpenManual((prev) => !prev);
              setMentionIndex(0);
            }}
            className="inline-flex items-center gap-1 rounded-full border border-dashed border-border px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:border-foreground/30 hover:text-foreground"
          >
            <AtSign className="size-3" />
            {t('composer.pickBot')}
          </button>
        )}

        {activeFileChips.map((chip) => (
          <span
            key={chip.id}
            className="inline-flex items-center gap-1 rounded-full border border-border bg-secondary/80 py-0.5 pr-1 pl-2 text-xs text-foreground"
          >
            <FileCode2
              aria-hidden
              className="size-3 shrink-0 text-muted-foreground"
            />
            <span className="font-mono text-2xs">{chip.label}</span>
            <button
              type="button"
              aria-label={`${t('composer.removeChip')} ${chip.label}`}
              onClick={() => {
                removeComposerChip(COMPOSER_KEY, chip.id);
              }}
              className="inline-grid size-4 place-items-center rounded-full text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <X className="size-3" />
            </button>
          </span>
        ))}
      </div>

      {/* Textarea */}
      <div className="px-3.5 py-2">
        <label className="sr-only" htmlFor="composer">
          {t('home.title')}
        </label>
        <textarea
          ref={textareaRef}
          id="composer"
          rows={3}
          value={text}
          disabled={submitting}
          placeholder={
            activeBotChip ? t('home.composerPh') : t('home.composerPhFree')
          }
          onChange={(event) => {
            handleChange(event.target.value, event.target.selectionStart);
          }}
          onKeyDown={handleKeyDown}
          className="w-full resize-none bg-transparent text-sm leading-relaxed text-foreground outline-none placeholder:text-muted-foreground disabled:opacity-60"
        />
      </div>

      {/* Toolbar */}
      <div className="flex items-center justify-between gap-2 border-t border-border/60 px-3 py-2">
        <div className="flex items-center gap-1.5">
          {/* Target project selector */}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-7 gap-1.5 rounded-md px-2 text-xs text-muted-foreground hover:text-foreground"
              >
                <span className="sr-only">{t('composer.targetProject')}: </span>
                <Folder className="size-3.5" />
                <span className="max-w-32 truncate font-mono">
                  {selectedProject ? selectedProject.name : t('nav.projects')}
                </span>
                <ChevronDown className="size-3 opacity-70" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-48">
              {projects.map((project) => (
                <DropdownMenuItem
                  key={project.id}
                  onSelect={() => {
                    setProjectId(project.id);
                  }}
                >
                  <Folder className="size-3.5" />
                  <span className="flex-1 truncate font-mono text-xs">
                    {project.name}
                  </span>
                  {effectiveProjectId === project.id && (
                    <Check className="size-3.5 text-primary" />
                  )}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          {/* Four-level permission selector */}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-7 gap-1.5 rounded-md px-2 text-xs text-muted-foreground hover:text-foreground"
              >
                <span className="sr-only">{t('composer.perm')}: </span>
                <Shield className="size-3.5" />
                <span>{t(activePermSpec.shortLabelKey)}</span>
                <ChevronDown className="size-3 opacity-70" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-56">
              {COMPOSER_PERMISSION_SPECS.map((option) => (
                <DropdownMenuItem
                  key={option.id}
                  onSelect={() => {
                    setPerm(option.id);
                  }}
                >
                  <span className="flex-1">{t(option.labelKey)}</span>
                  {perm === option.id && (
                    <Check className="size-3.5 text-primary" />
                  )}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="pill"
              size="icon-sm"
              aria-label={t('composer.send')}
              disabled={submitting || !text.trim()}
              onClick={() => {
                void handleSubmit();
              }}
            >
              {submitting ? <Loader2 className="animate-spin" /> : <ArrowUp />}
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('composer.send')}</TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}
