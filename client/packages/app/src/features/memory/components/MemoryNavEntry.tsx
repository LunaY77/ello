import { Brain } from 'lucide-react';
import { Link } from 'react-router';

import { paths } from '@/config/paths';
import { useRoute } from '@/lib/navigation';

/** 侧栏里“记忆”的入口。 */
export function MemoryNavEntry({ onNavigate }: { onNavigate?: () => void }) {
  const route = useRoute();
  return (
    <Link
      to={paths.memory.getHref()}
      aria-current={route?.memory ? 'page' : undefined}
      onClick={() => onNavigate?.()}
      className="mx-2 flex h-8 items-center gap-2 rounded-md px-3 text-sm text-sidebar-foreground transition-colors duration-[120ms] outline-none hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring aria-[current=page]:bg-sidebar-accent"
    >
      <Brain aria-hidden className="size-4 text-muted-foreground" />
      <span className="flex-1 text-left">记忆</span>
    </Link>
  );
}
