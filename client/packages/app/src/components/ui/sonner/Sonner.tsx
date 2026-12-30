'use client';

import {
  CircleCheckIcon,
  InfoIcon,
  Loader2Icon,
  OctagonXIcon,
  TriangleAlertIcon,
} from 'lucide-react';
import { Toaster as Sonner, type ToasterProps } from 'sonner';

import { useResolvedTheme } from '@/components/theme';
import { useSidebarPrefs } from '@/store/prefs';

/** 根据侧栏收起态计算左上主列安全偏移，物理避让右侧原生 `WebContentsView`。 */
export function resolveToasterSafeOffset(collapsed: boolean): {
  top: number;
  left: number;
} {
  return {
    top: 48,
    left: collapsed ? 72 : 272,
  };
}

/**
 * 全局反馈 Toast 容器：
 * - 默认锚定于左主列顶部安全区（`top-left` + `top: 48px`、`left: 72px / 272px` 跟随侧栏展收），
 *   层级锁定 `var(--z-toast)`，与双栏/四栏右侧原生 `WebContentsView` 物理零交叠。
 */
const Toaster = ({ offset, style, ...props }: ToasterProps) => {
  // 主题与侧栏状态均来自本地偏好 store（不引入 next-themes）。
  const theme = useResolvedTheme();
  const sidebarPrefs = useSidebarPrefs();
  const safeOffset = offset ?? resolveToasterSafeOffset(sidebarPrefs.collapsed);

  return (
    <Sonner
      theme={theme}
      position="top-left"
      offset={safeOffset}
      visibleToasts={3}
      duration={4000}
      className="toaster group"
      icons={{
        success: <CircleCheckIcon className="size-4" />,
        info: <InfoIcon className="size-4" />,
        warning: <TriangleAlertIcon className="size-4" />,
        error: <OctagonXIcon className="size-4" />,
        loading: <Loader2Icon className="size-4 animate-spin" />,
      }}
      style={
        {
          zIndex: 'var(--z-toast)',
          '--normal-bg': 'var(--popover)',
          '--normal-text': 'var(--popover-foreground)',
          '--normal-border': 'var(--border)',
          '--border-radius': 'var(--radius)',
          ...style,
        } as React.CSSProperties
      }
      {...props}
    />
  );
};

export { Toaster };
