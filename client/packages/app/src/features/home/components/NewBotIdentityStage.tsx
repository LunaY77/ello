import { AlertCircle, Pencil, Shuffle, Upload } from 'lucide-react';
import { useRef, type RefObject } from 'react';
import { toast } from 'sonner';

import { NEW_BOT_COPY } from './new-bot-copy';

import {
  AVATAR_ACCEPT_ATTR,
  BOT_AVATAR_PRESETS,
  isAllowedAvatarMime,
  MAX_AVATAR_BYTES,
  normalizeBotAvatarPresetKey,
  resolveBotAvatarWithFallback,
  sanitizeAvatarRef,
} from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface NewBotIdentityStageProps {
  avatar: string | undefined;
  name: string;
  role: string;
  nameError: string | null;
  nameInputRef: RefObject<HTMLInputElement | null>;
  avatarOpen: boolean;
  onAvatarOpenChange: (open: boolean) => void;
  onAvatarChange: (avatar: string) => void;
  onNameChange: (name: string) => void;
  onRoleChange: (role: string) => void;
}

/**
 * `NewBotDialog v2.1` Zone 2 身份区：
 * - 左侧 `56×56px` C04 头像 + 右下 `22×22px` 编辑角标，点击弹出 `224px` 3×3 (`56×56px` 方格 + `42×42px` 预览) + 随机 + 上传；
 * - 右侧全宽无框叠排：`18px/26px` 唯一名称输入（无 `@`、无 `handle`）+ `13px/20px` 一句话职责输入。
 */
export function NewBotIdentityStage({
  avatar,
  name,
  role,
  nameError,
  nameInputRef,
  avatarOpen,
  onAvatarOpenChange,
  onAvatarChange,
  onNameChange,
  onRoleChange,
}: NewBotIdentityStageProps) {
  const { pick } = useI18n();
  const fileRef = useRef<HTMLInputElement>(null);
  const activeKey = normalizeBotAvatarPresetKey(avatar);
  const resolvedSrc = resolveBotAvatarWithFallback(avatar, name || 'new-bot');

  const handleShuffle = () => {
    const candidates = BOT_AVATAR_PRESETS.filter((p) => p.key !== activeKey);
    const chosen =
      candidates[Math.floor(Math.random() * candidates.length)] ??
      BOT_AVATAR_PRESETS[0];
    if (chosen) {
      onAvatarChange(chosen.key);
    }
  };

  const handleFileChange = (file: File | undefined) => {
    if (!file) return;
    if (!isAllowedAvatarMime(file.type)) {
      toast.error(pick(NEW_BOT_COPY.avatarUnsupportedType));
      return;
    }
    if (file.size > MAX_AVATAR_BYTES) {
      toast.error(pick(NEW_BOT_COPY.avatarTooLarge));
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const safeUrl =
        typeof reader.result === 'string'
          ? sanitizeAvatarRef(reader.result)
          : null;
      if (safeUrl) {
        onAvatarChange(safeUrl);
        onAvatarOpenChange(false);
      } else {
        toast.error(pick(NEW_BOT_COPY.avatarUnsupportedType));
      }
    };
    reader.readAsDataURL(file);
  };

  return (
    <div className="flex items-center gap-3.5">
      <Popover open={avatarOpen} onOpenChange={onAvatarOpenChange}>
        <PopoverTrigger asChild>
          <button
            type="button"
            aria-label={pick(NEW_BOT_COPY.changeAvatar)}
            aria-expanded={avatarOpen}
            data-testid="new-bot-avatar-trigger"
            className="group relative size-14 shrink-0 cursor-pointer rounded-[14px] bg-muted p-0 transition-transform duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 active:scale-[0.96]"
          >
            <span className="relative block size-14 overflow-hidden rounded-[14px]">
              <img
                src={resolvedSrc}
                alt=""
                draggable={false}
                className="block size-full object-cover transition-[filter] duration-[140ms] pointer-hover:group-hover:brightness-90"
              />
              <span
                aria-hidden="true"
                className="pointer-events-none absolute inset-0 rounded-[inherit] ring-1 ring-foreground/10 ring-inset"
              />
            </span>
            <span
              aria-hidden="true"
              className={cn(
                'absolute -right-1 -bottom-1 grid size-[22px] place-items-center rounded-full border border-border bg-popover text-muted-foreground shadow-sm ring-2 ring-popover transition-colors duration-[120ms]',
                'pointer-hover:group-hover:border-foreground/25 pointer-hover:group-hover:text-foreground',
                avatarOpen && 'border-foreground/25 text-foreground',
              )}
            >
              <Pencil className="size-[11px]" />
            </span>
          </button>
        </PopoverTrigger>
        <PopoverContent
          align="start"
          sideOffset={6}
          data-testid="new-bot-avatar-popover"
          className="w-[224px] origin-(--radix-popover-content-transform-origin) rounded-[10px] border-border bg-popover p-3 shadow-lg data-[state=closed]:duration-110 data-[state=closed]:ease-[var(--ease-out)] data-[state=closed]:zoom-out-[0.96] data-[state=open]:duration-150 data-[state=open]:ease-[var(--ease-out)] data-[state=open]:zoom-in-[0.96]"
        >
          <div className="mb-2.5 flex items-center justify-between">
            <span className="text-[11.5px] font-medium text-muted-foreground">
              {pick(NEW_BOT_COPY.avatarPresets)}
            </span>
            <button
              type="button"
              onClick={handleShuffle}
              className="inline-flex items-center gap-1 rounded-[5px] px-1.5 py-0.5 text-[11.5px] font-medium text-muted-foreground transition-[background-color,color,transform] duration-[100ms] ease-[var(--ease-out)] outline-none focus-visible:ring-1 focus-visible:ring-ring active:scale-[0.96] pointer-hover:bg-accent pointer-hover:text-foreground"
            >
              <Shuffle aria-hidden="true" className="size-3" />
              <span>{pick(NEW_BOT_COPY.shuffle)}</span>
            </button>
          </div>

          <div
            role="group"
            aria-label={pick(NEW_BOT_COPY.avatarPresets)}
            className="grid grid-cols-3 justify-center gap-2.5"
          >
            {BOT_AVATAR_PRESETS.map((preset) => {
              const active = activeKey === preset.key;
              return (
                <button
                  key={preset.key}
                  type="button"
                  title={pick(preset.label)}
                  aria-label={pick(preset.label)}
                  aria-pressed={active}
                  onClick={() => {
                    onAvatarChange(preset.key);
                  }}
                  className={cn(
                    'grid size-14 place-items-center rounded-[12px] border bg-muted/55 p-0 transition-[background-color,border-color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.96] dark:bg-background/60 pointer-hover:bg-accent',
                    active
                      ? 'border-transparent ring-2 ring-foreground ring-offset-2 ring-offset-popover'
                      : 'border-border',
                  )}
                >
                  <img
                    src={preset.src}
                    alt=""
                    draggable={false}
                    className="size-[42px] rounded-[9px] object-cover ring-1 ring-foreground/10 ring-inset"
                  />
                </button>
              );
            })}
          </div>

          <div className="mt-3 border-t border-border/75 pt-2.5">
            <input
              ref={fileRef}
              type="file"
              accept={AVATAR_ACCEPT_ATTR}
              className="hidden"
              onChange={(event) => {
                handleFileChange(event.target.files?.[0]);
                event.target.value = '';
              }}
            />
            <button
              type="button"
              onClick={() => {
                fileRef.current?.click();
              }}
              className="inline-flex h-[29px] w-full items-center justify-center gap-1.5 rounded-[7px] border border-border bg-popover text-xs font-medium text-foreground transition-[background-color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.97] pointer-hover:bg-accent/70"
            >
              <Upload aria-hidden="true" className="size-[13px]" />
              <span>{pick(NEW_BOT_COPY.uploadAvatar)}</span>
            </button>
          </div>
        </PopoverContent>
      </Popover>

      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <input
          ref={nameInputRef}
          id="nb-name"
          type="text"
          value={name}
          maxLength={48}
          autoComplete="off"
          spellCheck={false}
          aria-label={pick(NEW_BOT_COPY.nameLabel)}
          placeholder={pick(NEW_BOT_COPY.namePlaceholder)}
          aria-invalid={Boolean(nameError)}
          aria-describedby={nameError ? 'nb-name-error' : undefined}
          onChange={(event) => {
            onNameChange(event.target.value);
          }}
          className={cn(
            'w-full min-w-0 border-0 bg-transparent px-0 py-0.5 text-[18px] leading-[26px] font-semibold tracking-[-0.02em] text-foreground outline-none placeholder:font-medium placeholder:text-muted-foreground/75',
            nameError
              ? 'rounded-none border-b-[1.5px] border-destructive'
              : 'rounded-[5px]',
          )}
        />
        <input
          id="nb-role"
          type="text"
          value={role}
          maxLength={120}
          autoComplete="off"
          aria-label={pick(NEW_BOT_COPY.roleLabel)}
          placeholder={pick(NEW_BOT_COPY.rolePlaceholder)}
          onChange={(event) => {
            onRoleChange(event.target.value);
          }}
          className="w-full min-w-0 border-0 bg-transparent px-0 py-px text-[13px] leading-5 font-normal text-foreground/85 outline-none placeholder:text-muted-foreground/70"
        />
        {nameError && (
          <div
            id="nb-name-error"
            role="alert"
            className="mt-0.5 flex items-center gap-1.5 text-xs leading-4 text-destructive"
          >
            <AlertCircle aria-hidden="true" className="size-3 shrink-0" />
            <span>{nameError}</span>
          </div>
        )}
      </div>
    </div>
  );
}
