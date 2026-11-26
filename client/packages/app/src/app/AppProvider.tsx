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
      <TooltipProvider delayDuration={400}>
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
