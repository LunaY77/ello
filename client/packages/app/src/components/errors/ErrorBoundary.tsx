import { Component, type ErrorInfo, type ReactNode } from 'react';

import { logger } from '@/lib/logger';

interface Props {
  fallback(error: unknown): ReactNode;
  children: ReactNode;
}

/** 捕获子树渲染错误，记录结构化日志并显示 fallback。 */
export class ErrorBoundary extends Component<
  Props,
  { error: unknown; failed: boolean }
> {
  state = { error: null as unknown, failed: false };

  static getDerivedStateFromError(error: unknown) {
    return { error, failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo): void {
    logger.error('React render error caught by ErrorBoundary', {
      error: error instanceof Error ? error.message : String(error),
      stack: error instanceof Error ? error.stack : undefined,
      componentStack: info.componentStack,
    });
  }

  render() {
    return this.state.failed
      ? this.props.fallback(this.state.error)
      : this.props.children;
  }
}
