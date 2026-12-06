import { RotateCcw, Upload } from 'lucide-react';
import { useRef } from 'react';
import { toast } from 'sonner';

import {
  BOT_AVATAR_PRESETS,
  normalizeBotAvatarPresetKey,
} from './avatar-presets';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { BotColorToken, BotIconName } from '@/lib/api';
import { cn } from '@/utils/cn';

const MAX_AVATAR_BYTES = 2 * 1024 * 1024;

export interface BotAvatarPickerProps {
  avatar?: string | null;
  icon?: BotIconName;
  color?: BotColorToken;
  onChange: (patch: {
    avatar?: string;
    icon?: BotIconName;
    color?: BotColorToken;
  }) => void;
}

/**
 * 3×3 规整静音头像选择器：
 * - 9 枚既有 Orca 团队默认头像（44×44px 按钮内嵌 32px 裸图预览）；
 * - 纯中性单色选中圈；
 * - 底部保留「上传本地图片」次级按钮与「恢复默认」轻操作。
 */
export function BotAvatarPicker({ avatar, onChange }: BotAvatarPickerProps) {
  const { t, pick } = useI18n();
  const fileRef = useRef<HTMLInputElement>(null);
  const activeKey = normalizeBotAvatarPresetKey(avatar);

  const handleFileChange = (file: File | undefined) => {
    if (!file) return;
    if (file.size > MAX_AVATAR_BYTES) {
      toast.error(t('bot.avatarTooLarge'));
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        onChange({ avatar: reader.result });
      }
    };
    reader.readAsDataURL(file);
  };

  return (
    <div data-slot="bot-avatar-picker" className="flex flex-col gap-3">
      <div className="flex flex-col gap-2">
        <span className="text-2xs font-medium text-muted-foreground">
          {t('bot.avatarPresets')}
        </span>

        <div
          role="group"
          aria-label={t('bot.avatarPresets')}
          className="grid w-fit grid-cols-3 gap-2"
        >
          {BOT_AVATAR_PRESETS.map((preset) => {
            const active = activeKey === preset.key;
            return (
              <button
                key={preset.key}
                type="button"
                aria-label={pick(preset.label)}
                aria-pressed={active}
                onClick={() => {
                  onChange({ avatar: preset.key });
                }}
                className={cn(
                  'inline-flex size-11 items-center justify-center rounded-[10px] border bg-popover transition-[transform,background-color,border-color] duration-[120ms] ease-[var(--ease-out)] outline-none hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring active:scale-[0.97]',
                  active
                    ? 'border-transparent ring-2 ring-foreground ring-offset-2 ring-offset-popover'
                    : 'border-border',
                )}
              >
                <span className="relative inline-grid size-8 shrink-0 place-items-center overflow-hidden rounded-[8px] bg-muted">
                  <img
                    src={preset.src}
                    alt=""
                    draggable={false}
                    className="size-full object-cover"
                  />
                  <span
                    aria-hidden="true"
                    className="pointer-events-none absolute inset-0 rounded-[inherit] ring-1 ring-foreground/[0.08] ring-inset dark:ring-foreground/[0.10]"
                  />
                </span>
              </button>
            );
          })}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 border-t border-border pt-2.5">
        <input
          ref={fileRef}
          type="file"
          accept="image/*"
          className="hidden"
          onChange={(event) => {
            handleFileChange(event.target.files?.[0]);
            event.target.value = '';
          }}
        />
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            fileRef.current?.click();
          }}
        >
          <Upload aria-hidden="true" className="size-3.5" />
          {t('bot.uploadAvatar')}
        </Button>

        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={!avatar}
          onClick={() => {
            onChange({ avatar: '' });
          }}
        >
          <RotateCcw aria-hidden="true" className="size-3.5" />
          {pick({ zh: '恢复默认', en: 'Reset default' })}
        </Button>
      </div>
    </div>
  );
}
