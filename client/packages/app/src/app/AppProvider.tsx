import type { ReactNode } from 'react';

import { Announcer } from '@/components/announcer';
import { ErrorBoundary, MainErrorFallback } from '@/components/errors';
import { ThemeEffect } from '@/components/theme';
import { Toaster } from '@/components/ui/sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionGate, ConnectionProvider } from '@/features/connection';

/**
 * 全局 Provider：错误边界、tooltip、主题、服务连接，以及挂在根上的 Toast 与播报区。
 * 连上服务之前由 `ConnectionGate` 显示连接页或状态页。
 */
export function AppProvider({ children }: { children: ReactNode }) {
  return (
    <ErrorBoundary fallback={(error) => <MainErrorFallback error={error} />}>
      {/* 顶栏工具条温热 Tooltip：首次 280ms 防误触，350ms 窗口内相邻按钮 0ms 瞬开 */}
      <TooltipProvider delayDuration={280} skipDelayDuration={350}>
        <ThemeEffect />
        <ConnectionProvider>
          <ConnectionGate>{children}</ConnectionGate>
        </ConnectionProvider>
        <Toaster />
        <Announcer />
      </TooltipProvider>
    </ErrorBoundary>
  );
}
