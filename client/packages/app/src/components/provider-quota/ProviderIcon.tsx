import { Box, Clock } from 'lucide-react';

import {
  AntigravityBrandIcon,
  ClaudeBrandIcon,
  CodexBrandIcon,
} from '@/components/bot-avatar/HarnessIcon';
import { cn } from '@/utils/cn';

export interface ProviderIconProps {
  /** 通用供应商图标键（如 `claude`、`codex`、`openai`、`antigravity`、`kimi`、`ollama` 或任意自定义键）。 */
  iconKey: string;
  size?: number;
  /** 为 `true` 时使用 `currentColor` 单色轮廓（用于侧栏左下角低噪展示）。 */
  monochrome?: boolean;
  className?: string;
}

/**
 * 通用供应商图标分发原语：按 `iconKey` 渲染对应单色或品牌矢量图标，未知供应商统一回退 `<Box />`。
 */
export function ProviderIcon({
  iconKey,
  size = 14,
  monochrome = false,
  className,
}: ProviderIconProps) {
  const key = iconKey.trim().toLowerCase();

  switch (key) {
    case 'claude':
      return (
        <ClaudeBrandIcon
          size={size}
          monochrome={monochrome}
          data-provider-icon="claude"
          className={className}
        />
      );
    case 'codex':
    case 'openai':
      return (
        <CodexBrandIcon
          size={size}
          data-provider-icon={key}
          className={className}
        />
      );
    case 'antigravity':
    case 'agy':
      return (
        <AntigravityBrandIcon
          size={size}
          monochrome={monochrome}
          data-provider-icon="antigravity"
          className={className}
        />
      );
    case 'kimi':
    case 'moonshot':
      return (
        <Clock
          aria-hidden="true"
          data-provider-icon={key}
          style={{ width: size, height: size }}
          className={cn('shrink-0', className)}
        />
      );
    default:
      return (
        <Box
          aria-hidden="true"
          data-provider-icon={key || 'custom'}
          style={{ width: size, height: size }}
          className={cn('shrink-0', className)}
        />
      );
  }
}
