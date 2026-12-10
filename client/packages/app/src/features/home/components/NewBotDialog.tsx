import { useQueryClient } from '@tanstack/react-query';
import { Check, ChevronDown, Shield } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  BOT_TEMPLATES,
  uniqueTemplateHandle,
  validateBotHandle,
  type BotTemplateKey,
} from '../model/bot-templates';

import {
  BotAvatar,
  BotAvatarPicker,
  HarnessIcon,
} from '@/components/bot-avatar';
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
import {
  queryKeys,
  useBots,
  useConnectors,
  useHarnesses,
  useProjects,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  EFFORT_SHORT,
  HARNESS_ORDER,
  REASONING_EFFORTS,
  type BotColorToken,
  type BotIconName,
  type BotPermissionMode,
  type HarnessId,
  type ReasoningEffort,
} from '@/lib/api';
import { buildHarnessCapabilityCatalog } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import type { MessageKey } from '@/lib/i18n';
import { navigateBot } from '@/lib/navigation';
import { useDialog, useOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const PERM_LABEL_KEYS: Record<BotPermissionMode, MessageKey> = {
  inherit: 'bot.permInherit',
  ask: 'composer.permAskLabel',
  accept_edits: 'composer.permAcceptEditsLabel',
  smart_auto: 'composer.permSmartAutoLabel',
  full_access: 'composer.permFullAccessLabel',
};

const PERM_ORDER: readonly BotPermissionMode[] = [
  'inherit',
  'ask',
  'accept_edits',
  'smart_auto',
  'full_access',
];

const HARNESS_DISPLAY_NAMES: Record<HarnessId, string> = {
  native: 'Ello Native',
  claude: 'Claude Code',
  codex: 'Codex',
  agy: 'Antigravity',
};

interface DraftBotForm {
  template: BotTemplateKey;
  icon: BotIconName;
  color: BotColorToken;
  avatar?: string;
  handle: string;
  role: string;
  soul: string;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: BotPermissionMode;
  projects: string[];
  tools: { web: boolean; browser: boolean; terminal: boolean };
  connectorIds: string[];
}

const TEMPLATE_AVATARS: Record<BotTemplateKey, string> = {
  blank: 'preset:robot',
  dev: 'preset:turtle',
  brief: 'preset:owl',
  research: 'preset:fox',
  qa: 'preset:shiba',
};

function initialForm(defaultModel = ''): DraftBotForm {
  const blank = BOT_TEMPLATES[0];
  return {
    template: 'blank',
    icon: blank?.icon ?? 'spark',
    color: blank?.color ?? 'indigo',
    avatar: TEMPLATE_AVATARS.blank,
    handle: '',
    role: '',
    soul: '',
    engine: blank?.engine ?? 'native',
    model: defaultModel,
    effort: blank?.effort ?? 'medium',
    fast: false,
    perm: blank?.perm ?? 'accept_edits',
    projects: [],
    tools: { web: false, browser: false, terminal: false },
    connectorIds: [],
  };
}

/** 新建 Bot 对话框：模板预设、头像与色盘、@handle 校验、动态 `/v1/harnesses` 引擎/模型、五级权限、范围与人设说明。 */
export function NewBotDialog() {
  const open = useDialog() === 'new-bot';
  const openDialog = useOverlaysActions().openDialog;
  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots } = useBots();
  const { projects } = useProjects();
  const { connectors } = useConnectors();
  const { harnesses } = useHarnesses();
  const { t, pick } = useI18n();

  const harnessCatalog = useMemo(
    () => buildHarnessCapabilityCatalog(harnesses),
    [harnesses],
  );

  const pickDefaultModel = useCallback(
    (engineId: HarnessId): string => {
      const cap = harnessCatalog[engineId];
      return cap.models[0]?.id ?? '';
    },
    [harnessCatalog],
  );

  const [form, setForm] = useState<DraftBotForm>(() => initialForm());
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

  const existingHandles = useMemo(() => bots.map((b) => b.handle), [bots]);

  const effectiveModel = form.model || pickDefaultModel(form.engine);

  const close = useCallback(() => {
    openDialog(null);
    setForm(initialForm());
    setHandleError(null);
  }, [openDialog]);

  const applyTemplate = useCallback(
    (key: BotTemplateKey) => {
      const tpl = BOT_TEMPLATES.find((item) => item.key === key);
      if (!tpl) return;
      setForm({
        template: key,
        icon: tpl.icon,
        color: tpl.color,
        avatar: TEMPLATE_AVATARS[key],
        handle: uniqueTemplateHandle(tpl.handle, existingHandles),
        role: pick(tpl.role),
        soul: pick(tpl.soul),
        engine: tpl.engine,
        model: pickDefaultModel(tpl.engine),
        effort: tpl.effort,
        fast: tpl.fast,
        perm: tpl.perm,
        projects: [],
        tools: { ...tpl.tools },
        connectorIds: [],
      });
      setHandleError(null);
    },
    [existingHandles, pick, pickDefaultModel],
  );

  const handleSubmit = useCallback(async () => {
    const check = validateBotHandle(form.handle, existingHandles);
    if (check.errorKey) {
      setHandleError(t(check.errorKey));
      handleInputRef.current?.focus();
      return;
    }
    if (!shell || submitting) return;
    setSubmitting(true);
    try {
      const created = await shell.api.createBot({
        handle: check.handle,
        display_name: check.handle,
        role: form.role.trim() || check.handle,
        icon: form.icon,
        color: form.color,
        avatar_ref: form.avatar ?? null,
        default_harness_id: form.engine,
        default_model: effectiveModel || null,
        default_effort: form.effort,
        default_fast: form.fast,
        default_permission_mode: form.perm,
        computer_target: 'local',
        who_can_ask: 'owner_only',
        allowed_skills: [],
        enabled: true,
        muted: false,
        paused: false,
        project_ids: form.projects,
        tools_config: {
          web: form.tools.web,
          browser: form.tools.browser,
          terminal: form.tools.terminal,
          computer_use: false,
        },
        initial_soul: form.soul.trim()
          ? `# @${check.handle}\n\n${form.soul.trim()}\n`
          : `# @${check.handle}\n\n`,
      });
      if (form.connectorIds.length > 0) {
        await Promise.allSettled(
          form.connectorIds.map((cid) =>
            shell.api.grantConnectorBotAcl(cid, created.id),
          ),
        );
      }
      void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      if (!mountedRef.current) return;
      close();
      getPrefsActions().setRightPanelOpen(true);
      getWorkbenchActions().setActiveTab('info');
      navigateBot(created.id);
      toast(`${t('bot.created')} @${created.handle}`);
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
    effectiveModel,
    existingHandles,
    form,
    queryClient,
    shell,
    submitting,
    t,
  ]);

  const activeHarnessName = HARNESS_DISPLAY_NAMES[form.engine];
  const activePermLabelKey = PERM_LABEL_KEYS[form.perm];

  const orderedHarnessIds = useMemo(() => {
    const present = new Set(harnesses.map((h) => h.harness_id));
    if (present.size === 0) return HARNESS_ORDER;
    return HARNESS_ORDER.filter((id) => present.has(id));
  }, [harnesses]);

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
                    <BotAvatar
                      icon={tpl.icon}
                      color={tpl.color}
                      avatar={TEMPLATE_AVATARS[tpl.key]}
                      size="xs"
                    />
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
                    className="rounded-[12px] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                  >
                    <BotAvatar
                      icon={form.icon}
                      color={form.color}
                      avatar={form.avatar}
                      size="lg"
                    />
                  </button>
                </PopoverTrigger>
                <PopoverContent align="start" className="w-64 p-3">
                  <BotAvatarPicker
                    avatar={form.avatar}
                    icon={form.icon}
                    color={form.color}
                    onChange={(patch) => {
                      setForm((prev) => ({
                        ...prev,
                        ...(patch.avatar !== undefined
                          ? { avatar: patch.avatar || undefined }
                          : {}),
                        ...(patch.icon ? { icon: patch.icon } : {}),
                        ...(patch.color ? { color: patch.color } : {}),
                      }));
                    }}
                  />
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

          {/* Harness + Model + Effort + Permission */}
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
                      <span>{activeHarnessName}</span>
                      {effectiveModel && (
                        <>
                          <span aria-hidden className="text-muted-foreground">
                            ·
                          </span>
                          <span className="truncate font-normal text-muted-foreground">
                            {effectiveModel}
                          </span>
                        </>
                      )}
                    </span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align="start"
                  className="max-h-72 w-64 overflow-y-auto"
                >
                  {orderedHarnessIds.map((engineId, idx) => {
                    const cap = harnessCatalog[engineId];
                    const models = cap.models;
                    return (
                      <div key={engineId}>
                        {idx > 0 && <DropdownMenuSeparator />}
                        <DropdownMenuLabel className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                          <HarnessIcon engine={engineId} />
                          {HARNESS_DISPLAY_NAMES[engineId]}
                        </DropdownMenuLabel>
                        {models.length > 0 ? (
                          models.map((model) => (
                            <DropdownMenuItem
                              key={`${engineId}:${model.id}`}
                              onSelect={() => {
                                setForm((prev) => ({
                                  ...prev,
                                  engine: engineId,
                                  model: model.id,
                                }));
                              }}
                            >
                              <span className="flex-1">{model.name}</span>
                              {form.engine === engineId &&
                                effectiveModel === model.id && (
                                  <Check className="size-3.5 text-primary" />
                                )}
                            </DropdownMenuItem>
                          ))
                        ) : (
                          <DropdownMenuItem
                            onSelect={() => {
                              setForm((prev) => ({
                                ...prev,
                                engine: engineId,
                                model: '',
                              }));
                            }}
                          >
                            <span className="flex-1">
                              {HARNESS_DISPLAY_NAMES[engineId]}
                            </span>
                            {form.engine === engineId && (
                              <Check className="size-3.5 text-primary" />
                            )}
                          </DropdownMenuItem>
                        )}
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
                <DropdownMenuContent align="end" className="w-52">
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
                  ['terminal', 'bot.tTerm'],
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
                const on = form.connectorIds.includes(connector.id);
                return (
                  <ToggleChip
                    key={connector.id}
                    pressed={on}
                    onClick={() => {
                      setForm((prev) => ({
                        ...prev,
                        connectorIds: on
                          ? prev.connectorIds.filter(
                              (id) => id !== connector.id,
                            )
                          : [...prev.connectorIds, connector.id],
                      }));
                    }}
                  >
                    {connector.name}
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
