import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ParsedAskPayload } from './item-detail-helpers';
import { ItemDetailViewAskCard } from './ItemDetailViewAskCard';

import type { WorkItemComment } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function makeComment(
  overrides: Partial<WorkItemComment> = {},
): WorkItemComment {
  return {
    id: 'wicmt_378',
    item_id: 'witem_378',
    author_kind: 'bot',
    author_bot_id: 'bot_dev',
    kind: 'ask',
    body: '请确认以下选项。',
    attachments: [],
    created_at: '2026-12-21T08:00:00Z',
    ...overrides,
  };
}

function makeAsk(overrides: Partial<ParsedAskPayload> = {}): ParsedAskPayload {
  return {
    commentId: 'wicmt_378',
    inboxItemId: 'inb_378',
    question: '请选择需要启用的目标平台？',
    options: [
      { id: 'opt_1', label: 'macOS', description: 'Apple Silicon 本地构建' },
      { id: 'opt_2', label: 'Windows', description: 'x64 跨平台校验' },
      { id: 'opt_3', label: 'Linux', description: 'Headless CI 回归' },
    ],
    recommended: 'opt_1',
    multiSelect: false,
    state: 'open',
    answered: false,
    ...overrides,
  };
}

describe('ItemDetailViewAskCard', () => {
  beforeEach(() => {
    localStorage.clear();
    getPrefsActions().setLocale('zh-CN');
  });

  it('applies anti-overflow word-break classes on 220-char unbroken note, question, option label, and description', () => {
    const longToken = 'a'.repeat(220);
    renderWithProviders(
      <ItemDetailViewAskCard
        comment={makeComment({ body: `note_${longToken}` })}
        ask={makeAsk({
          question: `question_${longToken}`,
          options: [
            {
              id: 'opt_1',
              label: `label_${longToken}`,
              description: `desc_${longToken}`,
            },
            { id: 'opt_2', label: '短选项' },
          ],
        })}
        authorName="developer"
        avatarNode={<span data-testid="avatar" />}
        isExpanded={false}
        isHighlighted={false}
        submittingReply={false}
        replyStripHidden={false}
        onToggleExpand={vi.fn()}
        onOptionClick={vi.fn()}
        onFocusBottomReply={vi.fn()}
        registerRef={vi.fn()}
      />,
    );

    const card = screen.getByTestId('ask-card-wicmt_378');
    expect(card.className).toContain('min-w-0');
    expect(card.className).toContain('overflow-hidden');

    for (const prefix of ['note_', 'question_', 'label_', 'desc_']) {
      const node = screen.getByText(`${prefix}${longToken}`);
      expect(node.className).toContain('min-w-0');
      expect(node.className).toContain('break-words');
      expect(node.className).toContain('[overflow-wrap:anywhere]');
    }
  });

  it('renders accessible role="checkbox" multi-select options and submits ordered selectedOptionIds on Confirm', async () => {
    const user = userEvent.setup();
    const onSubmitMultiSelect = vi.fn();
    const onOptionClick = vi.fn();

    renderWithProviders(
      <ItemDetailViewAskCard
        comment={makeComment()}
        ask={makeAsk({ multiSelect: true })}
        authorName="developer"
        avatarNode={<span />}
        isExpanded={false}
        isHighlighted={false}
        submittingReply={false}
        replyStripHidden={false}
        onToggleExpand={vi.fn()}
        onOptionClick={onOptionClick}
        onSubmitMultiSelect={onSubmitMultiSelect}
        onFocusBottomReply={vi.fn()}
        registerRef={vi.fn()}
      />,
    );

    const [firstBox, secondBox, thirdBox] = screen.getAllByRole('checkbox');
    expect(firstBox).toBeDefined();
    expect(secondBox).toBeDefined();
    expect(thirdBox).toBeDefined();
    const submitBtn = screen.getByTestId('ask-multi-submit-wicmt_378');
    expect(submitBtn).toBeDisabled();

    // Check option 3 first, then option 1 -> submitted order must follow definition order [opt_1, opt_3].
    if (!firstBox || !secondBox || !thirdBox) {
      throw new Error('Expected 3 multi-select checkboxes');
    }
    await user.click(thirdBox);
    expect(thirdBox).toHaveAttribute('aria-checked', 'true');
    await user.click(firstBox);
    expect(firstBox).toHaveAttribute('aria-checked', 'true');
    expect(secondBox).toHaveAttribute('aria-checked', 'false');
    expect(onOptionClick).not.toHaveBeenCalled();
    expect(submitBtn).toBeEnabled();

    await user.click(submitBtn);
    expect(onSubmitMultiSelect).toHaveBeenCalledTimes(1);
    expect(onSubmitMultiSelect).toHaveBeenCalledWith({
      askCommentId: 'wicmt_378',
      inboxItemId: 'inb_378',
      selectedOptionIds: ['opt_1', 'opt_3'],
      selectedLabels: ['macOS', 'Linux'],
    });
  });

  it('allows multi-select confirmation with zero checkboxes checked when supplement note is present', async () => {
    const user = userEvent.setup();
    const onSubmitMultiSelect = vi.fn();

    renderWithProviders(
      <ItemDetailViewAskCard
        comment={makeComment()}
        ask={makeAsk({ multiSelect: true })}
        authorName="developer"
        avatarNode={<span />}
        isExpanded={false}
        isHighlighted={false}
        submittingReply={false}
        replyStripHidden={false}
        hasSupplementNote
        onToggleExpand={vi.fn()}
        onOptionClick={vi.fn()}
        onSubmitMultiSelect={onSubmitMultiSelect}
        onFocusBottomReply={vi.fn()}
        registerRef={vi.fn()}
      />,
    );

    const submitBtn = screen.getByTestId('ask-multi-submit-wicmt_378');
    expect(submitBtn).toBeEnabled();
    await user.click(submitBtn);
    expect(onSubmitMultiSelect).toHaveBeenCalledWith({
      askCommentId: 'wicmt_378',
      inboxItemId: 'inb_378',
      selectedOptionIds: [],
      selectedLabels: [],
    });
  });
});
