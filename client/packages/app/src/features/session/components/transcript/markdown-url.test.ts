import { describe, expect, it } from 'vitest';

import { sanitizeMarkdownUrl } from './markdown-url';

describe('sanitizeMarkdownUrl', () => {
  it('允许安全的链接协议（https / http / mailto）', () => {
    expect(sanitizeMarkdownUrl('https://example.com/a?b=1', 'href')).toBe(
      'https://example.com/a?b=1',
    );
    expect(sanitizeMarkdownUrl('http://localhost:8765/health', 'href')).toBe(
      'http://localhost:8765/health',
    );
    expect(sanitizeMarkdownUrl('mailto:user@example.com', 'href')).toBe(
      'mailto:user@example.com',
    );
    expect(sanitizeMarkdownUrl('  https://example.com  ', 'href')).toBe(
      'https://example.com',
    );
  });

  it('拦截危险链接协议与控制字符绕过', () => {
    expect(sanitizeMarkdownUrl('javascript:alert(1)', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('JAVASCRIPT:alert(1)', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('java\tscript:alert(1)', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('java\nscript:alert(1)', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('java\x00script:alert(1)', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('vbscript:msgbox(1)', 'href')).toBeNull();
    expect(
      sanitizeMarkdownUrl('data:text/html,<script>alert(1)</script>', 'href'),
    ).toBeNull();
    expect(
      sanitizeMarkdownUrl('data:image/png;base64,iVBORw0KGgo=', 'href'),
    ).toBeNull();
    expect(sanitizeMarkdownUrl('file:///etc/passwd', 'href')).toBeNull();
    expect(sanitizeMarkdownUrl('', 'href')).toBeNull();
  });

  it('图片 src 仅允许 https 与光栅 data:image/{png,jpeg,gif,webp}', () => {
    expect(sanitizeMarkdownUrl('https://example.com/pic.png', 'src')).toBe(
      'https://example.com/pic.png',
    );
    expect(
      sanitizeMarkdownUrl('data:image/png;base64,iVBORw0KGgo=', 'src'),
    ).toBe('data:image/png;base64,iVBORw0KGgo=');
    expect(sanitizeMarkdownUrl('data:image/jpeg;base64,/9j/4AAQ', 'src')).toBe(
      'data:image/jpeg;base64,/9j/4AAQ',
    );
    expect(sanitizeMarkdownUrl('data:image/gif;base64,R0lGODlh', 'src')).toBe(
      'data:image/gif;base64,R0lGODlh',
    );
    expect(sanitizeMarkdownUrl('data:image/webp;base64,UklGRh4A', 'src')).toBe(
      'data:image/webp;base64,UklGRh4A',
    );
  });

  it('拦截 SVG 与非光栅图片及 http/javascript src', () => {
    expect(
      sanitizeMarkdownUrl('data:image/svg+xml,<svg onload=alert(1)/>', 'src'),
    ).toBeNull();
    expect(
      sanitizeMarkdownUrl('data:image/svg+xml;base64,PHN2Zz4=', 'src'),
    ).toBeNull();
    expect(
      sanitizeMarkdownUrl('data:text/html,<script>alert(1)</script>', 'src'),
    ).toBeNull();
    expect(sanitizeMarkdownUrl('http://example.com/pic.png', 'src')).toBeNull();
    expect(sanitizeMarkdownUrl('javascript:alert(1)', 'src')).toBeNull();
    expect(sanitizeMarkdownUrl('java\tscript:alert(1)', 'src')).toBeNull();
  });
});
