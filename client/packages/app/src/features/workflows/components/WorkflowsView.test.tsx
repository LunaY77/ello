import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { NewWorkflowDialog } from './NewWorkflowDialog';
import { WorkflowsView } from './WorkflowsView';

import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('WorkflowsView & NewWorkflowDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().openDialog(null);
  });

  it('lists workflows, runs one immediately, and toggles enabled switch', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<WorkflowsView />, {
      shell: createTestShell(backend),
    });

    const list = await screen.findByRole('list', { name: '工作流' });
    const items = within(list).getAllByRole('listitem');
    expect(items).toHaveLength(3);

    const first = items[0];
    if (!first) throw new Error('missing first workflow');
    expect(first).toHaveTextContent('每日技术早报');
    expect(first).toHaveTextContent('0 8 * * *');
    expect(first).toHaveTextContent('@daily-brief');
    expect(first).toHaveTextContent('QQ');

    // Run now -> dispatches POST /v1/workflows/{id}/run (202 Accepted)
    await user.click(within(first).getByRole('button', { name: '立即运行' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            /^\/v1\/workflows\/[^/]+\/run$/.test(req.path),
        ),
      ).toBe(true);
    });

    // Disable switch -> run button becomes disabled
    const toggle = within(first).getByRole('switch', { name: '每日技术早报' });
    expect(toggle).toHaveAttribute('aria-checked', 'true');
    await user.click(toggle);

    await waitFor(() => {
      expect(toggle).toHaveAttribute('aria-checked', 'false');
    });
    expect(
      within(first).getByRole('button', { name: '立即运行' }),
    ).toBeDisabled();
  });

  it('creates a new workflow through NewWorkflowDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <>
        <WorkflowsView />
        <NewWorkflowDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    await screen.findByRole('list', { name: '工作流' });
    await user.click(screen.getByRole('button', { name: '新建工作流' }));

    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('名称'), '周五发布巡检');
    await user.click(within(dialog).getByRole('button', { name: '周五' }));
    await user.click(within(dialog).getByRole('button', { name: '创建' }));

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(await screen.findByText('周五发布巡检')).toBeInTheDocument();
    expect(backend.workflows.some((wf) => wf.name === '周五发布巡检')).toBe(
      true,
    );
  });

  it('renders empty state when no workflows exist', async () => {
    const backend = new FakeBackend();
    backend.workflows = [];
    renderWithProviders(<WorkflowsView />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('还没有工作流')).toBeInTheDocument();
  });
});
