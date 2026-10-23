import { cn } from '@/utils/cn';

/** “正在工作”的统一符号。 */
export function Breathing({
  className,
  label,
}: {
  className?: string;
  label?: string;
}) {
  return (
    <span className={cn('inline-flex size-1.5 shrink-0', className)}>
      <span
        aria-hidden
        className="size-1.5 animate-breathe rounded-full bg-success"
      />
      {label && <span className="sr-only">{label}</span>}
    </span>
  );
}
