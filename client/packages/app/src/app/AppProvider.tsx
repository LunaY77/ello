import type { ReactNode } from 'react';

import { Announcer } from '@/components/announcer';
import { ConfirmDialog } from '@/components/confirm';
import { ErrorBoundary, MainErrorFallback } from '@/components/errors';
import { Toaster } from '@/components/ui/sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider, type ConnectionEnv } from '@/features/connection';
import { ThemeEffect } from '@/lib/theme';
import { getUiState } from '@/store/ui';

/** 全局 Provider：错误边界、连接、tooltip、主题，以及挂在根上的 Toast、播报区与确认对话框。 */
export function AppProvider({
  env,
  children,
}: {
  env: ConnectionEnv;
  children: ReactNode;
}) {
  return (
    <ErrorBoundary fallback={(error) => <MainErrorFallback error={error} />}>
      <ConnectionProvider env={env}>
        <TooltipProvider delayDuration={400}>
          <ThemeEffect />
          {children}
          <ConfirmDialog onClose={() => getUiState().markDismissed()} />
          <Toaster />
          <Announcer />
        </TooltipProvider>
      </ConnectionProvider>
    </ErrorBoundary>
  );
}
