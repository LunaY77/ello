import { Component, type ReactNode } from 'react';

interface Props {
  fallback(error: unknown): ReactNode;
  children: ReactNode;
}

/** 捕获子树渲染错误，显示 fallback。 */
export class ErrorBoundary extends Component<
  Props,
  { error: unknown; failed: boolean }
> {
  state = { error: null as unknown, failed: false };

  static getDerivedStateFromError(error: unknown) {
    return { error, failed: true };
  }

  render() {
    return this.state.failed
      ? this.props.fallback(this.state.error)
      : this.props.children;
  }
}
