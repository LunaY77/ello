import { screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { ShellStatus } from './ShellStatus';

import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('ShellStatus', () => {
  it('shows the shell online when quiet hours are not built yet (null)', async () => {
    const backend = new FakeBackend();
    backend.quietHours = null;
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText('外壳在线')).toBeInTheDocument();
    expect(screen.queryByText('安静时段')).toBeNull();
  });

  it('shows quiet hours when they are active', async () => {
    const backend = new FakeBackend();
    backend.quietHours = { active: true, until: '2026-11-24T00:00:00.000Z' };
    renderWithProviders(<ShellStatus />, { shell: createTestShell(backend) });
    expect(await screen.findByText('安静时段')).toBeInTheDocument();
  });
});
