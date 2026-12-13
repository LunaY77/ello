'use client';

import { Tooltip as TooltipPrimitive } from 'radix-ui';
import * as React from 'react';

import { cn } from '@/utils/cn';

function TooltipProvider({
  delayDuration = 280,
  skipDelayDuration = 350,
  disableHoverableContent = true,
  ...props
}: React.ComponentProps<typeof TooltipPrimitive.Provider>) {
  return (
    <TooltipPrimitive.Provider
      data-slot="tooltip-provider"
      delayDuration={delayDuration}
      skipDelayDuration={skipDelayDuration}
      disableHoverableContent={disableHoverableContent}
      {...props}
    />
  );
}

function Tooltip({
  ...props
}: React.ComponentProps<typeof TooltipPrimitive.Root>) {
  return <TooltipPrimitive.Root data-slot="tooltip" {...props} />;
}

function TooltipTrigger({
  ...props
}: React.ComponentProps<typeof TooltipPrimitive.Trigger>) {
  return <TooltipPrimitive.Trigger data-slot="tooltip-trigger" {...props} />;
}

function TooltipContent({
  className,
  sideOffset = 6,
  children,
  ...props
}: React.ComponentProps<typeof TooltipPrimitive.Content>) {
  return (
    <TooltipPrimitive.Portal>
      <TooltipPrimitive.Content
        data-slot="tooltip-content"
        sideOffset={sideOffset}
        className={cn(
          'pointer-events-none z-50 inline-flex w-fit origin-(--radix-tooltip-content-transform-origin) items-center gap-1.5 rounded-[6px] border border-border bg-popover px-2 py-1 text-[11px] leading-4 text-balance text-popover-foreground shadow-sm',
          'data-[state=delayed-open]:animate-in data-[state=delayed-open]:duration-[125ms] data-[state=delayed-open]:ease-[var(--ease-out)] data-[state=delayed-open]:fade-in-0 data-[state=delayed-open]:zoom-in-[0.97]',
          'data-[state=instant-open]:animate-none data-[state=instant-open]:duration-0',
          'data-[state=closed]:animate-out data-[state=closed]:duration-[90ms] data-[state=closed]:ease-[var(--ease-out)] data-[state=closed]:fade-out-0',
          className,
        )}
        {...props}
      >
        {children}
      </TooltipPrimitive.Content>
    </TooltipPrimitive.Portal>
  );
}

export { Tooltip, TooltipTrigger, TooltipContent, TooltipProvider };
