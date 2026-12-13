import { Popover as PopoverPrimitive } from 'radix-ui';
import type { ComponentProps } from 'react';

import { cn } from '@/utils/cn';

export const Popover = PopoverPrimitive.Root;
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
