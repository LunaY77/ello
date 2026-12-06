import * as React from 'react';

import { cn } from '@/utils/cn';

function Textarea({ className, ...props }: React.ComponentProps<'textarea'>) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        'min-h-24 w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground transition-[border-color,box-shadow,color] duration-[120ms] ease-[var(--ease-out)] outline-none placeholder:text-muted-foreground hover:border-[var(--input)] focus-visible:border-[var(--ring)] focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive',
        className,
      )}
      {...props}
    />
  );
}

export { Textarea };
