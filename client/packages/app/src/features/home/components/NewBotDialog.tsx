import { Check, ChevronDown, Shield } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  BOT_COLOR_OPTIONS,
  BOT_ICON_OPTIONS,
  BOT_TEMPLATES,
  uniqueTemplateHandle,
  validateBotHandle,
  type BotTemplateKey,
} from '../model/bot-templates';

import { BotAvatar, BotIconGlyph, HarnessIcon } from '@/components/bot-avatar';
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
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { Textarea } from '@/components/ui/textarea';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  EFFORT_SHORT,
  HARNESS_ORDER,
  HARNESSES,
  REASONING_EFFORTS,
  type BotColorToken,
  type BotIconName,
  type HarnessId,
  type PermissionMode,
  type ReasoningEffort,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateBot } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const PERM_LABEL_KEYS: Record<
  PermissionMode,
  | 'bot.permInherit'
  | 'composer.permAsk'
  | 'composer.permDefault'
  | 'composer.permTurbo'
> = {
  inherit: 'bot.permInherit',
  ask: 'composer.permAsk',
  default: 'composer.permDefault',
  turbo: 'composer.permTurbo',
};

const PERM_ORDER: readonly PermissionMode[] = [
  'inherit',
  'ask',
  'default',
  'turbo',
];

interface DraftBotForm {
  template: BotTemplateKey;
  icon: BotIconName;
  color: BotColorToken;
  handle: string;
  role: string;
  soul: string;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: PermissionMode;
  projects: string[];
  tools: { web: boolean; browser: boolean; term: boolean };
  channels: string[];
}

function initialForm(): DraftBotForm {
  const blank = BOT_TEMPLATES[0];
  return {
    template: 'blank',
    icon: blank?.icon ?? 'spark',
    color: blank?.color ?? 'indigo',
    handle: '',
    role: '',
    soul: '',
    engine: blank?.engine ?? 'native',
    model: blank?.model ?? 'Ello Lite',
    effort: blank?.effort ?? 'default',
    fast: false,
    perm: 'default',
    projects: [],
    tools: { web: false, browser: false, term: false },
    channels: [],
  };
}

/** 新建 Bot 对话框：模板预设、头像与色盘、@handle 校验、引擎/模型、权限、范围与人设说明。 */
export function NewBotDialog() {
  const open = useUiStore((state) => state.dialog === 'new-bot');
  const openDialog = useUiStore((state) => state.openDialog);
  const shell = useShell();
  const workbench = useWorkbench();
  const { t, pick } = useI18n();

  const [form, setForm] = useState<DraftBotForm>(initialForm);
  const [handleError, setHandleError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const handleInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const bots = useMemo(
    () => workbench.data?.bots ?? [],
    [workbench.data?.bots],
  );
  const projects = useMemo(
    () => workbench.data?.projects ?? [],
    [workbench.data?.projects],
  );
  const connectors = useMemo(
    () => workbench.data?.connectors ?? [],
    [workbench.data?.connectors],
  );
  const existingBotIds = useMemo(() => bots.map((b) => b.id), [bots]);

  const close = useCallback(() => {
    openDialog(null);
    setForm(initialForm());
    setHandleError(null);
  }, [openDialog]);

  const applyTemplate = useCallback(
    (key: BotTemplateKey) => {
      const tpl = BOT_TEMPLATES.find((item) => item.key === key);
      if (!tpl) return;
      const availableProjectIds = new Set(projects.map((p) => p.id));
      const availableChannelIds = new Set(connectors.map((c) => c.id));
      setForm({
        template: key,
        icon: tpl.icon,
        color: tpl.color,
        handle: uniqueTemplateHandle(tpl.id, existingBotIds),
        role: pick(tpl.role),
        soul: pick(tpl.soul),
        engine: tpl.engine,
        model: tpl.model,
        effort: tpl.effort,
        fast: tpl.fast,
        perm: tpl.perm,
        projects: tpl.projects.filter((id) => availableProjectIds.has(id)),
        tools: { ...tpl.tools },
        channels: tpl.channels.filter((id) => availableChannelIds.has(id)),
      });
      setHandleError(null);
    },
    [connectors, existingBotIds, pick, projects],
  );

  const handleSubmit = useCallback(async () => {
    const check = validateBotHandle(form.handle, existingBotIds);
    if (check.errorKey) {
      setHandleError(t(check.errorKey));
      handleInputRef.current?.focus();
      return;
    }
    if (!shell || submitting) return;
    setSubmitting(true);
    try {
      const created = await shell.api.createBot({
        id: check.handle,
        icon: form.icon,
        color: form.color,
        role: form.role.trim() || check.handle,
        engine: form.engine,
        model: form.model,
        effort: form.effort,
        fast: form.fast,
        perm: form.perm,
        projects: form.projects,
        tools: form.tools,
        channels: form.channels,
        soul: form.soul.trim()
          ? `# @${check.handle}\n\n${form.soul.trim()}\n`
          : `# @${check.handle}\n\n`,
      });
      await workbench.refresh();
      if (!mountedRef.current) return;
      close();
      getPrefsState().setRightPanelOpen(true);
      getUiState().setActiveTab('info');
      navigateBot(created.id);
      toast(`${t('bot.created')} @${created.id}`);
    } catch (error: unknown) {
      if (mountedRef.current) {
        toast.error(describeError(error).text);
      }
    } finally {
      if (mountedRef.current) {
        setSubmitting(false);
      }
    }
  }, [close, existingBotIds, form, shell, submitting, t, workbench]);

  const activeHarness = HARNESSES[form.engine];
  const activePermLabelKey = PERM_LABEL_KEYS[form.perm];

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) close();
      }}
    >
      <DialogContent className="flex max-h-[85dvh] flex-col gap-0 p-0 sm:max-w-xl">
        <DialogHeader className="border-b border-border px-6 py-4">
          <DialogTitle>{t('nav.newBot')}</DialogTitle>
          <DialogDescription className="sr-only">
            {t('bot.createTitle')}
          </DialogDescription>
        </DialogHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-6 py-5">
          {/* Templates */}
          <div className="flex flex-col gap-2">
            <span className="text-xs font-semibold text-muted-foreground">
              {t('bot.templates')}
            </span>
            <div className="flex flex-wrap gap-1.5">
              {BOT_TEMPLATES.map((tpl) => {
                const pressed = form.template === tpl.key;
                return (
                  <button
                    key={tpl.key}
                    type="button"
                    aria-pressed={pressed}
                    onClick={() => {
                      applyTemplate(tpl.key);
                    }}
                    className={cn(
                      'inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs font-medium transition-colors',
                      pressed
                        ? 'border-primary/50 bg-primary/10 text-foreground'
                        : 'border-border bg-background text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                    )}
                  >
                    <BotAvatar icon={tpl.icon} color={tpl.color} size="xs" />
                    <span>{t(tpl.labelKey)}</span>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Identity row */}
          <div className="grid grid-cols-[auto_1fr_1fr] items-start gap-3">
            <div className="pt-5">
              <Popover>
                <PopoverTrigger asChild>
                  <button
                    type="button"
                    aria-label={t('bot.changeAvatar')}
                    className="rounded-[11px] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                  >
                    <BotAvatar icon={form.icon} color={form.color} size="lg" />
                  </button>
                </PopoverTrigger>
                <PopoverContent className="w-56 p-3">
                  <div className="flex flex-col gap-3">
                    <div>
                      <div className="mb-1.5 text-2xs font-medium text-muted-foreground">
                        {t('bot.icon')}
                      </div>
                      <div className="grid grid-cols-6 gap-1">
                        {BOT_ICON_OPTIONS.map((iconName) => (
                          <button
                            key={iconName}
                            type="button"
                            aria-label={iconName}
                            aria-pressed={form.icon === iconName}
                            onClick={() => {
                              setForm((prev) => ({ ...prev, icon: iconName }));
                            }}
                            className={cn(
                              'inline-grid size-7 place-items-center rounded-md border transition-colors',
                              form.icon === iconName
                                ? 'border-primary bg-primary/10 text-primary'
                                : 'border-transparent text-muted-foreground hover:bg-accent hover:text-foreground',
                            )}
                          >
                            <BotIconGlyph name={iconName} className="size-4" />
                          </button>
                        ))}
                      </div>
                    </div>
                    <div>
                      <div className="mb-1.5 text-2xs font-medium text-muted-foreground">
                        {t('bot.color')}
                      </div>
                      <div className="flex items-center gap-2">
                        {BOT_COLOR_OPTIONS.map((opt) => (
                          <button
                            key={opt.token}
                            type="button"
                            aria-label={opt.token}
                            aria-pressed={form.color === opt.token}
                            onClick={() => {
                              setForm((prev) => ({
                                ...prev,
                                color: opt.token,
                              }));
                            }}
                            className={cn(
                              'size-6 rounded-full transition-transform',
                              opt.swatchClass,
                              form.color === opt.token
                                ? 'scale-110 ring-2 ring-ring ring-offset-2 ring-offset-popover'
                                : 'opacity-80 hover:opacity-100',
                            )}
                          />
                        ))}
                      </div>
                    </div>
                  </div>
                </PopoverContent>
              </Popover>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="nb-handle">{t('bot.handle')}</Label>
              <div className="relative flex items-center">
                <span
                  aria-hidden
                  className="pointer-events-none absolute left-2.5 font-mono text-sm text-muted-foreground"
                >
                  @
                </span>
                <Input
                  ref={handleInputRef}
                  id="nb-handle"
                  value={form.handle}
                  placeholder="my-bot"
                  autoComplete="off"
                  spellCheck={false}
                  aria-invalid={Boolean(handleError)}
                  aria-describedby={handleError ? 'nb-handle-error' : undefined}
                  onChange={(event) => {
                    setForm((prev) => ({
                      ...prev,
                      handle: event.target.value,
                    }));
                    if (handleError) setHandleError(null);
                  }}
                  className="pl-6 font-mono text-sm"
                />
              </div>
              {handleError && (
                <p
                  id="nb-handle-error"
                  role="alert"
                  className="text-2xs text-destructive"
                >
                  {handleError}
                </p>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="nb-role">{t('bot.roleLine')}</Label>
              <Input
                id="nb-role"
                value={form.role}
                placeholder={t('bot.rolePh')}
                onChange={(event) => {
                  setForm((prev) => ({ ...prev, role: event.target.value }));
                }}
              />
            </div>
          </div>

          {/* Soul */}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="nb-soul">{t('bot.personaDuty')}</Label>
            <Textarea
              id="nb-soul"
              rows={3}
              value={form.soul}
              placeholder={t('bot.personaPh')}
              onChange={(event) => {
                setForm((prev) => ({ ...prev, soul: event.target.value }));
              }}
            />
          </div>

          {/* Harness + Model + Permission */}
          <div className="flex flex-col gap-2">
            <span className="text-xs font-semibold text-muted-foreground">
              {t('bot.agentAndModel')}
            </span>
            <div className="flex flex-wrap items-center gap-2">
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('bot.agentAndModel')}
                    className="flex-1 justify-between"
                  >
                    <span className="inline-flex items-center gap-1.5 truncate">
                      <HarnessIcon engine={form.engine} />
                      <span>{pick(activeHarness.label)}</span>
                      <span aria-hidden className="text-muted-foreground">
                        ·
                      </span>
                      <span className="truncate font-normal text-muted-foreground">
                        {form.model}
                      </span>
                    </span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align="start"
                  className="max-h-72 w-64 overflow-y-auto"
                >
                  {HARNESS_ORDER.map((engineId, idx) => {
                    const spec = HARNESSES[engineId];
                    return (
                      <div key={engineId}>
                        {idx > 0 && <DropdownMenuSeparator />}
                        <DropdownMenuLabel className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                          <HarnessIcon engine={engineId} />
                          {pick(spec.label)}
                        </DropdownMenuLabel>
                        {spec.models.map((modelName) => (
                          <DropdownMenuItem
                            key={`${engineId}:${modelName}`}
                            onSelect={() => {
                              setForm((prev) => ({
                                ...prev,
                                engine: engineId,
                                model: modelName,
                              }));
                            }}
                          >
                            <span className="flex-1">{modelName}</span>
                            {form.engine === engineId &&
                              form.model === modelName && (
                                <Check className="size-3.5 text-primary" />
                              )}
                          </DropdownMenuItem>
                        ))}
                      </div>
                    );
                  })}
                </DropdownMenuContent>
              </DropdownMenu>

              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('composer.effort')}
                  >
                    <span>{EFFORT_SHORT[form.effort]}</span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-36">
                  {REASONING_EFFORTS.map((effort) => (
                    <DropdownMenuItem
                      key={effort}
                      onSelect={() => {
                        setForm((prev) => ({ ...prev, effort }));
                      }}
                    >
                      <span className="flex-1">{EFFORT_SHORT[effort]}</span>
                      {form.effort === effort && (
                        <Check className="size-3.5 text-primary" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>

              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('bot.permissions')}
                  >
                    <Shield className="size-3.5 text-muted-foreground" />
                    <span>{t(activePermLabelKey)}</span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-48">
                  {PERM_ORDER.map((choice) => (
                    <DropdownMenuItem
                      key={choice}
                      onSelect={() => {
                        setForm((prev) => ({ ...prev, perm: choice }));
                      }}
                    >
                      <span className="flex-1">
                        {t(PERM_LABEL_KEYS[choice])}
                      </span>
                      {form.perm === choice && (
                        <Check className="size-3.5 text-primary" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>

          {/* Scope: projects, tools, connectors */}
          <div className="flex flex-col gap-3 rounded-xl border border-border bg-muted/30 p-3.5">
            <ScopeRow label={t('bot.linkedProj')}>
              {projects.map((project) => {
                const on = form.projects.includes(project.id);
                return (
                  <ToggleChip
                    key={project.id}
                    pressed={on}
                    mono
                    onClick={() => {
                      setForm((prev) => ({
                        ...prev,
                        projects: on
                          ? prev.projects.filter((id) => id !== project.id)
                          : [...prev.projects, project.id],
                      }));
                    }}
                  >
                    {project.name}
                  </ToggleChip>
                );
              })}
            </ScopeRow>

            <ScopeRow label={t('bot.tools')}>
              {(
                [
                  ['web', 'bot.tWeb'],
                  ['browser', 'bot.tBrowser'],
                  ['term', 'bot.tTerm'],
                ] as const
              ).map(([toolKey, labelKey]) => {
                const on = form.tools[toolKey];
                return (
                  <ToggleChip
                    key={toolKey}
                    pressed={on}
                    onClick={() => {
                      setForm((prev) => ({
                        ...prev,
                        tools: { ...prev.tools, [toolKey]: !on },
                      }));
                    }}
                  >
                    {t(labelKey)}
                  </ToggleChip>
                );
              })}
            </ScopeRow>

            <ScopeRow label={t('nav.connectors')}>
              {connectors.map((connector) => {
                const on = form.channels.includes(connector.id);
                return (
                  <ToggleChip
                    key={connector.id}
                    pressed={on}
                    onClick={() => {
                      setForm((prev) => ({
                        ...prev,
                        channels: on
                          ? prev.channels.filter((id) => id !== connector.id)
                          : [...prev.channels, connector.id],
                      }));
                    }}
                  >
                    {pick(connector.name)}
                  </ToggleChip>
                );
              })}
            </ScopeRow>
          </div>
        </div>

        <DialogFooter className="border-t border-border px-6 py-3.5">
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
            {t('bot.createTitle')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ScopeRow({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex items-center gap-3">
      <span className="w-20 shrink-0 text-xs text-muted-foreground">
        {label}
      </span>
      <div className="flex flex-wrap gap-1.5">{children}</div>
    </div>
  );
}

function ToggleChip({
  pressed,
  mono = false,
  onClick,
  children,
}: {
  pressed: boolean;
  mono?: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      onClick={onClick}
      className={cn(
        'inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs transition-colors',
        mono && 'font-mono',
        pressed
          ? 'border-primary/50 bg-primary/10 font-medium text-foreground'
          : 'border-border bg-background text-muted-foreground hover:text-foreground',
      )}
    >
      {pressed && <Check aria-hidden className="size-3 text-primary" />}
      {children}
    </button>
  );
}
