import { BellOff, Check, ChevronsUpDown, Folder, Trash2 } from 'lucide-react';
import { useEffect, useId, useRef, useState } from 'react';

import {
  AVATAR_ACCEPT_ATTR,
  sanitizeBotAvatarRef,
} from '../model/bot-config-mappers';

import {
  formatPureBotName,
  isImeComposingKeyEvent,
} from './bot-config-helpers';
import type {
  BotConfigFolderOption,
  BotConfigNotifyPrefs,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigTransferOption,
} from './bot-config-types';

import {
  BOT_AVATAR_PRESETS,
  BotAvatar,
  normalizeBotAvatarPresetKey,
} from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import { cn } from '@/utils/cn';

const QUICK_AVATAR_PRESETS = BOT_AVATAR_PRESETS.slice(0, 4);

const POPOVER_SURFACE_CLASS =
  'bg-popover dark:bg-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))] ring-1 ring-foreground/[0.09] dark:ring-foreground/[0.11] shadow-[var(--shadow-lg)]';

export interface BotConfigGeneralSectionProps {
  readonly profile: BotConfigProfile;
  readonly folders: readonly BotConfigFolderOption[];
  readonly transferTargets?: readonly BotConfigTransferOption[];
  readonly initialDeleteConfirmOpen?: boolean;
  readonly savedVisible?: boolean;
  /** 嵌入单栏纵向配置页时去掉内层独立滚动容器，并以 `<h2>` 保持全页单一 `<h1>` 层次。 */
  readonly embedded?: boolean;
  /** 嵌入单栏配置页时隐藏内置危险区，改由外层渲染在整页最底部。 */
  readonly hideDangerZone?: boolean;
  readonly sectionId?: string;
  readonly onUpdateProfile: (patch: BotConfigProfilePatch) => void;
  readonly onUploadAvatar?: (file?: File) => void;
  readonly onDeleteBot?: (transferTargetId: string) => void | Promise<void>;
}

export interface BotConfigDangerZoneProps {
  readonly profile: BotConfigProfile;
  readonly transferTargets?: readonly BotConfigTransferOption[];
  readonly initialDeleteConfirmOpen?: boolean;
  readonly onDeleteBot?: (transferTargetId: string) => void | Promise<void>;
  readonly className?: string;
}

/**
 * 底部危险区：原位内联二次确认删除 Bot（展开默认聚焦「取消」防误删）。
 */
export function BotConfigDangerZone({
  profile,
  transferTargets,
  initialDeleteConfirmOpen = false,
  onDeleteBot,
  className,
}: BotConfigDangerZoneProps) {
  const { pick } = useChromeI18n();
  const uid = useId();
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(
    initialDeleteConfirmOpen,
  );
  const [transferTargetId, setTransferTargetId] = useState(
    transferTargets?.[0]?.id ?? 'developer',
  );
  const cancelDeleteRef = useRef<HTMLButtonElement>(null);
  const prevBotIdRef = useRef(profile.id);

  useEffect(() => {
    if (profile.id !== prevBotIdRef.current) {
      prevBotIdRef.current = profile.id;
      setDeleteConfirmOpen(initialDeleteConfirmOpen);
    }
  }, [initialDeleteConfirmOpen, profile.id]);

  useEffect(() => {
    if (deleteConfirmOpen && !initialDeleteConfirmOpen) {
      cancelDeleteRef.current?.focus();
    }
  }, [deleteConfirmOpen, initialDeleteConfirmOpen]);

  const pureName = formatPureBotName(profile.name, profile.id);
  const defaultTransferOptions: readonly BotConfigTransferOption[] =
    transferTargets && transferTargets.length > 0
      ? transferTargets
      : [
          {
            id: 'developer',
            label: {
              zh: '移交进行中任务至：developer',
              en: 'Transfer open items to: developer',
            },
          },
          {
            id: 'reviewer',
            label: {
              zh: '移交进行中任务至：reviewer',
              en: 'Transfer open items to: reviewer',
            },
          },
          {
            id: 'keep_readonly',
            label: {
              zh: '不移交，保留历史会话只读',
              en: 'Do not transfer, keep sessions read-only',
            },
          },
        ];

  const effectiveTransferTargetId = defaultTransferOptions.some(
    (opt) => opt.id === transferTargetId,
  )
    ? transferTargetId
    : (defaultTransferOptions[0]?.id ?? '');
  const transferSelectId = `${uid}-transfer`;

  return (
    <div
      data-testid="bot-config-danger-zone"
      className={cn('mt-3 pt-2', className)}
    >
      <div className="flex flex-col gap-2.5 py-4 @[840px]:flex-row @[840px]:items-start @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
        <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none @[840px]:pt-1.5">
          {pick({ zh: '删除 Bot', en: 'Delete Bot' })}
        </span>
        <div className="flex min-w-0 flex-1 flex-col items-start @[840px]:items-end">
          <button
            type="button"
            data-testid="open-delete-bot-btn"
            aria-expanded={deleteConfirmOpen}
            onClick={() => {
              setDeleteConfirmOpen((prev) => !prev);
            }}
            className="ello-press inline-flex h-[30px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-2.5 text-xs font-medium text-destructive transition-[background-color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-destructive/10"
          >
            <Trash2 aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '删除 Bot…', en: 'Delete Bot…' })}</span>
          </button>

          {deleteConfirmOpen ? (
            <div
              role="region"
              aria-label={pick({
                zh: '确认删除 Bot',
                en: 'Confirm delete Bot',
              })}
              data-testid="delete-bot-confirm-box"
              className="mt-3 flex w-full max-w-[460px] flex-col gap-3 rounded-[var(--radius-lg)] border border-destructive/40 bg-paper-inset px-4 py-3.5"
            >
              <div className="text-sm font-semibold text-destructive">
                {pick({
                  zh: `彻底删除 ${pureName}？`,
                  en: `Permanently delete ${pureName}?`,
                })}
              </div>
              <select
                id={transferSelectId}
                aria-label={pick({
                  zh: '未完成任务移交目标',
                  en: 'Open items transfer target',
                })}
                value={effectiveTransferTargetId}
                onChange={(event) => {
                  setTransferTargetId(event.target.value);
                }}
                className="h-8 w-full rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {defaultTransferOptions.map((opt) => (
                  <option key={opt.id} value={opt.id}>
                    {pick(opt.label)}
                  </option>
                ))}
              </select>
              <div className="flex items-center justify-end gap-2">
                <button
                  ref={cancelDeleteRef}
                  type="button"
                  data-testid="cancel-delete-bot-btn"
                  onClick={() => {
                    setDeleteConfirmOpen(false);
                  }}
                  className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                >
                  {pick({ zh: '取消', en: 'Cancel' })}
                </button>
                <button
                  type="button"
                  data-testid="confirm-delete-bot-btn"
                  onClick={() => {
                    void Promise.resolve(
                      onDeleteBot?.(effectiveTransferTargetId),
                    ).catch(() => undefined);
                    setDeleteConfirmOpen(false);
                  }}
                  className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[var(--radius-sm)] bg-destructive px-3 text-xs font-semibold text-destructive-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  {pick({ zh: '确认删除', en: 'Delete permanently' })}
                </button>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

/**
 * 1. `通用与身份`（General & Identity）单栏表单（`max-w-[680px]`）：
 * 100% 对齐 `BotView` 真实字段（`avatar_ref`、`name` 纯名去 `@`、`role`、`folder_id`、单 `paused` 态无 archive、
 * `notify_prefs.{ask,done,fail}` + `muted` 与底部原位内联二次确认删除，展开默认聚焦「取消」防误删）。
 */
export function BotConfigGeneralSection({
  profile,
  folders,
  transferTargets,
  initialDeleteConfirmOpen = false,
  savedVisible = false,
  embedded = false,
  hideDangerZone = false,
  sectionId,
  onUpdateProfile,
  onUploadAvatar,
  onDeleteBot,
}: BotConfigGeneralSectionProps) {
  const { pick } = useChromeI18n();
  const uid = useId();

  const [avatarPopOpen, setAvatarPopOpen] = useState(false);
  const [folderPopOpen, setFolderPopOpen] = useState(false);
  const [nameDraft, setNameDraft] = useState(() =>
    profile.name.replace(/^@+/, ''),
  );

  const sectionRef = useRef<HTMLDivElement>(null);
  const avatarAnchorRef = useRef<HTMLDivElement>(null);
  const avatarBtnRef = useRef<HTMLButtonElement>(null);
  const folderAnchorRef = useRef<HTMLDivElement>(null);
  const folderTriggerRef = useRef<HTMLButtonElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const lastCommittedNameRef = useRef(formatPureBotName(profile.name, ''));
  const prevBotIdRef = useRef(profile.id);

  // 仅当切换 Bot 或外部 profile.name 非本地编辑更新（如切换语言）时同步名称输入框草稿并重置弹层态
  useEffect(() => {
    const incomingPure = formatPureBotName(profile.name, '');
    if (profile.id !== prevBotIdRef.current) {
      prevBotIdRef.current = profile.id;
      lastCommittedNameRef.current = incomingPure;
      setNameDraft(profile.name.replace(/^@+/, ''));
      setAvatarPopOpen(false);
      setFolderPopOpen(false);
      return;
    }
    if (incomingPure !== lastCommittedNameRef.current) {
      lastCommittedNameRef.current = incomingPure;
      setNameDraft(profile.name.replace(/^@+/, ''));
    }
  }, [profile.id, profile.name]);

  useNativeBrowserOcclusion(avatarPopOpen || folderPopOpen);

  useEffect(() => {
    if (!avatarPopOpen && !folderPopOpen) return;
    const onPointerDown = (event: MouseEvent) => {
      if (!(event.target instanceof Node)) return;
      if (avatarPopOpen && !avatarAnchorRef.current?.contains(event.target)) {
        setAvatarPopOpen(false);
      }
      if (folderPopOpen && !folderAnchorRef.current?.contains(event.target)) {
        setFolderPopOpen(false);
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
    };
  }, [avatarPopOpen, folderPopOpen]);

  useGlobalKeydown(
    (event) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        if (avatarPopOpen) {
          setAvatarPopOpen(false);
          avatarBtnRef.current?.focus();
        }
        if (folderPopOpen) {
          setFolderPopOpen(false);
          folderTriggerRef.current?.focus();
        }
      }
    },
    {
      enabled: avatarPopOpen || folderPopOpen,
      target: 'document',
      scopeRef: sectionRef,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  const normalizedDraftName = formatPureBotName(nameDraft, '');
  const isNameEmpty = normalizedDraftName.length === 0;
  const pureName = formatPureBotName(profile.name, profile.id);
  const safeAvatarRef = sanitizeBotAvatarRef(profile.avatarRef);
  const normalizedAvatarKey = normalizeBotAvatarPresetKey(safeAvatarRef);
  const currentFolder =
    folders.find((f) => f.id === (profile.folderId ?? '')) ??
    folders[folders.length - 1];

  const commitNameDraft = () => {
    const normalized = formatPureBotName(nameDraft, '');
    if (normalized.length > 0) {
      setNameDraft(normalized);
      lastCommittedNameRef.current = normalized;
      if (normalized !== profile.name) {
        onUpdateProfile({ name: normalized });
      }
    } else {
      const fallback = formatPureBotName(profile.name, profile.id);
      setNameDraft(fallback);
      lastCommittedNameRef.current = fallback;
    }
  };

  const handleToggleNotify = (key: keyof BotConfigNotifyPrefs) => {
    onUpdateProfile({
      muted: false,
      notifyPrefs: {
        ...profile.notifyPrefs,
        [key]: !profile.notifyPrefs[key],
      },
    });
  };

  const nameInputId = `${uid}-name`;
  const roleInputId = `${uid}-role`;

  return (
    <div
      ref={sectionRef}
      id={sectionId}
      data-testid="bot-config-section-general"
      className={
        embedded
          ? 'scroll-mt-14 border-b border-border-subtle pb-8'
          : 'min-h-0 flex-1 overflow-y-auto px-5 pt-5 pb-10 @[840px]:px-9 @[840px]:pt-8 @[840px]:pb-14'
      }
    >
      <div className={embedded ? 'w-full' : 'mx-auto w-full max-w-[680px]'}>
        <div
          className={cn(
            'flex items-center justify-between gap-3 border-b border-border-subtle',
            embedded ? 'pb-3' : 'pb-[18px]',
          )}
        >
          {embedded ? (
            <h2 className="text-base font-semibold tracking-[-0.015em] text-foreground">
              {pick({ zh: '身份与通用', en: 'Identity & General' })}
            </h2>
          ) : (
            <h1 className="text-lg font-semibold tracking-[-0.02em] text-foreground">
              {pick({ zh: '通用与身份', en: 'General & Identity' })}
            </h1>
          )}
          {embedded ? null : (
            <span
              aria-live="polite"
              className={cn(
                'inline-flex items-center gap-1.5 text-2xs font-medium text-success transition-[opacity] duration-[160ms] ease-[var(--ease-out)]',
                savedVisible ? 'opacity-100' : 'opacity-0',
              )}
            >
              <Check aria-hidden="true" className="size-3.5 stroke-[2.2]" />
              <span>{pick({ zh: '已保存', en: 'Saved' })}</span>
            </span>
          )}
        </div>

        {/* 头像 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '头像', en: 'Avatar' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              ref={avatarAnchorRef}
              className="relative flex w-full max-w-[460px] flex-wrap items-center justify-between gap-3"
            >
              <div className="flex items-center gap-3.5">
                <BotAvatar
                  botId={profile.id}
                  avatar={safeAvatarRef}
                  name={pureName}
                  size="lg"
                  className="size-[52px] rounded-[var(--radius-xl)]"
                />
                <div
                  role="group"
                  aria-label={pick({
                    zh: '快捷头像预设',
                    en: 'Quick avatar presets',
                  })}
                  className="flex items-center gap-1.5"
                >
                  {QUICK_AVATAR_PRESETS.map((preset) => {
                    const selected = normalizedAvatarKey === preset.key;
                    return (
                      <button
                        key={preset.key}
                        type="button"
                        aria-label={pick(preset.label)}
                        aria-pressed={selected}
                        data-testid={`avatar-quick-${preset.id}`}
                        onClick={() => {
                          onUpdateProfile({ avatarRef: preset.key });
                        }}
                        className={cn(
                          'ello-press grid size-[34px] cursor-pointer place-items-center rounded-[var(--radius-md)] border-[1.5px] transition-[border-color,background-color] duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          selected
                            ? 'border-foreground bg-paper-inset'
                            : 'border-transparent pointer-hover:hover:bg-foreground/[0.05]',
                        )}
                      >
                        <BotAvatar
                          botId={preset.id}
                          avatar={preset.key}
                          name={pick(preset.label)}
                          size="sm"
                          className="size-7 rounded-[var(--radius-md)]"
                        />
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="flex items-center gap-1.5">
                <button
                  ref={avatarBtnRef}
                  type="button"
                  data-testid="avatar-all-presets-btn"
                  aria-expanded={avatarPopOpen}
                  onClick={() => {
                    setAvatarPopOpen((prev) => !prev);
                  }}
                  className="ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground transition-[background-color,border-color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                >
                  {pick({ zh: '全部预设', en: 'Presets' })}
                </button>
                <button
                  type="button"
                  data-testid="avatar-upload-btn"
                  onClick={() => {
                    fileInputRef.current?.click();
                  }}
                  className="ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground transition-[background-color,border-color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                >
                  {pick({ zh: '上传图片', en: 'Upload' })}
                </button>
                <input
                  ref={fileInputRef}
                  data-testid="avatar-file-input"
                  type="file"
                  accept={AVATAR_ACCEPT_ATTR}
                  aria-hidden="true"
                  tabIndex={-1}
                  className="hidden"
                  onChange={(event) => {
                    const file = event.target.files?.[0];
                    if (file) {
                      onUploadAvatar?.(file);
                    }
                    event.target.value = '';
                  }}
                />
              </div>

              {avatarPopOpen ? (
                <div
                  role="dialog"
                  aria-label={pick({
                    zh: '选择预设头像',
                    en: 'Choose preset avatar',
                  })}
                  data-testid="avatar-presets-popover"
                  data-placement="bottom"
                  className={cn(
                    'ello-enter-popover absolute top-[calc(100%+8px)] right-0 z-50 flex w-[244px] flex-col gap-2.5 rounded-[var(--radius-xl)] p-3',
                    POPOVER_SURFACE_CLASS,
                  )}
                >
                  <div className="grid grid-cols-3 gap-2">
                    {BOT_AVATAR_PRESETS.map((preset) => {
                      const selected = normalizedAvatarKey === preset.key;
                      return (
                        <button
                          key={preset.key}
                          type="button"
                          aria-label={pick(preset.label)}
                          aria-pressed={selected}
                          onClick={() => {
                            onUpdateProfile({ avatarRef: preset.key });
                            setAvatarPopOpen(false);
                          }}
                          className={cn(
                            'ello-press grid h-[52px] w-full cursor-pointer place-items-center rounded-[var(--radius-lg)] border-[1.5px] transition-[border-color,background-color] duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                            selected
                              ? 'border-foreground bg-paper-inset'
                              : 'border-transparent pointer-hover:hover:bg-foreground/[0.05]',
                          )}
                        >
                          <BotAvatar
                            botId={preset.id}
                            avatar={preset.key}
                            name={pick(preset.label)}
                            size="md"
                            className="size-9 rounded-[var(--radius-lg)]"
                          />
                        </button>
                      );
                    })}
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => {
                        setAvatarPopOpen(false);
                        fileInputRef.current?.click();
                      }}
                      className="ello-press inline-flex h-7 flex-1 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground pointer-hover:hover:bg-foreground/[0.05]"
                    >
                      {pick({ zh: '上传图片', en: 'Upload' })}
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        onUpdateProfile({ avatarRef: 'preset:turtle' });
                        setAvatarPopOpen(false);
                      }}
                      className="ello-press inline-flex h-7 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground pointer-hover:hover:bg-foreground/[0.05]"
                    >
                      {pick({ zh: '恢复默认', en: 'Reset' })}
                    </button>
                  </div>
                </div>
              ) : null}
            </div>
          </div>
        </div>

        {/* 名称（纯名无 @） */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <label
            htmlFor={nameInputId}
            className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none"
          >
            {pick({ zh: '名称', en: 'Name' })}
          </label>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <input
              id={nameInputId}
              type="text"
              data-testid="general-name-input"
              value={nameDraft}
              aria-invalid={isNameEmpty || undefined}
              placeholder={pureName}
              onChange={(event) => {
                const raw = event.target.value;
                setNameDraft(raw);
                const normalized = formatPureBotName(raw, '');
                if (
                  normalized.length > 0 &&
                  normalized !== lastCommittedNameRef.current
                ) {
                  lastCommittedNameRef.current = normalized;
                  onUpdateProfile({ name: normalized });
                }
              }}
              onBlur={commitNameDraft}
              onKeyDown={(event) => {
                if (isImeComposingKeyEvent(event)) return;
                if (event.key === 'Enter' && !event.repeat) {
                  event.preventDefault();
                  commitNameDraft();
                }
              }}
              autoComplete="off"
              spellCheck={false}
              className={cn(
                'h-9 w-full max-w-[460px] rounded-[var(--radius-md)] border bg-paper px-3 text-sm text-foreground transition-[border-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none placeholder:text-muted-foreground focus:shadow-[0_0_0_2px_color-mix(in_srgb,var(--ring)_14%,transparent)]',
                isNameEmpty
                  ? 'border-destructive focus:border-destructive'
                  : 'border-border focus:border-ring',
              )}
            />
          </div>
        </div>

        {/* 职责描述 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <label
            htmlFor={roleInputId}
            className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none"
          >
            {pick({ zh: '职责描述', en: 'Role' })}
          </label>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <input
              id={roleInputId}
              type="text"
              data-testid="general-role-input"
              value={profile.role}
              onChange={(event) => {
                onUpdateProfile({ role: event.target.value });
              }}
              className="h-9 w-full max-w-[460px] rounded-[var(--radius-md)] border border-border bg-paper px-3 text-sm text-foreground transition-[border-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus:border-ring focus:shadow-[0_0_0_2px_color-mix(in_srgb,var(--ring)_14%,transparent)]"
            />
          </div>
        </div>

        {/* 所属分组 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '所属分组', en: 'Folder' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              ref={folderAnchorRef}
              className="relative w-full max-w-[460px]"
            >
              <button
                ref={folderTriggerRef}
                type="button"
                data-testid="general-folder-trigger"
                aria-haspopup="listbox"
                aria-expanded={folderPopOpen}
                onClick={() => {
                  setFolderPopOpen((prev) => !prev);
                }}
                className={cn(
                  'ello-press-subtle flex h-9 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border bg-paper pr-[11px] pl-[9px] text-left transition-[border-color,background-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  folderPopOpen
                    ? 'border-ring shadow-[0_0_0_2px_color-mix(in_srgb,var(--ring)_14%,transparent)]'
                    : 'border-border pointer-hover:hover:border-input pointer-hover:hover:bg-[color-mix(in_srgb,var(--foreground)_1.5%,var(--paper))]',
                )}
              >
                <span className="inline-grid size-5 shrink-0 place-items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset text-foreground">
                  <Folder aria-hidden="true" className="size-3" />
                </span>
                <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
                  {currentFolder
                    ? pick(currentFolder.name)
                    : pick({ zh: '未分组', en: 'Ungrouped' })}
                </span>
                <ChevronsUpDown
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
              </button>

              {folderPopOpen ? (
                <div
                  role="listbox"
                  aria-label={pick({ zh: '所属分组', en: 'Folder' })}
                  data-testid="general-folder-popover"
                  data-placement="bottom"
                  className={cn(
                    'ello-enter-popover absolute top-[calc(100%+6px)] right-0 z-50 flex w-[260px] max-w-full flex-col gap-0.5 rounded-[var(--radius-lg)] p-1.5',
                    POPOVER_SURFACE_CLASS,
                  )}
                >
                  {folders.map((folder) => {
                    const selected = (profile.folderId ?? '') === folder.id;
                    return (
                      <button
                        key={folder.id || 'ungrouped'}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        onClick={() => {
                          onUpdateProfile({
                            folderId: folder.id === '' ? null : folder.id,
                          });
                          setFolderPopOpen(false);
                        }}
                        className={cn(
                          'flex h-8 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 text-left text-xs text-foreground transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          selected
                            ? 'bg-paper-inset font-semibold'
                            : 'pointer-hover:hover:bg-foreground/[0.05]',
                        )}
                      >
                        <Folder
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="min-w-0 flex-1 truncate">
                          {pick(folder.name)}
                        </span>
                        {selected ? (
                          <Check
                            aria-hidden="true"
                            className="size-3.5 shrink-0 stroke-[2.4] text-foreground"
                          />
                        ) : null}
                      </button>
                    );
                  })}
                </div>
              ) : null}
            </div>
          </div>
        </div>

        {/* 暂停运行（单 paused 态，无 archive） */}
        <div className="flex items-center justify-between gap-6 border-b border-border-subtle py-4 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '暂停运行', en: 'Pause Bot' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center justify-end">
            <button
              type="button"
              role="switch"
              data-testid="general-paused-switch"
              aria-checked={profile.paused}
              aria-label={pick({ zh: '暂停运行', en: 'Pause Bot' })}
              onClick={() => {
                onUpdateProfile({ paused: !profile.paused });
              }}
              className={cn(
                'relative h-5 w-9 shrink-0 cursor-pointer rounded-full transition-[background-color] duration-[160ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                profile.paused
                  ? 'bg-foreground'
                  : 'bg-[color-mix(in_srgb,var(--foreground)_16%,var(--paper))]',
              )}
            >
              <span
                className={cn(
                  'pointer-events-none absolute top-0.5 left-0.5 block size-4 rounded-full bg-paper shadow-[var(--shadow-sm)] transition-[transform] duration-[160ms] ease-[var(--ease-out)]',
                  profile.paused && 'translate-x-4',
                )}
              />
            </button>
          </div>
        </div>

        {/* 通知提醒（BotNotifyPrefs + muted） */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '通知提醒', en: 'Notifications' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div className="flex flex-wrap items-center gap-1.5 @[840px]:justify-end">
              {(
                [
                  {
                    key: 'ask',
                    label: { zh: '需要决策', en: 'Needs decision' },
                  },
                  {
                    key: 'done',
                    label: { zh: '任务完成', en: 'Task done' },
                  },
                  {
                    key: 'fail',
                    label: { zh: '运行失败', en: 'Run failed' },
                  },
                ] as const
              ).map((item) => {
                const active = !profile.muted && profile.notifyPrefs[item.key];
                return (
                  <button
                    key={item.key}
                    type="button"
                    aria-pressed={active}
                    data-testid={`notify-pref-${item.key}`}
                    onClick={() => {
                      handleToggleNotify(item.key);
                    }}
                    className={cn(
                      'ello-press inline-flex h-[30px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] border px-[11px] text-xs whitespace-nowrap transition-[background-color,border-color,color,opacity] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      active
                        ? 'border-[color-mix(in_srgb,var(--foreground)_22%,var(--border))] bg-paper-inset font-medium text-foreground'
                        : 'border-border bg-paper font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground',
                      profile.muted && 'opacity-65',
                    )}
                  >
                    <Check
                      aria-hidden="true"
                      className={cn(
                        'size-3 stroke-[2.2]',
                        active ? 'opacity-100' : 'opacity-40',
                      )}
                    />
                    <span>{pick(item.label)}</span>
                  </button>
                );
              })}

              <button
                type="button"
                aria-pressed={profile.muted}
                data-testid="notify-pref-muted"
                onClick={() => {
                  onUpdateProfile({ muted: !profile.muted });
                }}
                className={cn(
                  'ello-press inline-flex h-[30px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] border px-[11px] text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  profile.muted
                    ? 'border-[color-mix(in_srgb,var(--foreground)_22%,var(--border))] bg-paper-inset text-foreground'
                    : 'border-border bg-paper text-muted-foreground pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground',
                )}
              >
                <BellOff aria-hidden="true" className="size-3.5" />
                <span>{pick({ zh: '静音', en: 'Mute' })}</span>
              </button>
            </div>
          </div>
        </div>

        {/* 独立渲染时保留底部危险区；嵌入单栏配置页时由外层置于整页最底部 */}
        {!hideDangerZone ? (
          <BotConfigDangerZone
            profile={profile}
            transferTargets={transferTargets}
            initialDeleteConfirmOpen={initialDeleteConfirmOpen}
            onDeleteBot={onDeleteBot}
          />
        ) : null}
      </div>
    </div>
  );
}
