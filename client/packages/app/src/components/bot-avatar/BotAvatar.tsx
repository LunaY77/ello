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

import { resolveBotAvatarSrc } from './avatar-presets';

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

function extractInitial(name?: string | null): string | null {
  if (!name) return null;
  const trimmed = name.replace(/^@+/, '').trim();
  if (!trimmed) return null;
  const first = Array.from(trimmed)[0];
  return first ? first.toUpperCase() : null;
}

export function BotAvatar({
  icon,
  avatar,
  name,
  size = 'sm',
  status = 'none',
  dnd = false,
  className,
}: {
  icon?: string;
  /** 兼容旧调用方字段；新体系全站采用 95% 中性单色降级，不再渲染彩底。 */
  color?: string;
  avatar?: string | null;
  /** 无图降级时优先取首字母显示；未提供时回退为线性 Lucide 图标。 */
  name?: string | null;
  size?: BotAvatarSize;
  /** 可选状态角标：md/lg 施加严格同心 2px 径向镂空，xs/sm 禁叠加改为同行 sibling。 */
  status?: AvatarBadgeStatus;
  dnd?: boolean;
  className?: string;
}) {
  const imageSrc = resolveBotAvatarSrc(avatar);
  const initial = extractInitial(name);

  const avatarNode = imageSrc ? (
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
  ) : (
    <span
      data-slot="bot-avatar"
      data-size={size}
      data-fallback={initial ? 'initial' : 'icon'}
      className={cn(
        'inline-grid shrink-0 place-items-center border border-border bg-secondary font-medium text-foreground/75 select-none',
        SIZE_STYLES[size],
        className,
      )}
    >
      {initial ? (
        <span aria-hidden="true" className="leading-none">
          {initial}
        </span>
      ) : (
        <BotIconGlyph name={icon} />
      )}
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
