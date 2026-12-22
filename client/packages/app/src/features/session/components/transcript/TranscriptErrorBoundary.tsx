import { CircleAlert } from 'lucide-react';
import { Component, type ErrorInfo, type ReactNode } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TranscriptErrorBoundaryProps {
  children: ReactNode;
  /** 切换会话、记录或工具调用时自动清除已捕获的降级状态。 */
  resetKey?: string | number;
  /** 降级文案，默认用于对话流单条记录。 */
  label?: string;
  /** 紧凑模式（用于工具展开面板等内嵌区域）。 */
  compact?: boolean;
  className?: string;
}

interface State {
  hasError: boolean;
}

function ErrorFallbackRow({
  label,
  compact,
  className,
  onRetry,
}: {
  label?: string;
  compact: boolean;
  className?: string;
  onRetry: () => void;
}) {
  const { pick } = useI18n();
  const resolvedLabel =
    label ??
    pick({
      zh: '该条记录渲染异常，已安全降级',
      en: 'Failed to render this entry',
    });

  return (
    <div
      role="alert"
      data-testid="transcript-error-boundary-fallback"
      className={cn(
        'flex items-center justify-between gap-2 rounded-md border border-border bg-card text-muted-foreground',
        compact ? 'px-2.5 py-1.5 text-xs' : 'px-3 py-2 text-[13px]',
        className,
      )}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <CircleAlert
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="truncate">{resolvedLabel}</span>
      </span>
      <button
        type="button"
        data-testid="transcript-error-boundary-retry"
        onClick={onRetry}
        className="shrink-0 rounded-sm text-xs font-medium whitespace-nowrap text-foreground underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
      >
        {pick({ zh: '重试', en: 'Retry' })}
      </button>
    </div>
  );
}

/**
 * 对话流与工具详情的局部渲染错误边界：
 * - 正常态零额外 DOM 包裹，不影响虚拟滚动高度测量与既有布局；
 * - 任一单条消息或工具输出数据异常抛错时，仅局部降级为克制的中性单色提示条，
 *   绝不击穿整棵 React 树导致 Electron 窗口白屏崩溃。
 */
export class TranscriptErrorBoundary extends Component<
  TranscriptErrorBoundaryProps,
  State
> {
  override state: State = { hasError: false };

  static getDerivedStateFromError(): State {
    return { hasError: true };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    // 仅记录诊断日志，防止未捕获渲染异常拉崩主窗口。
    console.error(
      '[TranscriptErrorBoundary] trapped render error:',
      error,
      info,
    );
  }

  override componentDidUpdate(prevProps: TranscriptErrorBoundaryProps): void {
    if (this.state.hasError && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ hasError: false });
    }
  }

  private readonly handleRetry = (): void => {
    this.setState({ hasError: false });
  };

  override render(): ReactNode {
    if (!this.state.hasError) {
      return this.props.children;
    }

    const { label, compact = false, className } = this.props;

    return (
      <ErrorFallbackRow
        label={label}
        compact={compact}
        className={className}
        onRetry={this.handleRetry}
      />
    );
  }
}
