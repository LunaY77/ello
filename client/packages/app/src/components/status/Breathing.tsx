import { cn } from '@/utils/cn';

/** “正在工作”的统一符号（静蓝 2.2s 轻缓呼吸，绝不用于 waiting_for_user）。 */
export function Breathing({
  className,
  label,
}: {
  className?: string;
  label?: string;
}) {
  return (
    <span
      data-slot="breathing"
      className={cn('inline-flex size-1.5 shrink-0', className)}
    >
      <span
        aria-hidden="true"
        className="size-1.5 animate-breathe rounded-full bg-running"
      />
      {label && <span className="sr-only">{label}</span>}
    </span>
  );
}
