import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  BOT_AVATAR_PRESETS,
  getBotAvatarPreset,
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

  it('enforces strict resolveBotAvatarSrc whitelist and blocks SVG XSS, javascript:, public HTTP, credentials, traversal, and oversized data URLs', () => {
    // 放行安全输入：预设键、2 MiB 内位图 DataURL、无凭据 https://、回环 http:// 与安全相对路径
    expect(resolveBotAvatarSrc('data:image/png;base64,iVBORw0KGgo=')).toBe(
      'data:image/png;base64,iVBORw0KGgo=',
    );
    expect(resolveBotAvatarSrc('data:image/jpeg;base64,/9j/4AAQSkZJRg==')).toBe(
      'data:image/jpeg;base64,/9j/4AAQSkZJRg==',
    );
    expect(resolveBotAvatarSrc('data:image/webp;base64,UklGRh4AAABXRUJQ')).toBe(
      'data:image/webp;base64,UklGRh4AAABXRUJQ',
    );
    expect(
      resolveBotAvatarSrc(
        'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAE=',
      ),
    ).toBe('data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAE=');
    expect(
      resolveBotAvatarSrc('https://cdn.example.com/avatars/lead.png'),
    ).toBe('https://cdn.example.com/avatars/lead.png');
    expect(resolveBotAvatarSrc('http://127.0.0.1:18421/avatars/lead.png')).toBe(
      'http://127.0.0.1:18421/avatars/lead.png',
    );
    expect(resolveBotAvatarSrc('http://localhost:3000/bot.webp')).toBe(
      'http://localhost:3000/bot.webp',
    );
    expect(resolveBotAvatarSrc('http://[::1]:18421/bot.gif')).toBe(
      'http://[::1]:18421/bot.gif',
    );
    expect(resolveBotAvatarSrc('/assets/custom-bot.png')).toBe(
      '/assets/custom-bot.png',
    );
    expect(resolveBotAvatarSrc('./assets/custom-bot.jpg')).toBe(
      './assets/custom-bot.jpg',
    );

    // 拦截恶意/高风险载荷
    const blocked: readonly string[] = [
      'data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSkvPg==',
      'DATA:IMAGE/SVG+XML;BASE64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSkvPg==',
      '  data:image/svg+xml,<svg onload=alert(1)/>  ',
      'data:image/svg+xml ;base64,PHN2Zy8+',
      'data:image/svg+xml,<svg onload=alert(1)/>',
      'data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==',
      'data:image/png;base64,',
      `data:image/png;base64,${'A'.repeat(2_800_000)}`,
      'javascript:alert(1)',
      'JAVASCRIPT:alert(1)',
      'vbscript:msgbox(1)',
      'blob:https://example.com/1234',
      'file:///etc/passwd',
      'http://evil.example.com/avatar.png',
      'http://127.0.0.1.evil.com/avatar.png',
      'http://localhost.evil.com/avatar.png',
      'https://user:pass@cdn.example.com/avatar.png',
      'https://user@cdn.example.com/avatar.png',
      'https://@cdn.example.com/avatar.png',
      'https:\\@cdn.example.com/a.png',
      'https:\\\\@cdn.example.com/a.png',
      'https:/@cdn.example.com/a.png',
      'https:@cdn.example.com/a.png',
      'https:\\\\:@cdn.example.com/a.png',
      'https:cdn.example.com/a.png',
      'https://cdn.example.com\\@evil.com/a.png',
      'http:/@127.0.0.1:18421/avatar.png',
      'http:\\\\127.0.0.1:18421/avatar.png',
      'http://user:pass@127.0.0.1:18421/avatar.png',
      '//evil.example.com/avatar.png',
      '/assets/../secret.png',
      './../secret.png',
      '/assets/%2e%2e/secret.png',
      '/assets/xss.svg',
      'preset:lead\n',
      'https://cdn.example.com/a.png\r\nX-Inject: 1',
      'https://cdn.example.com/a\x00.png',
    ];
    for (const bad of blocked) {
      expect(
        resolveBotAvatarSrc(bad),
        `expected blocked: ${bad.slice(0, 60)}`,
      ).toBeNull();
    }

    // 非字符串运行时异常载荷必须安全返回 null，绝不抛 TypeError
    const nonStrings: readonly unknown[] = [
      123,
      0,
      true,
      false,
      {},
      [],
      ['https://cdn.example.com/a.png'],
      Symbol('avatar'),
    ];
    for (const raw of nonStrings) {
      expect(() => resolveBotAvatarSrc(raw as string)).not.toThrow();
      expect(resolveBotAvatarSrc(raw as string)).toBeNull();
      expect(getBotAvatarPreset(raw as string)).toBeNull();
      expect(normalizeBotAvatarPresetKey(raw as string)).toBeNull();
    }

    // 渲染层传入非法头像时自动回退到确定性内置头像，绝不把恶意 URL 写入 <img src>
    const { container } = render(
      <BotAvatar
        botId="bot-safe-fallback"
        avatar="data:image/svg+xml;base64,PHN2Zy8+"
        name="Safe Bot"
        size="md"
      />,
    );
    const renderedSrc = container
      .querySelector('[data-slot="bot-avatar"] img')
      ?.getAttribute('src');
    expect(renderedSrc).toBe(
      resolveBotAvatarWithFallback(null, 'bot-safe-fallback'),
    );
    expect(renderedSrc).not.toContain('svg+xml');
  });
});
