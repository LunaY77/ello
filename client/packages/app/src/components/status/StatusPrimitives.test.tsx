import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { AvatarStatusOverlay } from './AvatarStatusOverlay';
import { BotItemStatusIcon } from './BotItemStatusIcon';
import { formatUnreadCount, type BotItemStatus } from './status-text';

describe('status primitives', () => {
  it('formats unread count and caps overflow at 99+', () => {
    expect(formatUnreadCount(0)).toBe('');
    expect(formatUnreadCount(-3)).toBe('');
    expect(formatUnreadCount(7)).toBe('7');
    expect(formatUnreadCount(99)).toBe('99');
    expect(formatUnreadCount(100)).toBe('99+');
    expect(formatUnreadCount(9999)).toBe('99+');
  });

  it('applies concentric radial mask-image on md/lg and forbids overlay on xs/sm', () => {
    const { rerender, container } = render(
      <AvatarStatusOverlay size="md" status="needs_you">
        <span>avatar</span>
      </AvatarStatusOverlay>,
    );
    const mdWrapper = container.querySelector(
      '[data-slot="avatar-status-overlay"]',
    );
    expect(mdWrapper).toHaveAttribute('data-layout', 'masked-corner');
    const mdMask = container.querySelector('[data-slot="avatar-mask-layer"]');
    expect(mdMask?.className).toContain('transparent_5.5px,black_6.5px');

    rerender(
      <AvatarStatusOverlay size="lg" status="running">
        <span>avatar</span>
      </AvatarStatusOverlay>,
    );
    const lgMask = container.querySelector('[data-slot="avatar-mask-layer"]');
    expect(lgMask?.className).toContain('transparent_6.5px,black_7.5px');

    rerender(
      <AvatarStatusOverlay size="sm" status="needs_you">
        <span>avatar</span>
      </AvatarStatusOverlay>,
    );
    const smWrapper = container.querySelector(
      '[data-slot="avatar-status-overlay"]',
    );
    expect(smWrapper).toHaveAttribute('data-layout', 'sibling');
    expect(
      container.querySelector('[data-slot="avatar-mask-layer"]'),
    ).toBeNull();
  });

  it('renders all 5 BotItemStatusIcon 10x10 SVGs cleanly', () => {
    const statuses: BotItemStatus[] = [
      'needs_you',
      'in_progress',
      'waiting',
      'done',
      'canceled',
    ];
    for (const status of statuses) {
      const { container, unmount } = render(
        <BotItemStatusIcon status={status} />,
      );
      const svg = container.querySelector('svg');
      expect(svg).toHaveAttribute('viewBox', '0 0 10 10');
      expect(svg).toHaveAttribute('width', '10');
      expect(svg).toHaveAttribute('height', '10');
      expect(svg).toHaveAttribute('data-status', status);
      expect(svg).toHaveAttribute('aria-hidden', 'true');
      unmount();
    }
  });
});
