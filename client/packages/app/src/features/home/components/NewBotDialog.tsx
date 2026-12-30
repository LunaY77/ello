import { useQueryClient } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  BOT_TEMPLATES,
  uniqueTemplateBotName,
  validateNewBotName,
  type BotTemplateKey,
} from '../model/bot-templates';

import {
  formatOfferOrigin,
  NEW_BOT_COPY,
  NEW_BOT_TEMPLATE_AVATARS,
  type NewBotPopoverId,
} from './new-bot-copy';
import { NewBotIdentityStage } from './NewBotIdentityStage';
import { NewBotPropertyGrid } from './NewBotPropertyGrid';
import { NewBotTemplateMenu } from './NewBotTemplateMenu';

import { resolveBotAvatarPresetKeyWithFallback } from '@/components/bot-avatar';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  queryKeys,
  useBotFolders,
  useBots,
  useConnectors,
  useHarnesses,
  useProjects,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  HARNESS_ORDER,
  type Bot,
  type BotColorToken,
  type BotIconName,
  type BotPermissionMode,
  type HarnessId,
  type ReasoningEffort,
} from '@/lib/api';
import { buildHarnessCapabilityCatalog } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { navigateBot } from '@/lib/navigation';
import {
  useDialog,
  useNewBotOfferDraft,
  useOverlaysActions,
  type NewBotOfferDraft,
} from '@/store/overlays';

interface DraftBotForm {
  template: BotTemplateKey;
  icon: BotIconName;
  color: BotColorToken;
  avatar?: string;
  name: string;
  role: string;
  soul: string;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: BotPermissionMode;
  folderId: string | null;
  projects: string[];
  connectorIds: string[];
}

export interface NewBotDialogProps {
  /** 可选受控提议草稿（未传时自动读取 `overlays.newBotOfferDraft`）。 */
  proposal?: NewBotOfferDraft | null;
  /** 当由提议草稿创建成功时的可选回调。 */
  onAcceptedOffer?: (created: Bot) => void;
  /** Storybook / 受控场景可选：覆盖默认展开状态。 */
  openOverride?: boolean;
  /** Storybook / 测试场景可选：初始打开指定浮层。 */
  initialPopover?: NewBotPopoverId | null;
  /** Storybook / 测试场景可选：初始套用指定模板。 */
  initialTemplate?: BotTemplateKey;
  /** Storybook / 测试场景可选：初始展示名称校验错误。 */
  initialNameError?: string | null;
}

function createBlankForm(defaultModel = ''): DraftBotForm {
  const blank = BOT_TEMPLATES[0];
  return {
    template: 'blank',
    icon: blank?.icon ?? 'spark',
    color: blank?.color ?? 'indigo',
    avatar: NEW_BOT_TEMPLATE_AVATARS.blank,
    name: '',
    role: '',
    soul: '',
    engine: blank?.engine ?? 'native',
    model: defaultModel,
    effort: blank?.effort ?? 'medium',
    fast: false,
    perm: blank?.perm ?? 'inherit',
    folderId: null,
    projects: [],
    connectorIds: [],
  };
}

function stripMatchingLeadingH1(rawSoul: string, botName: string): string {
  const trimmed = rawSoul.trim();
  if (!trimmed) return '';
  const newlineIdx = trimmed.indexOf('\n');
  const firstLine = (
    newlineIdx >= 0 ? trimmed.slice(0, newlineIdx) : trimmed
  ).trim();
  if (!firstLine.startsWith('# ')) return rawSoul;
  const headingText = firstLine.slice(2).trim();
  if (headingText.toLowerCase() !== botName.trim().toLowerCase()) {
    return rawSoul;
  }
  return newlineIdx >= 0 ? trimmed.slice(newlineIdx + 1).trimStart() : '';
}

function buildInitialSoulDocument(botName: string, rawSoul: string): string {
  const trimmed = rawSoul.trim();
  if (!trimmed) {
    return `# ${botName}\n\n`;
  }
  if (/^#\s+\S/.test(trimmed)) {
    return `${trimmed}\n`;
  }
  return `# ${botName}\n\n${trimmed}\n`;
}

function createFormFromOffer(
  draft: NewBotOfferDraft,
  fallbackModel: (engine: HarnessId) => string,
): DraftBotForm {
  const p = draft.proposal;
  const engine: HarnessId = p.default_harness_id ?? 'native';
  return {
    template: 'blank',
    icon: 'spark',
    color: 'indigo',
    // 提议缺少显式 avatar_ref 时，按初始提议名一次性计算并锁定预设 key，
    // 确保后续修改 Bot 名称（如 reviewer -> reviewer123）时头像不随输入哈希突变。
    avatar: resolveBotAvatarPresetKeyWithFallback(
      p.avatar_ref,
      p.name || 'new-bot',
    ),
    name: p.name,
    role: p.role ?? '',
    soul: stripMatchingLeadingH1(p.initial_soul ?? '', p.name),
    engine,
    model: p.default_model ?? fallbackModel(engine),
    effort: p.default_effort ?? 'medium',
    fast: p.default_fast ?? false,
    perm: p.default_permission_mode ?? 'inherit',
    folderId: null,
    projects: [...(p.project_ids ?? [])],
    connectorIds: [...(p.connector_ids ?? [])],
  };
}

/**
 * `NewBotDialog`（`620 × 462px` 一屏零滚动、顶栏原地模板切换、56px 头像 3×3 选择器、
 * 三行自解释键值属性表、零灰色解释小字），同时服务顶栏/侧栏「+ 新建 Bot」与对话内 `BotCreateOfferCard`「编辑…」入口。
 */
export function NewBotDialog({
  proposal: controlledProposal,
  onAcceptedOffer,
  openOverride,
  initialPopover = null,
  initialTemplate,
  initialNameError = null,
}: NewBotDialogProps = {}) {
  const storeOpen = useDialog() === 'new-bot';
  const storeOfferDraft = useNewBotOfferDraft();
  const { openDialog, clearNewBotOfferDraft } = useOverlaysActions();
  const open = openOverride ?? storeOpen;
  const activeOffer =
    controlledProposal !== undefined ? controlledProposal : storeOfferDraft;

  const shell = useShell();
  const queryClient = useQueryClient();
  const { bots } = useBots({ include_paused: true, include_archived: true });
  const { folders } = useBotFolders();
  const { projects } = useProjects();
  const { connectors } = useConnectors();
  const { harnesses } = useHarnesses();
  const { t, pick, locale } = useI18n();

  const harnessCatalog = useMemo(
    () => buildHarnessCapabilityCatalog(harnesses),
    [harnesses],
  );

  const pickDefaultModel = useCallback(
    (engineId: HarnessId): string =>
      harnessCatalog[engineId].models[0]?.id ?? '',
    [harnessCatalog],
  );

  const [form, setForm] = useState<DraftBotForm>(() => createBlankForm());
  const [nameError, setNameError] = useState<string | null>(initialNameError);
  const [submitting, setSubmitting] = useState(false);
  const [openPopover, setOpenPopover] = useState<NewBotPopoverId | null>(
    initialPopover,
  );
  const nameInputRef = useRef<HTMLInputElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const existingNames = useMemo(() => bots.map((b) => b.name), [bots]);
  const effectiveModel = form.model || pickDefaultModel(form.engine);

  const buildTemplateForm = useCallback(
    (key: BotTemplateKey): DraftBotForm => {
      const tpl =
        BOT_TEMPLATES.find((item) => item.key === key) ?? BOT_TEMPLATES[0];
      if (!tpl) return createBlankForm(pickDefaultModel('native'));
      return {
        template: key,
        icon: tpl.icon,
        color: tpl.color,
        avatar: NEW_BOT_TEMPLATE_AVATARS[key],
        name:
          key === 'blank' ? '' : uniqueTemplateBotName(tpl.name, existingNames),
        role: pick(tpl.role),
        soul: pick(tpl.soul),
        engine: tpl.engine,
        model: pickDefaultModel(tpl.engine),
        effort: tpl.effort,
        fast: tpl.fast,
        perm: tpl.perm,
        folderId: null,
        projects: [],
        connectorIds: [],
      };
    },
    [existingNames, pick, pickDefaultModel],
  );

  // 弹窗打开或预填提议变化时同步草稿状态（支持 Storybook 初始态与重名冲突自动聚焦）。
  useEffect(() => {
    if (!open) return;
    setOpenPopover(initialPopover);
    if (activeOffer) {
      setForm(createFormFromOffer(activeOffer, pickDefaultModel));
      if (activeOffer.focusNameOnConflict) {
        setNameError(pick(NEW_BOT_COPY.errTaken));
        requestAnimationFrame(() => {
          nameInputRef.current?.focus();
          nameInputRef.current?.select();
        });
      } else {
        setNameError(initialNameError);
      }
      return;
    }
    if (initialTemplate && initialTemplate !== 'blank') {
      setForm(buildTemplateForm(initialTemplate));
    } else {
      setForm(createBlankForm(pickDefaultModel('native')));
    }
    setNameError(initialNameError);
    // 仅在 open / activeOffer / 初始夹具切换时初始化，不随用户键入重置。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    open,
    activeOffer?.offerId,
    activeOffer?.focusNameOnConflict,
    initialTemplate,
    initialPopover,
    initialNameError,
  ]);

  const close = useCallback(() => {
    openDialog(null);
    clearNewBotOfferDraft();
    setOpenPopover(null);
    setForm(createBlankForm());
    setNameError(null);
  }, [clearNewBotOfferDraft, openDialog]);

  const applyTemplate = useCallback(
    (key: BotTemplateKey) => {
      if (activeOffer && controlledProposal === undefined) {
        clearNewBotOfferDraft();
      }
      setForm(buildTemplateForm(key));
      setNameError(null);
    },
    [activeOffer, buildTemplateForm, clearNewBotOfferDraft, controlledProposal],
  );

  const handleSelectEngineModel = useCallback(
    (nextEngine: HarnessId, nextModel: string) => {
      setForm((prev) => ({
        ...prev,
        engine: nextEngine,
        model: nextModel,
      }));
    },
    [],
  );

  const handlePopoverOpenChange = useCallback(
    (id: NewBotPopoverId, next: boolean) => {
      setOpenPopover((prev) => (next ? id : prev === id ? null : prev));
    },
    [],
  );

  const handleSubmit = useCallback(async () => {
    const check = validateNewBotName(form.name, existingNames);
    if (check.errorKey) {
      setNameError(t(check.errorKey));
      setOpenPopover(null);
      nameInputRef.current?.focus();
      return;
    }
    if (!shell || submitting) return;
    setOpenPopover(null);
    setSubmitting(true);
    try {
      if (activeOffer) {
        const resolved = await shell.api.resolveBotOffer(
          activeOffer.sessionId,
          activeOffer.offerId,
          {
            action: 'accept',
            expected_revision: activeOffer.expectedRevision ?? undefined,
            expected_args_hash: activeOffer.expectedArgsHash ?? undefined,
            override_proposal: {
              name: check.name,
              role: form.role.trim() || check.name,
              avatar_ref: form.avatar ?? null,
              initial_soul: buildInitialSoulDocument(check.name, form.soul),
              default_harness_id: form.engine,
              default_model: effectiveModel || null,
              default_effort: form.effort,
              default_fast: form.fast,
              default_permission_mode: form.perm,
              project_ids: form.projects,
              connector_ids: form.connectorIds,
            },
          },
        );
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
        void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        void queryClient.invalidateQueries({ queryKey: ['inbox'] });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.transcript(activeOffer.sessionId),
        });
        if (form.connectorIds.length > 0) {
          void queryClient.invalidateQueries({ queryKey: ['connectors'] });
        }
        const createdBotId = resolved.created_bot_id?.trim() || null;
        const createdBotName = resolved.created_bot_name?.trim() || check.name;
        if (onAcceptedOffer && createdBotId) {
          try {
            const fetched = await shell.api.getBot(createdBotId);
            onAcceptedOffer(fetched);
          } catch {
            // Bot is already committed atomically; skip callback hydration failure.
          }
        }
        if (!mountedRef.current) return;
        close();
        toast(`${pick(NEW_BOT_COPY.createdPrefix)} ${createdBotName}`);
        return;
      }

      const nextFolderPosition = form.folderId
        ? bots
            .filter(
              (b) => !b.archived_at && (b.folder_id ?? null) === form.folderId,
            )
            .reduce((maxPos, b) => Math.max(maxPos, b.folder_position), -1) + 1
        : 0;

      const created = await shell.api.createBot({
        name: check.name,
        role: form.role.trim() || check.name,
        icon: form.icon,
        color: form.color,
        avatar_ref: form.avatar ?? null,
        folder_id: form.folderId,
        folder_position: nextFolderPosition,
        default_harness_id: form.engine,
        default_model: effectiveModel || null,
        default_effort: form.effort,
        default_fast: form.fast,
        default_permission_mode: form.perm,
        who_can_ask: 'owner_only',
        allowed_skills: [],
        enabled: true,
        muted: false,
        paused: false,
        project_ids: form.projects,
        initial_soul: buildInitialSoulDocument(check.name, form.soul),
      });
      if (form.connectorIds.length > 0) {
        await Promise.allSettled(
          form.connectorIds.map((cid) =>
            shell.api.grantConnectorBotAcl(cid, created.id),
          ),
        );
      }
      void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.botFolders() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() });
      if (!mountedRef.current) return;
      close();
      navigateBot(created.id);
      toast(`${pick(NEW_BOT_COPY.createdPrefix)} ${created.name}`);
    } catch (error: unknown) {
      if (activeOffer && error instanceof ApiError && error.status === 409) {
        const itemId = activeOffer.inboxItemId?.trim() || activeOffer.offerId;
        const itemKey = queryKeys.inboxItem(itemId);
        await queryClient.cancelQueries({ queryKey: itemKey });
        let hydrated = false;
        try {
          const latest = await shell.api.getInboxItem(itemId);
          queryClient.setQueryData(itemKey, latest);
          hydrated = true;
        } catch {
          // Fall back to list invalidation below.
        }
        void queryClient.invalidateQueries({
          queryKey: ['inbox'],
          predicate: hydrated
            ? (query) =>
                !(
                  query.queryKey[0] === 'inbox' &&
                  query.queryKey[1] === 'item' &&
                  query.queryKey[2] === itemId
                )
            : undefined,
        });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.transcript(activeOffer.sessionId),
        });
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
      }
      if (mountedRef.current) {
        toast.error(describeError(error, locale).text);
      }
    } finally {
      if (mountedRef.current) {
        setSubmitting(false);
      }
    }
  }, [
    activeOffer,
    bots,
    close,
    effectiveModel,
    existingNames,
    form,
    locale,
    onAcceptedOffer,
    pick,
    queryClient,
    shell,
    submitting,
    t,
  ]);

  const isSubmitDisabled = submitting || form.name.trim() === '';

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
      <DialogContent
        showCloseButton={false}
        data-testid="new-bot-dialog"
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault();
            if (!isSubmitDisabled) {
              void handleSubmit();
            }
          }
        }}
        className="flex w-[620px] max-w-[calc(100vw-2rem)] flex-col gap-0 overflow-visible rounded-[14px] border-border bg-popover p-0 text-popover-foreground shadow-lg data-[state=closed]:duration-120 data-[state=closed]:ease-[var(--ease-out)] data-[state=open]:duration-160 data-[state=open]:ease-[var(--ease-out)] sm:max-w-[620px]"
      >
        {/* Zone 1: Header + Inline Template Switcher */}
        <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-border/75 pr-3.5 pl-5">
          <DialogTitle className="m-0 text-[14px] font-semibold tracking-[-0.012em] text-foreground">
            {pick(NEW_BOT_COPY.title)}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {pick(NEW_BOT_COPY.title)}
          </DialogDescription>
          <div className="flex items-center gap-1.5">
            <NewBotTemplateMenu
              template={form.template}
              open={openPopover === 'templates'}
              onOpenChange={(next) => {
                handlePopoverOpenChange('templates', next);
              }}
              onSelectTemplate={applyTemplate}
            />
            <div aria-hidden="true" className="mx-0.5 h-4 w-px bg-border/75" />
            <button
              type="button"
              onClick={close}
              aria-label={pick(NEW_BOT_COPY.close)}
              className="grid size-7 place-items-center rounded-[7px] text-muted-foreground transition-[background-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.95] pointer-hover:bg-accent pointer-hover:text-foreground"
            >
              <X aria-hidden="true" className="size-[15px]" />
            </button>
          </div>
        </header>

        {/* Body (620 × 462px 一屏零滚动；仅超矮视口允许内部滚动) */}
        <div className="flex max-h-[calc(100dvh-116px)] flex-col gap-[14px] overflow-y-auto px-5 pt-[18px] pb-[14px]">
          {/* Zone 2: Identity Stage */}
          <NewBotIdentityStage
            avatar={form.avatar}
            name={form.name}
            role={form.role}
            nameError={nameError}
            nameInputRef={nameInputRef}
            avatarOpen={openPopover === 'avatar'}
            onAvatarOpenChange={(next) => {
              handlePopoverOpenChange('avatar', next);
            }}
            onAvatarChange={(nextAvatar) => {
              setForm((prev) => ({ ...prev, avatar: nextAvatar }));
            }}
            onNameChange={(nextName) => {
              setForm((prev) => ({ ...prev, name: nextName }));
              if (nameError) setNameError(null);
            }}
            onRoleChange={(nextRole) => {
              setForm((prev) => ({ ...prev, role: nextRole }));
            }}
          />

          {/* Zone 3: Unified Prompt Canvas (强制 resize-none，消除斜纹拉手) */}
          <div className="rounded-[10px] border border-border bg-muted/55 transition-[background-color,border-color,box-shadow] duration-[140ms] focus-within:border-foreground/30 focus-within:bg-background focus-within:ring-[3px] focus-within:ring-foreground/[0.06] dark:bg-background/60">
            <div className="flex items-center justify-between px-3.5 pt-2 pb-0.5">
              <label
                htmlFor="nb-soul"
                className="text-[11.5px] font-medium text-muted-foreground/85 select-none"
              >
                {pick(NEW_BOT_COPY.soulLabel)}
              </label>
              {form.soul.length >= 240 && (
                <span className="text-[11px] text-muted-foreground tabular-nums">
                  {form.soul.length} / 2000
                </span>
              )}
            </div>
            <textarea
              id="nb-soul"
              rows={3}
              value={form.soul}
              placeholder={pick(NEW_BOT_COPY.soulPlaceholder)}
              onChange={(event) => {
                setForm((prev) => ({ ...prev, soul: event.target.value }));
              }}
              className="block max-h-[136px] min-h-[84px] w-full resize-none border-0 bg-transparent px-3.5 pt-0.5 pb-2.5 text-[13px] leading-[1.6] text-foreground outline-none placeholder:text-muted-foreground/70"
            />
          </div>

          {/* Zone 4: Self-Explanatory Property Grid */}
          <NewBotPropertyGrid
            engine={form.engine}
            model={effectiveModel}
            effort={form.effort}
            fast={form.fast}
            perm={form.perm}
            folderId={form.folderId}
            folders={folders}
            projectIds={form.projects}
            connectorIds={form.connectorIds}
            orderedHarnessIds={orderedHarnessIds}
            harnessCatalog={harnessCatalog}
            projects={projects}
            connectors={connectors}
            openPopover={openPopover}
            onPopoverOpenChange={handlePopoverOpenChange}
            onSelectEngineModel={handleSelectEngineModel}
            onToggleFast={(nextFast) => {
              setForm((prev) => ({ ...prev, fast: nextFast }));
            }}
            onSelectEffort={(nextEffort) => {
              setForm((prev) => ({ ...prev, effort: nextEffort }));
            }}
            onSelectPerm={(nextPerm) => {
              setForm((prev) => ({ ...prev, perm: nextPerm }));
            }}
            onSelectFolder={(nextFolderId) => {
              setForm((prev) => ({ ...prev, folderId: nextFolderId }));
            }}
            onToggleProject={(projectId) => {
              setForm((prev) => ({
                ...prev,
                projects: prev.projects.includes(projectId)
                  ? prev.projects.filter((id) => id !== projectId)
                  : [...prev.projects, projectId],
              }));
            }}
            onToggleConnector={(connectorId) => {
              setForm((prev) => ({
                ...prev,
                connectorIds: prev.connectorIds.includes(connectorId)
                  ? prev.connectorIds.filter((id) => id !== connectorId)
                  : [...prev.connectorIds, connectorId],
              }));
            }}
          />
        </div>

        {/* Zone 5: Footer */}
        <footer className="flex h-[52px] shrink-0 items-center justify-between gap-3 border-t border-border/75 px-5">
          <div className="min-w-0 truncate text-xs text-muted-foreground">
            {activeOffer
              ? pick(formatOfferOrigin(activeOffer.proposerBotName))
              : ''}
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={close}
              className="h-8 rounded-[7px] px-3 text-[13px] font-medium text-muted-foreground transition-[background-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] pointer-hover:bg-accent pointer-hover:text-foreground"
            >
              {pick(NEW_BOT_COPY.cancel)}
            </button>
            <button
              type="button"
              data-testid="new-bot-submit-btn"
              disabled={isSubmitDisabled}
              onClick={() => {
                void handleSubmit();
              }}
              className="inline-flex h-8 items-center gap-2 rounded-[7px] bg-primary px-3.5 text-[13px] font-medium text-primary-foreground transition-[opacity,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.97] disabled:cursor-not-allowed disabled:opacity-45 pointer-hover:not-disabled:opacity-90"
            >
              <span>
                {submitting
                  ? pick(NEW_BOT_COPY.creating)
                  : pick(NEW_BOT_COPY.create)}
              </span>
              <span
                aria-hidden="true"
                className="text-[11px] font-medium opacity-60"
              >
                ⌘↵
              </span>
            </button>
          </div>
        </footer>
      </DialogContent>
    </Dialog>
  );
}
