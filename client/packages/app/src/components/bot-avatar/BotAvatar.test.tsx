import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  BOT_AVATAR_PRESETS,
  normalizeBotAvatarPresetKey,
  resolveBotAvatarSrc,
  resolveBotAvatarWithFallback,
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

  it('deterministically resolves C04 illustration fallback and honors explicit preset or custom URL', () => {
    const presetSrcs = new Set(BOT_AVATAR_PRESETS.map((preset) => preset.src));
    const fallbackA1 = resolveBotAvatarWithFallback(null, 'bot-lead-01');
    const fallbackA2 = resolveBotAvatarWithFallback(
      'preset:unknown',
      '  bot-lead-01  ',
    );
    const fallbackDefault = resolveBotAvatarWithFallback(undefined, '   ');

    expect(fallbackA1).toBe(fallbackA2);
    expect(presetSrcs.has(fallbackA1)).toBe(true);
    expect(presetSrcs.has(fallbackDefault)).toBe(true);

    const customUrl = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAUA';
    expect(resolveBotAvatarWithFallback(customUrl, 'bot-lead-01')).toBe(
      customUrl,
    );
    expect(resolveBotAvatarWithFallback('preset:fox', 'bot-lead-01')).toBe(
      resolveBotAvatarSrc('preset:fox'),
    );

    const { rerender, container } = render(
      <BotAvatar botId="bot-lead-01" avatar={null} name="Lead" size="md" />,
    );
    const root = container.querySelector('[data-slot="bot-avatar"]');
    const img = root?.querySelector('img');
    expect(root?.className).toContain('size-8');
    expect(root?.textContent).toBe('');
    expect(img).toHaveAttribute('src', fallbackA1);

    rerender(
      <BotAvatar
        botId="bot-lead-01"
        avatar="preset:fox"
        name="Lead"
        size="md"
      />,
    );
    expect(root?.querySelector('img')).toHaveAttribute(
      'src',
      resolveBotAvatarSrc('preset:fox'),
    );

    rerender(<BotAvatar avatar="preset:missing" icon="code" size="md" />);
    const defaultImg = container.querySelector('[data-slot="bot-avatar"] img');
    expect(defaultImg).toHaveAttribute('src', fallbackDefault);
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
