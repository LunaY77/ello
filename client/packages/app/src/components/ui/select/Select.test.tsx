import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from './Select';

describe('Select', () => {
  it('renders quiet border-border trigger in sm (28px) and md (32px) sizes', () => {
    const { rerender } = render(
      <Select defaultValue="a">
        <SelectTrigger size="sm" aria-label="引擎">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="a">Antigravity</SelectItem>
          <SelectItem value="b">Claude Code</SelectItem>
        </SelectContent>
      </Select>,
    );

    const trigger = screen.getByRole('combobox', { name: '引擎' });
    expect(trigger).toHaveAttribute('data-size', 'sm');
    expect(trigger.className).toContain('border-border');
    expect(trigger.className).toContain('h-7');

    rerender(
      <Select defaultValue="a">
        <SelectTrigger size="md" aria-label="引擎">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="a">Antigravity</SelectItem>
        </SelectContent>
      </Select>,
    );

    const mdTrigger = screen.getByRole('combobox', { name: '引擎' });
    expect(mdTrigger).toHaveAttribute('data-size', 'md');
    expect(mdTrigger.className).toContain('h-8');
  });
});
