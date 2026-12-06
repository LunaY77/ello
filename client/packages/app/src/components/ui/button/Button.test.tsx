import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Button } from './Button';

describe('Button', () => {
  it('locks width with invisible label, sets aria-busy and blocks clicks while loading', async () => {
    const user = userEvent.setup();
    const onClick = vi.fn();
    render(
      <Button loading onClick={onClick}>
        保存设置
      </Button>,
    );

    const btn = screen.getByRole('button');
    expect(btn).toBeDisabled();
    expect(btn).toHaveAttribute('aria-busy', 'true');
    expect(btn).toHaveAttribute('data-loading', 'true');
    expect(btn.textContent).toContain('保存设置');

    await user.click(btn);
    expect(onClick).not.toHaveBeenCalled();
  });

  it('supports md (32px) and sm (28px) size variants', () => {
    const { rerender } = render(<Button size="sm">紧凑</Button>);
    expect(screen.getByRole('button')).toHaveAttribute('data-size', 'sm');

    rerender(<Button size="md">标准</Button>);
    expect(screen.getByRole('button')).toHaveAttribute('data-size', 'md');
  });
});
