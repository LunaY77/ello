import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { IMAGE_MAX_BYTES } from '../../model/images';

import { Composer } from './Composer';

import { draftKey, getUiState } from '@/store/ui';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function setup(props: Partial<Parameters<typeof Composer>[0]> = {}) {
  const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
  const user = userEvent.setup();
  renderWithProviders(
    <Composer sessionId="s1" onSubmit={onSubmit} {...props} />,
  );
  const box = screen.getByRole('textbox', { name: '消息' });
  return { onSubmit, user, box };
}

describe('Composer', () => {
  it('Enter sends, Shift+Enter inserts a newline, and the draft clears', async () => {
    const { onSubmit, user, box } = setup();
    await user.type(box, '第一行{Shift>}{Enter}{/Shift}第二行');
    expect(box).toHaveValue('第一行\n第二行');
    await user.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledWith('第一行\n第二行', []);
    expect(box).toHaveValue('');
    expect(getUiState().drafts[draftKey('s1')]).toBeUndefined();
  });

  it('stays usable while a run is going', async () => {
    const { onSubmit, user, box } = setup({ running: true });
    expect(box).toBeEnabled();
    expect(
      screen.getByText('任务执行中 · 新消息将并入当前任务'),
    ).toBeInTheDocument();
    await user.type(box, '顺便看看 reports{Enter}');
    expect(onSubmit).toHaveBeenCalledWith('顺便看看 reports', []);
  });

  it('disables only the send button while busy', async () => {
    const { onSubmit, user, box } = setup({ sessionId: null, busy: true });
    await user.type(box, '你好{Enter}');
    expect(box).toBeEnabled();
    expect(box).toHaveValue('你好');
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('browses what the owner said with ↑ and ↓ when empty', async () => {
    const { user, box } = setup({ history: ['旧的', '新的'] });
    await user.click(box);
    await user.keyboard('{ArrowUp}');
    expect(box).toHaveValue('新的');
    await user.keyboard('{ArrowUp}');
    expect(box).toHaveValue('旧的');
    await user.keyboard('{ArrowDown}{ArrowDown}');
    expect(box).toHaveValue('');
  });

  it('keeps drafts per session', async () => {
    const { user, box } = setup();
    await user.type(box, '没写完');
    expect(getUiState().drafts[draftKey('s1')]?.text).toBe('没写完');
  });

  it('attaches files and rejects an oversized image', async () => {
    const { onSubmit, user, box } = setup();
    const input = screen.getByTestId('composer-file');
    const pdf = new File(['%PDF'], '报价.pdf', { type: 'application/pdf' });
    fireEvent.change(input, { target: { files: [pdf] } });
    await screen.findByText('报价.pdf');
    const big = new File(['x'], 'big.png', { type: 'image/png' });
    Object.defineProperty(big, 'size', { value: IMAGE_MAX_BYTES + 1 });
    fireEvent.change(input, { target: { files: [big] } });
    await screen.findByText(/图片超过/);
    await user.click(box);
    await user.keyboard('{Enter}');
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1);
    });
    const firstCall = onSubmit.mock.calls[0];
    if (!firstCall) throw new Error('missing onSubmit call');
    const [text, attachments] = firstCall;
    expect(text).toBe('');
    expect(attachments).toEqual([
      expect.objectContaining({ kind: 'file', name: '报价.pdf' }),
    ]);
  });
});
