import { describe, expect, it } from 'vitest';

import {
  classifyUrlTrust,
  formatCompactHost,
  parseBrowserAddress,
} from './browser-types';

describe('browser-types', () => {
  it('parses, classifies, and formats file:// URLs cleanly', () => {
    expect(parseBrowserAddress('file:///tmp/demo-repo/index.html')).toBe(
      'file:///tmp/demo-repo/index.html',
    );
    expect(classifyUrlTrust('file:///tmp/demo-repo/index.html')).toBe('file');
    expect(formatCompactHost('file:///tmp/demo-repo/index.html')).toBe(
      'demo-repo/index.html',
    );
  });
});
