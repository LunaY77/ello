import { useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  GitBranch,
  Globe,
  HardDrive,
  Loader2,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  queryKeys,
  useBots,
  useProjects,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { DirectoryListing } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useDialog, useOverlaysActions } from '@/store/overlays';
import {
  type AddProjectMode,
  useAddProjectMode,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const PATH_RE = /^(~\/|\/)./;

interface WindowWithDirPicker extends Window {
  showDirectoryPicker?: () => Promise<{ name: string }>;
}

function folderBaseName(dirPath: string): string {
  const cleaned = dirPath.replace(/\/+$/, '');
  const idx = cleaned.lastIndexOf('/');
  return idx >= 0 ? cleaned.slice(idx + 1) : cleaned;
}

function parentFolderPath(dirPath: string): string {
  const cleaned = dirPath.replace(/\/+$/, '');
  const idx = cleaned.lastIndexOf('/');
  if (idx <= 0) return cleaned || '~';
  return cleaned.slice(0, idx);
}

function repoNameFromUrl(url: string): string {
  const trimmed = url
    .trim()
    .replace(/\/+$/, '')
    .replace(/\.git$/, '');
  const idx = trimmed.lastIndexOf('/');
  const raw = idx >= 0 ? trimmed.slice(idx + 1) : trimmed;
  return raw.replace(/[^a-zA-Z0-9._-]/g, '');
}

const EMPTY_LISTING: DirectoryListing = {
  path: '',
  parent: null,
  truncated: false,
  entries: [],
};

/**
 * 添加项目对话框：
 * 支持「浏览文件夹…」「从 URL 克隆…」「新建项目…」三种控制面接口（`/v1/projects`, `/v1/projects/clone`, `/v1/projects/init`），
 * 100% 从后端 `GET /v1/fs/dirs` 读取真实目录树（零硬编码假目录），失败与路径越界在弹窗内给出清晰内联提示。
 */
export function AddProjectDialog() {
  const open = useDialog() === 'add-project';
  const mode = useAddProjectMode();
  const setAddProjectMode = useWorkbenchActions().setAddProjectMode;
  const openDialog = useOverlaysActions().openDialog;
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots } = useBots();
  const { projects } = useProjects();
  const { t, pick } = useI18n();

  const [name, setName] = useState('');
  const [path, setPath] = useState('');
  const [repoUrl, setRepoUrl] = useState('');
  const [defaultBotId, setDefaultBotId] = useState('');
  const [nameError, setNameError] = useState<string | null>(null);
  const [pathError, setPathError] = useState<string | null>(null);
  const [repoError, setRepoError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const [explorerOpen, setExplorerOpen] = useState(true);
  const [browseDir, setBrowseDir] = useState<string>('');
  const [listing, setListing] = useState<DirectoryListing>(EMPTY_LISTING);
  const [dirError, setDirError] = useState<string | null>(null);
  const [loadingDirs, setLoadingDirs] = useState(false);

  const nameInputRef = useRef<HTMLInputElement>(null);
  const pathInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open) return;
    setExplorerOpen(mode === 'browse');
    setSubmitError(null);
  }, [open, mode]);

  useEffect(() => {
    if (!open || !explorerOpen) return;
    let active = true;
    if (!shell) {
      setListing(EMPTY_LISTING);
      setDirError(
        pick({
          zh: '尚未连接到控制面，无法读取本机目录。',
          en: 'Not connected to control plane; unable to browse local directories.',
        }),
      );
      return;
    }
    setLoadingDirs(true);
    setDirError(null);
    void shell.api
      .listDirs(browseDir || undefined)
      .then((res) => {
        if (!active) return;
        setListing(res);
        setDirError(null);
        setPath((prev) => (prev.trim() ? prev : res.path));
      })
      .catch((error: unknown) => {
        if (!active) return;
        setListing(EMPTY_LISTING);
        setDirError(
          describeError(error).text ||
            pick({
              zh: '读取目录失败，请检查路径是否存在或位于允许访问的范围内。',
              en: 'Failed to read directory. Verify the path exists and is accessible.',
            }),
        );
      })
      .finally(() => {
        if (active) setLoadingDirs(false);
      });
    return () => {
      active = false;
    };
  }, [open, explorerOpen, browseDir, pick, shell]);

  const effectiveDefaultBotId = useMemo(() => {
    if (defaultBotId && bots.some((b) => b.id === defaultBotId)) {
      return defaultBotId;
    }
    return bots[0]?.id ?? '';
  }, [bots, defaultBotId]);

  const selectedBot = useMemo(
    () => bots.find((b) => b.id === effectiveDefaultBotId) ?? null,
    [bots, effectiveDefaultBotId],
  );

  const close = useCallback(() => {
    openDialog(null);
    setName('');
    setPath('');
    setBrowseDir('');
    setListing(EMPTY_LISTING);
    setRepoUrl('');
    setDefaultBotId('');
    setNameError(null);
    setPathError(null);
    setRepoError(null);
    setDirError(null);
    setSubmitError(null);
  }, [openDialog]);

  const selectFolderPath = useCallback((folderPath: string) => {
    setPath(folderPath);
    setPathError(null);
    setSubmitError(null);
    const derived = folderBaseName(folderPath);
    setName((prev) => (prev.trim() ? prev : derived));
    setNameError(null);
  }, []);

  const handleNativePicker = async () => {
    const picker = (window as WindowWithDirPicker).showDirectoryPicker;
    if (typeof picker !== 'function') {
      setExplorerOpen(true);
      return;
    }
    try {
      const handle = await picker();
      const base = (listing.path || browseDir).replace(/\/+$/, '');
      selectFolderPath(base ? `${base}/${handle.name}` : `~/${handle.name}`);
    } catch {
      // 用户取消系统目录选择框时不做报错
    }
  };

  const handleSubmit = useCallback(async () => {
    const trimmedName = name.trim();
    const trimmedRepo = repoUrl.trim();
    const currentListingBase = listing.path.replace(/\/+$/, '');
    let trimmedPath = path.trim();
    if (
      mode === 'create' &&
      trimmedName &&
      currentListingBase &&
      trimmedPath.replace(/\/+$/, '') === currentListingBase
    ) {
      trimmedPath = `${currentListingBase}/${trimmedName}`;
    }

    setNameError(null);
    setPathError(null);
    setRepoError(null);
    setSubmitError(null);

    if (mode === 'clone' && !trimmedRepo) {
      setRepoError(t('project.repoUrlReq'));
      return;
    }

    if (!trimmedName) {
      setNameError(t('project.nameReq'));
      nameInputRef.current?.focus();
      return;
    }
    if (
      projects.some((p) => p.name.toLowerCase() === trimmedName.toLowerCase())
    ) {
      setNameError(t('project.exists'));
      nameInputRef.current?.focus();
      return;
    }

    if (!PATH_RE.test(trimmedPath)) {
      setPathError(t('project.pathBad'));
      pathInputRef.current?.focus();
      return;
    }

    if (!shell || submitting) return;
    setSubmitting(true);
    try {
      let projectName = trimmedName;
      if (mode === 'clone') {
        const parentDir = parentFolderPath(trimmedPath);
        await shell.api.cloneProject({
          git_url: trimmedRepo,
          parent_dir: parentDir,
          name: trimmedName,
          default_bot_id: effectiveDefaultBotId || null,
        });
      } else if (mode === 'create') {
        const parentDir = trimmedPath.endsWith(`/${trimmedName}`)
          ? parentFolderPath(trimmedPath)
          : trimmedPath.replace(/\/+$/, '');
        const res = await shell.api.initProject({
          name: trimmedName,
          parent_dir: parentDir,
          default_bot_id: effectiveDefaultBotId || null,
          default_branch: 'main',
          create_gitignore: true,
          create_readme: true,
        });
        projectName = res.project.name;
      } else {
        const created = await shell.api.createProject({
          name: trimmedName,
          root_path: trimmedPath,
          default_bot_id: effectiveDefaultBotId || null,
          host_id: 'local',
        });
        projectName = created.name;
      }
      void queryClient.invalidateQueries({ queryKey: queryKeys.projects() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      if (!mountedRef.current) return;
      close();
      toast(`${t('project.added')} ${projectName}`);
    } catch (error: unknown) {
      if (mountedRef.current) {
        const described = describeError(error).text;
        const friendly =
          /outside|out of bounds|allowed root|traversal|forbidden|path/i.test(
            described,
          )
            ? pick({
                zh: `路径校验未通过：${described}`,
                en: `Path validation failed: ${described}`,
              })
            : described;
        setSubmitError(friendly);
        toast.error(friendly);
      }
    } finally {
      if (mountedRef.current) {
        setSubmitting(false);
      }
    }
  }, [
    close,
    effectiveDefaultBotId,
    listing.path,
    mode,
    name,
    path,
    pick,
    projects,
    queryClient,
    repoUrl,
    shell,
    submitting,
    t,
  ]);

  const modeTabs: readonly {
    id: AddProjectMode;
    label: string;
    icon: typeof FolderOpen;
  }[] = [
    { id: 'browse', label: t('project.browseFolder'), icon: FolderOpen },
    { id: 'clone', label: t('project.cloneUrl'), icon: Globe },
    { id: 'create', label: t('project.createNew'), icon: FolderPlus },
  ];

  const hasNativePicker =
    typeof window !== 'undefined' &&
    typeof (window as WindowWithDirPicker).showDirectoryPicker === 'function';

  const entries = listing.entries ?? [];

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) close();
      }}
    >
      <DialogContent className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t('nav.addProject')}</DialogTitle>
          <DialogDescription className="sr-only">
            {t('nav.addProject')}
          </DialogDescription>
        </DialogHeader>

        {/* Mode switcher */}
        <div
          role="tablist"
          aria-label={t('nav.addProject')}
          className="grid grid-cols-3 gap-1 rounded-lg border border-border bg-muted/40 p-1"
        >
          {modeTabs.map((tab) => {
            const Icon = tab.icon;
            const active = mode === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => {
                  setAddProjectMode(tab.id);
                }}
                className={cn(
                  'inline-flex items-center justify-center gap-1.5 rounded-md px-2 py-1.5 text-xs font-medium transition-colors',
                  active
                    ? 'bg-background text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <Icon aria-hidden className="size-3.5 shrink-0" />
                <span className="truncate">{tab.label.replace(/…$/, '')}</span>
              </button>
            );
          })}
        </div>

        <div className="flex min-w-0 flex-col gap-3.5 py-1">
          {submitError && (
            <div
              role="alert"
              data-testid="add-project-error"
              className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive"
            >
              <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
              <span className="min-w-0 flex-1 break-words">{submitError}</span>
            </div>
          )}

          {mode === 'clone' && (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ap-repo">{t('project.repoUrl')}</Label>
              <Input
                id="ap-repo"
                value={repoUrl}
                placeholder={t('project.repoUrlPh')}
                spellCheck={false}
                aria-invalid={Boolean(repoError)}
                onChange={(event) => {
                  const next = event.target.value;
                  setRepoUrl(next);
                  if (repoError) setRepoError(null);
                  if (submitError) setSubmitError(null);
                  const repo = repoNameFromUrl(next);
                  if (repo) {
                    setName(repo);
                    const base = (listing.path || browseDir).replace(
                      /\/+$/,
                      '',
                    );
                    setPath(base ? `${base}/${repo}` : `~/${repo}`);
                    setNameError(null);
                    setPathError(null);
                  }
                }}
                className="font-mono text-xs"
              />
              {repoError && (
                <p role="alert" className="text-2xs text-destructive">
                  {repoError}
                </p>
              )}
            </div>
          )}

          {/* Path input + Browse button */}
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <Label htmlFor="ap-path">
                {mode === 'create' ? t('project.parentDir') : t('project.path')}
              </Label>
              <div className="flex items-center gap-1">
                {hasNativePicker && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="h-6 gap-1 px-1.5 text-2xs text-muted-foreground"
                    onClick={() => {
                      void handleNativePicker();
                    }}
                  >
                    <HardDrive aria-hidden className="size-3" />
                    {t('project.nativePicker')}
                  </Button>
                )}
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  className="h-6 gap-1 px-2 text-2xs"
                  onClick={() => {
                    setExplorerOpen((prev) => !prev);
                  }}
                >
                  <FolderOpen aria-hidden className="size-3" />
                  {t('project.browse')}
                </Button>
              </div>
            </div>

            <Input
              ref={pathInputRef}
              id="ap-path"
              value={path}
              placeholder={pick({
                zh: '输入本机绝对路径或 ~/ 开头路径',
                en: 'Enter an absolute path or ~/…',
              })}
              spellCheck={false}
              aria-invalid={Boolean(pathError)}
              aria-describedby={pathError ? 'ap-path-err' : undefined}
              onChange={(event) => {
                setPath(event.target.value);
                if (pathError) setPathError(null);
                if (submitError) setSubmitError(null);
              }}
              className="font-mono text-sm"
            />
            {pathError && (
              <p
                id="ap-path-err"
                role="alert"
                className="text-2xs text-destructive"
              >
                {pathError}
              </p>
            )}

            {/* Interactive Local Directory Explorer */}
            {explorerOpen && (
              <div className="mt-1 min-w-0 overflow-hidden rounded-lg border border-border bg-muted/25">
                <div className="flex min-w-0 items-center gap-1.5 border-b border-border bg-muted/40 px-2.5 py-1.5 text-xs">
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    disabled={!listing.parent}
                    aria-label={t('project.upDir')}
                    onClick={() => {
                      if (listing.parent) setBrowseDir(listing.parent);
                    }}
                  >
                    <ArrowUp className="size-3.5" />
                  </Button>
                  <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
                    {listing.path ||
                      pick({ zh: '加载目录中…', en: 'Loading directory…' })}
                  </span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    disabled={!listing.path}
                    className="h-6 px-2 text-2xs text-link"
                    onClick={() => {
                      if (listing.path) selectFolderPath(listing.path);
                    }}
                  >
                    {t('project.chooseFolder')}
                  </Button>
                </div>

                <div className="max-h-40 overflow-y-auto p-1">
                  {loadingDirs ? (
                    <div className="flex items-center justify-center py-5 text-xs text-muted-foreground">
                      <Loader2 className="mr-1.5 size-3.5 animate-spin" />…
                    </div>
                  ) : dirError ? (
                    <div
                      role="alert"
                      data-testid="add-project-dir-error"
                      className="flex items-start gap-2 px-2.5 py-3 text-xs text-destructive"
                    >
                      <AlertCircle
                        aria-hidden
                        className="mt-0.5 size-3.5 shrink-0"
                      />
                      <span className="min-w-0 flex-1 break-words">
                        {dirError}
                      </span>
                    </div>
                  ) : entries.length === 0 ? (
                    <div className="py-4 text-center text-xs text-muted-foreground">
                      {t('project.emptyDir')}
                    </div>
                  ) : (
                    entries.map((entry) => {
                      const selected = path.replace(/\/+$/, '') === entry.path;
                      return (
                        <div
                          key={entry.path}
                          className={cn(
                            'flex items-center gap-1 rounded-md text-xs transition-colors',
                            selected
                              ? 'bg-primary/12 text-foreground'
                              : 'text-foreground hover:bg-accent/60',
                          )}
                        >
                          <button
                            type="button"
                            onClick={() => {
                              selectFolderPath(entry.path);
                            }}
                            onDoubleClick={() => {
                              setBrowseDir(entry.path);
                            }}
                            className="flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5 text-left"
                          >
                            <Folder
                              aria-hidden
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                            <span className="min-w-0 flex-1 truncate font-mono">
                              {entry.name}
                            </span>
                            {entry.is_git_repo && (
                              <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-secondary px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
                                <GitBranch aria-hidden className="size-2.5" />
                                git
                              </span>
                            )}
                          </button>
                          <button
                            type="button"
                            aria-label={entry.name}
                            onClick={() => {
                              setBrowseDir(entry.path);
                            }}
                            className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
                          >
                            <ChevronRight className="size-3.5" />
                          </button>
                        </div>
                      );
                    })
                  )}
                </div>
              </div>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="ap-name">{t('project.name')}</Label>
            <Input
              ref={nameInputRef}
              id="ap-name"
              value={name}
              placeholder="ello-desktop"
              autoComplete="off"
              aria-invalid={Boolean(nameError)}
              aria-describedby={nameError ? 'ap-name-err' : undefined}
              onChange={(event) => {
                const next = event.target.value;
                setName(next);
                if (nameError) setNameError(null);
                if (submitError) setSubmitError(null);
                if (mode === 'create' && next.trim()) {
                  const base = (listing.path || browseDir).replace(/\/+$/, '');
                  if (base) {
                    setPath(`${base}/${next.trim()}`);
                    setPathError(null);
                  }
                }
              }}
            />
            {nameError && (
              <p
                id="ap-name-err"
                role="alert"
                className="text-2xs text-destructive"
              >
                {nameError}
              </p>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <span id="ap-bot-label" className="text-sm font-medium">
              {t('project.defaultBot')}
            </span>
            {selectedBot ? (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    aria-labelledby="ap-bot-label"
                    className="w-full justify-between"
                  >
                    <span className="inline-flex min-w-0 items-center gap-2">
                      <BotAvatar
                        botId={selectedBot.id}
                        icon={selectedBot.icon}
                        color={selectedBot.color}
                        avatar={selectedBot.avatar_ref}
                        name={selectedBot.name}
                        size="xs"
                      />
                      <span className="font-sans text-xs font-medium">
                        {selectedBot.name}
                      </span>
                      <span className="truncate text-xs font-normal text-muted-foreground">
                        {selectedBot.role}
                      </span>
                    </span>
                    <ChevronDown className="size-4 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start" className="w-72">
                  {bots.map((bot) => (
                    <DropdownMenuItem
                      key={bot.id}
                      onSelect={() => {
                        setDefaultBotId(bot.id);
                      }}
                    >
                      <BotAvatar
                        botId={bot.id}
                        icon={bot.icon}
                        color={bot.color}
                        avatar={bot.avatar_ref}
                        name={bot.name}
                        size="xs"
                      />
                      <span className="font-sans text-xs font-medium">
                        {bot.name}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                        {bot.role}
                      </span>
                      {effectiveDefaultBotId === bot.id && (
                        <Check className="size-3.5 text-primary" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            ) : (
              <p className="text-xs text-muted-foreground">
                {t('home.needBot')}
              </p>
            )}
          </div>
        </div>

        <DialogFooter>
          <Button type="button" variant="ghost" onClick={close}>
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="default"
            disabled={submitting}
            onClick={() => {
              void handleSubmit();
            }}
          >
            {t('common.add')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
