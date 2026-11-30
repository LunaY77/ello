import { Check, ChevronDown } from 'lucide-react';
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
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';

const PATH_RE = /^(~\/|\/)./;

/** 添加项目对话框：校验项目名称、本地路径（`~/` 或 `/` 开头）与默认负责 Bot。 */
export function AddProjectDialog() {
  const open = useUiStore((state) => state.dialog === 'add-project');
  const openDialog = useUiStore((state) => state.openDialog);
  const shell = useShell();
  const workbench = useWorkbench();
  const { t, pick } = useI18n();

  const bots = useMemo(
    () => workbench.data?.bots ?? [],
    [workbench.data?.bots],
  );
  const projects = useMemo(
    () => workbench.data?.projects ?? [],
    [workbench.data?.projects],
  );

  const [name, setName] = useState('');
  const [path, setPath] = useState('~/code/');
  const [defaultBot, setDefaultBot] = useState('');
  const [nameError, setNameError] = useState<string | null>(null);
  const [pathError, setPathError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const nameInputRef = useRef<HTMLInputElement>(null);
  const pathInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const effectiveDefaultBot = useMemo(() => {
    if (defaultBot && bots.some((b) => b.id === defaultBot)) return defaultBot;
    return bots[0]?.id ?? '';
  }, [bots, defaultBot]);

  const selectedBot = useMemo(
    () => bots.find((b) => b.id === effectiveDefaultBot) ?? null,
    [bots, effectiveDefaultBot],
  );

  const close = useCallback(() => {
    openDialog(null);
    setName('');
    setPath('~/code/');
    setDefaultBot('');
    setNameError(null);
    setPathError(null);
  }, [openDialog]);

  const handleSubmit = useCallback(async () => {
    const trimmedName = name.trim();
    const trimmedPath = path.trim();
    let nextNameErr: string | null = null;
    let nextPathErr: string | null = null;

    if (!trimmedName) {
      nextNameErr = t('project.nameReq');
    } else if (
      projects.some((p) => p.name.toLowerCase() === trimmedName.toLowerCase())
    ) {
      nextNameErr = t('project.exists');
    }

    if (!PATH_RE.test(trimmedPath)) {
      nextPathErr = t('project.pathBad');
    }

    if (!effectiveDefaultBot) {
      nextNameErr = nextNameErr ?? t('home.needBot');
    }

    setNameError(nextNameErr);
    setPathError(nextPathErr);

    if (nextNameErr) {
      nameInputRef.current?.focus();
      return;
    }
    if (nextPathErr) {
      pathInputRef.current?.focus();
      return;
    }

    if (!shell || submitting) return;
    setSubmitting(true);
    try {
      const created = await shell.api.createProject({
        name: trimmedName,
        path: trimmedPath,
        defaultBot: effectiveDefaultBot,
      });
      await workbench.refresh();
      if (!mountedRef.current) return;
      close();
      toast(`${t('project.added')} ${created.name}`);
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
    close,
    effectiveDefaultBot,
    name,
    path,
    projects,
    shell,
    submitting,
    t,
    workbench,
  ]);

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) close();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t('nav.addProject')}</DialogTitle>
          <DialogDescription className="sr-only">
            {t('nav.addProject')}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-1">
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
                setName(event.target.value);
                if (nameError) setNameError(null);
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
            <Label htmlFor="ap-path">{t('project.path')}</Label>
            <Input
              ref={pathInputRef}
              id="ap-path"
              value={path}
              spellCheck={false}
              aria-invalid={Boolean(pathError)}
              aria-describedby={pathError ? 'ap-path-err' : undefined}
              onChange={(event) => {
                setPath(event.target.value);
                if (pathError) setPathError(null);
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
                        icon={selectedBot.icon}
                        color={selectedBot.color}
                        size="xs"
                      />
                      <span className="font-mono text-xs">
                        @{selectedBot.id}
                      </span>
                      <span className="truncate text-xs font-normal text-muted-foreground">
                        {pick(selectedBot.role)}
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
                        setDefaultBot(bot.id);
                      }}
                    >
                      <BotAvatar icon={bot.icon} color={bot.color} size="xs" />
                      <span className="font-mono text-xs">@{bot.id}</span>
                      <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                        {pick(bot.role)}
                      </span>
                      {effectiveDefaultBot === bot.id && (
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
