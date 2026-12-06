import type { ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { useTopChromeSlots } from './shell-context';

/**
 * 非对话页顶栏（36px）：在 AppShell 内经 Portal 直接挂载到 Top Chrome Main Zone，
 * 彻底消除 72px 双层叠头；独立渲染（Storybook/单测）时回退为内联 36px 顶栏。
 */
export function PageHeader({ children }: { children: ReactNode }) {
  const { pageHeaderSlot, isBotsRoute } = useTopChromeSlots();

  if (!isBotsRoute && pageHeaderSlot) {
    return createPortal(
      <div className="app-drag-region flex h-full min-w-0 flex-1 items-center gap-2 text-[13px]">
        {children}
      </div>,
      pageHeaderSlot,
    );
  }

  return (
    <header className="app-drag-region flex h-9 shrink-0 items-center gap-2 border-b border-border bg-background px-3">
      <div className="app-drag-region flex h-full min-w-0 flex-1 items-center gap-2 text-[13px]">
        {children}
      </div>
    </header>
  );
}
