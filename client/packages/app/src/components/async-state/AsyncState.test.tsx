import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { AsyncState } from './AsyncState';

describe('AsyncState', () => {
  it('shows error message, error code, and retries on click when retryable is not false', () => {
    const onRetry = vi.fn();
    render(
      <AsyncState
        status="error"
        hasContent={false}
        what="运行"
        error={{
          text: '超时',
          detail: null,
          code: 'common.timeout',
          retryable: true,
        }}
        onRetry={onRetry}
      >
        <p>content</p>
      </AsyncState>,
    );
    expect(screen.getByRole('alert')).toHaveTextContent('读取运行失败：超时');
    expect(screen.getByRole('alert')).toHaveTextContent('common.timeout');
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('hides the retry button when error explicitly declares retryable: false', () => {
    const onRetry = vi.fn();
    render(
      <AsyncState
        status="error"
        hasContent={false}
        what="设置"
        error={{
          text: '权限不足',
          detail: null,
          code: 'auth.forbidden',
          origin: 'client',
          retryable: false,
        }}
        onRetry={onRetry}
      >
        <p>content</p>
      </AsyncState>,
    );
    expect(screen.getByRole('alert')).toHaveTextContent(
      '读取设置失败：权限不足',
    );
    expect(screen.getByRole('alert')).toHaveTextContent('auth.forbidden');
    expect(screen.queryByRole('button', { name: '重试' })).toBeNull();
  });

  it('keeps existing content visible when refresh fails', () => {
    render(
      <AsyncState
        status="error"
        hasContent={true}
        what="运行"
        error={{ text: '超时', detail: null, code: null }}
        onRetry={() => {}}
      >
        <p>existing</p>
      </AsyncState>,
    );
    expect(screen.getByText('existing')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('renders empty state when ready and hasContent is false', () => {
    render(
      <AsyncState
        status="ready"
        hasContent={false}
        what="运行"
        empty="暂无数据"
        onRetry={() => {}}
      >
        <p>content</p>
      </AsyncState>,
    );
    expect(screen.getByText('暂无数据')).toBeInTheDocument();
  });
});
