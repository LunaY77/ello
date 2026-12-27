import { Popover as PopoverPrimitive } from 'radix-ui';
import { useCallback, useState, type ComponentProps } from 'react';

import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/**
 * 共享 Radix `Popover` 根原语：
 * 统一托管受控（`open`）与非受控（`defaultOpen` + `onOpenChange`）两种形态下的
 * Electron 原生浏览器视口遮挡计数（`useNativeBrowserOcclusion`），关闭或卸载自动归零。
 * 显式声明允许原生浏览器并存的浮层（如标注 `data-ello-allow-native-browser="true"` 的侧栏批注弹窗）
 * 可传入 `occludeNativeBrowser={false}` 退出自动遮挡。
 */
export function Popover({
  open,
  defaultOpen,
  onOpenChange,
  occludeNativeBrowser = true,
  ...props
}: ComponentProps<typeof PopoverPrimitive.Root> & {
  occludeNativeBrowser?: boolean;
}) {
  const isControlled = open !== undefined;
  const [uncontrolledOpen, setUncontrolledOpen] = useState(
    defaultOpen ?? false,
  );
  const isOpen = isControlled ? open : uncontrolledOpen;

  useNativeBrowserOcclusion(isOpen && occludeNativeBrowser);

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (!isControlled) {
        setUncontrolledOpen(nextOpen);
      }
      onOpenChange?.(nextOpen);
    },
    [isControlled, onOpenChange],
  );

  return (
    <PopoverPrimitive.Root
      open={open}
      defaultOpen={defaultOpen}
      onOpenChange={handleOpenChange}
      {...props}
    />
  );
}

export const PopoverTrigger = PopoverPrimitive.Trigger;
export const PopoverAnchor = PopoverPrimitive.Anchor;

export function PopoverContent({
  className,
  align = 'start',
  sideOffset = 6,
  ...props
}: ComponentProps<typeof PopoverPrimitive.Content>) {
  return (
    <PopoverPrimitive.Portal>
      <PopoverPrimitive.Content
        data-slot="popover-content"
        align={align}
        sideOffset={sideOffset}
        className={cn(
          'z-50 origin-(--radix-popover-content-transform-origin) rounded-lg border border-border bg-popover p-2 text-popover-foreground shadow-md outline-none',
          'data-[state=open]:animate-in data-[state=open]:duration-[150ms] data-[state=open]:ease-[var(--ease-out)] data-[state=open]:fade-in-0 data-[state=open]:zoom-in-[0.96]',
          'data-[state=closed]:animate-out data-[state=closed]:duration-[110ms] data-[state=closed]:ease-[var(--ease-out)] data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-[0.96]',
          className,
        )}
        {...props}
      />
    </PopoverPrimitive.Portal>
  );
}
