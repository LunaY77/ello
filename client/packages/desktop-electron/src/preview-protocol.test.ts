import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { ElectronProtocol, ElectronSession } from './electron-types.js';
import {
  ELLO_PREVIEW_PARTITION,
  ELLO_PREVIEW_SCHEME,
  ELLO_VISUAL_FRAME_NAME_PREFIX,
  PreviewAuthorizationRegistry,
  attachElloVisualFrameGuard,
  registerElloPreviewProtocol,
} from './preview-protocol.js';
import { validateBrowserNavigationUrl } from './window-manager.js';

describe('preview-protocol (ello-preview:// & ello-visual frame guard)', () => {
  let rootDir: string;
  let outsideDir: string;

  beforeEach(() => {
    rootDir = mkdtempSync(path.join(tmpdir(), 'ello-preview-root-'));
    outsideDir = mkdtempSync(path.join(tmpdir(), 'ello-preview-outside-'));
  });

  afterEach(() => {
    rmSync(rootDir, { recursive: true, force: true });
    rmSync(outsideDir, { recursive: true, force: true });
  });

  it('keeps main browser strictly rejecting file: URLs', () => {
    expect(() => validateBrowserNavigationUrl('file:///etc/passwd')).toThrow(
      /Unsupported URL scheme/,
    );
    expect(() =>
      validateBrowserNavigationUrl('ello-preview://local/abc/index.html'),
    ).toThrow(/Unsupported URL scheme/);
    expect(validateBrowserNavigationUrl('http://localhost:5173/')).toBe(
      'http://localhost:5173/',
    );
  });

  it('authorizes workspace HTML file and serves it with strict no-exfil CSP headers', async () => {
    const htmlPath = path.join(rootDir, 'demo.html');
    writeFileSync(htmlPath, '<!doctype html><h1>Hello Ello</h1>', 'utf8');

    const registry = new PreviewAuthorizationRegistry();
    const auth = registry.authorizeFile({
      filePath: htmlPath,
      allowedRoot: rootDir,
    });

    expect(auth.partition).toBe(ELLO_PREVIEW_PARTITION);
    expect(auth.previewUrl.startsWith(`${ELLO_PREVIEW_SCHEME}://local/`)).toBe(
      true,
    );

    const res = registry.handleRequest(auth.previewUrl);
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toContain('text/html');
    expect(res.headers.get('content-security-policy')).toContain(
      "connect-src 'none'",
    );
    expect(res.headers.get('content-security-policy')).toContain(
      "form-action 'none'",
    );
    expect(res.headers.get('x-content-type-options')).toBe('nosniff');
    expect(await res.text()).toContain('Hello Ello');
  });

  it('rejects path traversal and symlink escape outside allowedRoot', () => {
    const secretFile = path.join(outsideDir, 'secret.html');
    writeFileSync(secretFile, '<h1>secret</h1>', 'utf8');

    const symlinkPath = path.join(rootDir, 'escape.html');
    symlinkSync(secretFile, symlinkPath);

    const registry = new PreviewAuthorizationRegistry();
    expect(() =>
      registry.authorizeFile({
        filePath: secretFile,
        allowedRoot: rootDir,
      }),
    ).toThrow(/outside allowed workspace root/);

    expect(() =>
      registry.authorizeFile({
        filePath: symlinkPath,
        allowedRoot: rootDir,
      }),
    ).toThrow(/outside allowed workspace root/);

    mkdirSync(path.join(rootDir, 'sub'));
    expect(() =>
      registry.authorizeFile({
        filePath: path.join(rootDir, 'sub'),
        allowedRoot: rootDir,
      }),
    ).toThrow(/regular file/);
  });

  it('enforces token expiration and revocation (fail-closed 403)', () => {
    let now = 1_000_000;
    const htmlPath = path.join(rootDir, 'report.html');
    writeFileSync(htmlPath, '<h1>Report</h1>', 'utf8');

    const registry = new PreviewAuthorizationRegistry({ now: () => now });
    const auth = registry.authorizeFile({
      filePath: htmlPath,
      allowedRoot: rootDir,
      ttlMs: 5_000,
    });

    expect(registry.handleRequest(auth.previewUrl).status).toBe(200);
    now += 6_000;
    expect(registry.handleRequest(auth.previewUrl).status).toBe(403);

    const auth2 = registry.authorizeFile({
      filePath: htmlPath,
      allowedRoot: rootDir,
    });
    expect(registry.revoke(auth2.token)).toBe(true);
    expect(registry.handleRequest(auth2.previewUrl).status).toBe(403);
    expect(
      registry.handleRequest('ello-preview://evil/tok/a.html').status,
    ).toBe(403);
  });

  it('registers ello-preview protocol on isolated ello-doc-preview partition and unhandles on dispose', () => {
    const handle = vi.fn();
    const unhandle = vi.fn();
    const sessionProtocol: ElectronProtocol = { handle, unhandle };
    const fromPartition = vi.fn((partition: string): ElectronSession => ({
      partition,
      protocol: sessionProtocol,
    }));

    const registry = new PreviewAuthorizationRegistry();
    const unregister = registerElloPreviewProtocol(
      { session: { fromPartition } },
      registry,
    );

    expect(fromPartition).toHaveBeenCalledWith(ELLO_PREVIEW_PARTITION);
    expect(handle).toHaveBeenCalledWith(
      ELLO_PREVIEW_SCHEME,
      expect.any(Function),
    );

    unregister();
    expect(unhandle).toHaveBeenCalledWith(ELLO_PREVIEW_SCHEME);
  });

  it('blocks secondary navigation inside ello-visual:* frames via will-frame-navigate', () => {
    const listeners = new Map<string, (...args: unknown[]) => void>();
    const webContents = {
      on: vi.fn((event: string, listener: (...args: unknown[]) => void) => {
        listeners.set(event, listener);
      }),
      removeListener: vi.fn((event: string) => {
        listeners.delete(event);
      }),
    };

    const detach = attachElloVisualFrameGuard(webContents);
    const handler = listeners.get('will-frame-navigate');
    expect(handler).toBeDefined();

    const preventVisual = vi.fn();
    handler?.({
      url: 'https://evil.example.com/',
      frame: { name: `${ELLO_VISUAL_FRAME_NAME_PREFIX}chan-1` },
      preventDefault: preventVisual,
    });
    expect(preventVisual).toHaveBeenCalledTimes(1);

    const preventNormal = vi.fn();
    handler?.({
      url: 'https://example.com/',
      frame: { name: 'other-frame' },
      preventDefault: preventNormal,
    });
    expect(preventNormal).not.toHaveBeenCalled();

    detach();
    expect(webContents.removeListener).toHaveBeenCalledWith(
      'will-frame-navigate',
      expect.any(Function),
    );
  });
});
