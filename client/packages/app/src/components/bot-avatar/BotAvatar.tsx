import {
  Box,
  Code2,
  Cpu,
  Newspaper,
  ShieldCheck,
  Sparkles,
  Telescope,
  Terminal,
} from 'lucide-react';

import { resolveBotAvatarWithFallback } from './avatar-presets';

import {
  AvatarStatusOverlay,
  type AvatarBadgeStatus,
} from '@/components/status';
import { isBotIconName, type BotIconName } from '@/lib/api';
import { cn } from '@/utils/cn';

const SIZE_STYLES = {
  '2xs': 'size-4 rounded-[4px] text-[9px] [&>svg]:size-2.5',
  xs: 'size-[18px] rounded-[5px] text-[10px] [&>svg]:size-[11px]',
  sm: 'size-[22px] rounded-[6px] text-[11px] [&>svg]:size-[13px]',
  md: 'size-8 rounded-[8px] text-xs [&>svg]:size-3.5',
  lg: 'size-12 rounded-[10px] text-base [&>svg]:size-5',
} as const;

export type BotAvatarSize = keyof typeof SIZE_STYLES;

export function BotIconGlyph({
  name,
  className,
}: {
  name?: string;
  className?: string;
}) {
  const safe: BotIconName = name && isBotIconName(name) ? name : 'spark';
  switch (safe) {
    case 'code':
      return <Code2 aria-hidden="true" className={className} />;
    case 'news':
      return <Newspaper aria-hidden="true" className={className} />;
    case 'telescope':
      return <Telescope aria-hidden="true" className={className} />;
    case 'shield':
      return <ShieldCheck aria-hidden="true" className={className} />;
    case 'spark':
      return <Sparkles aria-hidden="true" className={className} />;
    case 'cube':
      return <Box aria-hidden="true" className={className} />;
  }
}

export function BotAvatar({
  botId,
  avatar,
  name,
  size = 'sm',
  status = 'none',
  dnd = false,
  className,
}: {
  botId?: string | null;
  icon?: string;
  /** 兼容旧调用方字段；新体系全站统一落到 C04 插画头像。 */
  color?: string;
  avatar?: string | null;
  /** 未显式配置头像且无 `botId` 时，作为 C04 插画确定性哈希种子。 */
  name?: string | null;
  size?: BotAvatarSize;
  /** 可选状态角标：md/lg 施加严格同心 2px 径向镂空，xs/sm 禁叠加改为同行 sibling。 */
  status?: AvatarBadgeStatus;
  dnd?: boolean;
  className?: string;
}) {
  const imageSrc = resolveBotAvatarWithFallback(avatar, botId || name);

  const avatarNode = (
    <span
      data-slot="bot-avatar"
      data-size={size}
      className={cn(
        'relative inline-grid shrink-0 place-items-center overflow-hidden bg-muted',
        SIZE_STYLES[size],
        className,
      )}
    >
      <img
        src={imageSrc}
        alt=""
        draggable={false}
        className="size-full object-cover"
      />
      <span
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 rounded-[inherit] ring-1 ring-foreground/[0.08] ring-inset dark:ring-foreground/[0.10]"
      />
    </span>
  );

  if (status === 'none' || size === '2xs') {
    return avatarNode;
  }

  return (
    <AvatarStatusOverlay size={size} status={status} dnd={dnd}>
      {avatarNode}
    </AvatarStatusOverlay>
  );
}

export function HarnessIcon({
  engine,
  className,
}: {
  engine: string;
  className?: string;
}) {
  switch (engine) {
    case 'claude':
      return (
        <Sparkles aria-hidden="true" className={cn('size-3.5', className)} />
      );
    case 'agy':
      return <Cpu aria-hidden="true" className={cn('size-3.5', className)} />;
    case 'codex':
      return (
        <Terminal aria-hidden="true" className={cn('size-3.5', className)} />
      );
    default:
      return <Box aria-hidden="true" className={cn('size-3.5', className)} />;
  }
}
