import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  BOT_AVATAR_PRESETS,
  normalizeBotAvatarPresetKey,
  resolveBotAvatarSrc,
} from './avatar-presets';
import { BotAvatar } from './BotAvatar';
import { BotAvatarPicker } from './BotAvatarPicker';

import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('C04 bot avatar system', () => {
  it('provides 9 presets with 100% legacy key compatibility and semantic aliases', () => {
    expect(BOT_AVATAR_PRESETS).toHaveLength(9);

    const pairs: readonly (readonly [string, string])[] = [
      ['preset:turtle', 'preset:lead'],
      ['preset:owl', 'preset:researcher'],
      ['preset:fox', 'preset:designer'],
      ['preset:shiba', 'preset:acceptance'],
      ['preset:cat', 'preset:ops'],
      ['preset:panda', 'preset:backend'],
      ['preset:astronaut', 'preset:frontend'],
      ['preset:robot', 'preset:backend-reviewer'],
      ['preset:studio', 'preset:frontend-reviewer'],
    ];

    for (const [key, alias] of pairs) {
      const byKey = resolveBotAvatarSrc(key);
      const byAlias = resolveBotAvatarSrc(alias);
      expect(byKey).toBeTruthy();
      expect(byAlias).toBe(byKey);
      expect(normalizeBotAvatarPresetKey(alias)).toBe(key);
    }

    expect(resolveBotAvatarSrc(null)).toBeNull();
    expect(resolveBotAvatarSrc(undefined)).toBeNull();
    expect(resolveBotAvatarSrc('preset:unknown')).toBeNull();
  });

  it('falls back to neutral initial or linear icon when avatar is null or unknown', () => {
    const { rerender, container } = render(
      <BotAvatar avatar={null} name="lead" size="md" />,
    );
    const root = container.querySelector('[data-slot="bot-avatar"]');
    expect(root).toHaveAttribute('data-fallback', 'initial');
    expect(root?.className).toContain('size-8');
    expect(root?.textContent).toBe('L');

    rerender(<BotAvatar avatar="preset:missing" icon="code" size="md" />);
    const iconRoot = container.querySelector('[data-slot="bot-avatar"]');
    expect(iconRoot).toHaveAttribute('data-fallback', 'icon');
    expect(iconRoot?.querySelector('svg')).toBeTruthy();
  });

  it('renders 3x3 BotAvatarPicker and emits preset selection and reset', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    renderWithProviders(
      <BotAvatarPicker avatar="preset:lead" onChange={onChange} />,
    );

    const leadBtn = screen.getByRole('button', { name: '领航员' });
    expect(leadBtn).toHaveAttribute('aria-pressed', 'true');

    await user.click(screen.getByRole('button', { name: '前端守门' }));
    expect(onChange).toHaveBeenCalledWith({ avatar: 'preset:studio' });

    await user.click(screen.getByRole('button', { name: '恢复默认' }));
    expect(onChange).toHaveBeenCalledWith({ avatar: '' });
  });
});
