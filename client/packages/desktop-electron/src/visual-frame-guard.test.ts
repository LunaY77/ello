import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  createMockElectronRuntime,
  createMockWebContents,
} from './test-helpers.js';
import {
  ELLO_VISUAL_FRAME_NAME_PREFIX,
  attachElloVisualFrameGuard,
} from './visual-frame-guard.js';
import {
  WindowManager,
  normalizeAllowedLocalRoot,
  validateBrowserNavigationUrl,
} from './window-manager.js';

describe('visual-frame-guard & WebContentsView file:// security fence', () => {
  let rootDir: string;
  let outsideDir: string;
  let fakeHomeDir: string;

  beforeEach(() => {
    rootDir = mkdtempSync(path.join(tmpdir(), 'ello-file-fence-root-'));
    outsideDir = mkdtempSync(path.join(tmpdir(), 'ello-file-fence-out-'));
    fakeHomeDir = mkdtempSync(path.join(tmpdir(), 'ello-file-fence-home-'));
  });

  afterEach(() => {
    rmSync(rootDir, { recursive: true, force: true });
    rmSync(outsideDir, { recursive: true, force: true });
    rmSync(fakeHomeDir, { recursive: true, force: true });
  });

  it('intercepts will-frame-navigate only for ello-visual:* frames and detaches cleanly', () => {
    const wc = createMockWebContents();
    const detach = attachElloVisualFrameGuard(wc);

    const visualPrevent = vi.fn();
    wc.emit('will-frame-navigate', {
      frame: { name: `${ELLO_VISUAL_FRAME_NAME_PREFIX}chan1` },
      url: 'https://evil.example',
      preventDefault: visualPrevent,
    });
    expect(visualPrevent).toHaveBeenCalledTimes(1);

    const normalPrevent = vi.fn();
    wc.emit('will-frame-navigate', {
      frame: { name: 'other-frame' },
      url: 'https://example.com',
      preventDefault: normalPrevent,
    });
    expect(normalPrevent).not.toHaveBeenCalled();

    detach();
    const afterDetachPrevent = vi.fn();
    wc.emit('will-frame-navigate', {
      frame: { name: `${ELLO_VISUAL_FRAME_NAME_PREFIX}chan1` },
      url: 'https://evil.example',
      preventDefault: afterDetachPrevent,
    });
    expect(afterDetachPrevent).not.toHaveBeenCalled();
  });

  it('rejects sensitive roots (~/.ello, ~/.ssh, ~/.aws, home root) and rejects ello-preview:// scheme', () => {
    const elloDir = path.join(fakeHomeDir, '.ello');
    const sshDir = path.join(fakeHomeDir, '.ssh');
    const awsDir = path.join(fakeHomeDir, '.aws');
    mkdirSync(elloDir, { recursive: true });
    mkdirSync(sshDir, { recursive: true });
    mkdirSync(awsDir, { recursive: true });

    expect(() => normalizeAllowedLocalRoot(elloDir, fakeHomeDir)).toThrow(
      /sensitive local directory/i,
    );
    expect(() => normalizeAllowedLocalRoot(sshDir, fakeHomeDir)).toThrow(
      /sensitive local directory/i,
    );
    expect(() => normalizeAllowedLocalRoot(awsDir, fakeHomeDir)).toThrow(
      /sensitive local directory/i,
    );
    expect(() => normalizeAllowedLocalRoot(fakeHomeDir, fakeHomeDir)).toThrow(
      /sensitive local directory/i,
    );
    expect(() =>
      validateBrowserNavigationUrl('ello-preview://local/tok/index.html'),
    ).toThrow(/Unsupported URL scheme/i);
  });

  it('blocks file:// xhr, out-of-root file:// subresources, symlink escapes, and http(s) -> file:// navigation', async () => {
    const indexHtml = path.join(rootDir, 'index.html');
    const styleCss = path.join(rootDir, 'style.css');
    const outsideSecret = path.join(outsideDir, 'secret.txt');
    const symlinkEscape = path.join(rootDir, 'escape.txt');
    const junctionEscapeDir = path.join(rootDir, 'linked-out');
    writeFileSync(indexHtml, '<!doctype html><h1>Root</h1>', 'utf8');
    writeFileSync(styleCss, 'body { color: black; }', 'utf8');
    writeFileSync(outsideSecret, 'TOP_SECRET', 'utf8');
    // Windows 下无需管理员权限即可通过目录 junction 实测真实路径逃逸拦截
    symlinkSync(
      outsideDir,
      junctionEscapeDir,
      process.platform === 'win32' ? 'junction' : undefined,
    );
    let hasSymlinkEscape = false;
    try {
      symlinkSync(outsideSecret, symlinkEscape);
      hasSymlinkEscape = true;
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (
        process.platform !== 'win32' ||
        (code !== 'EPERM' && code !== 'EACCES')
      ) {
        throw err;
      }
    }

    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime, {
      homeDirectory: fakeHomeDir,
    });
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const indexUrl = pathToFileURL(indexHtml).toString();
    const cssUrl = pathToFileURL(styleCss).toString();
    const outsideUrl = pathToFileURL(outsideSecret).toString();
    const symlinkUrl = pathToFileURL(symlinkEscape).toString();
    const junctionSecretUrl = pathToFileURL(
      path.join(junctionEscapeDir, 'secret.txt'),
    ).toString();

    await manager.createTab({
      browserTabId: 'btab_fence1',
      profileId: 'default',
      url: indexUrl,
      allowedLocalRoot: rootDir,
    });

    const wc = mock.createdViews[0]?.webContents;
    const guard = mock.beforeRequestListeners.get(
      'persist:ello-profile-default',
    );
    expect(wc).toBeDefined();
    expect(guard).toBeDefined();
    if (!wc || !guard) return;

    const checkRequest = (url: string, resourceType: string): boolean => {
      let cancelled = false;
      guard({ url, resourceType, webContentsId: wc.id }, (res) => {
        cancelled = Boolean(res.cancel);
      });
      return cancelled;
    };

    // (a) 允许同一工作区围栏内的主文档与样式子资源
    expect(checkRequest(indexUrl, 'mainFrame')).toBe(false);
    expect(checkRequest(cssUrl, 'stylesheet')).toBe(false);

    // (b) 强制拦截 file:// 的 XHR/fetch 请求（即便在工作区内也不允许脚本静默读盘）
    expect(checkRequest(cssUrl, 'xhr')).toBe(true);

    // (c) 强制拦截越出 allowedLocalRoot 的 file://（含大小写变体 FILE://）请求及符号链接逃逸
    expect(checkRequest(outsideUrl, 'subFrame')).toBe(true);
    expect(
      checkRequest(outsideUrl.replace(/^file:\/\//, 'FILE://'), 'subFrame'),
    ).toBe(true);
    expect(checkRequest(cssUrl.replace(/^file:\/\//, 'FILE://'), 'xhr')).toBe(
      true,
    );
    expect(checkRequest(junctionSecretUrl, 'script')).toBe(true);
    if (hasSymlinkEscape) {
      expect(checkRequest(symlinkUrl, 'script')).toBe(true);
    }

    // (d) 在 will-navigate 阻止 http(s):// 跳转到 file://（含大小写变体 FILE://）
    await manager.navigate('btab_fence1', 'https://example.com/page');
    const preventHttpToFile = vi.fn();
    wc.emit('will-navigate', { preventDefault: preventHttpToFile }, indexUrl);
    expect(preventHttpToFile).toHaveBeenCalledTimes(1);
    const preventHttpToUpperFile = vi.fn();
    wc.emit(
      'will-navigate',
      { preventDefault: preventHttpToUpperFile },
      indexUrl.replace(/^file:\/\//, 'FILE://'),
    );
    expect(preventHttpToUpperFile).toHaveBeenCalledTimes(1);

    // (e) 在 file:// 页面下，允许同围栏内跳转，但阻止越出围栏的 file:// 跳转
    await manager.navigate('btab_fence1', indexUrl, rootDir);
    const preventInRoot = vi.fn();
    wc.emit('will-navigate', { preventDefault: preventInRoot }, indexUrl);
    expect(preventInRoot).not.toHaveBeenCalled();

    const preventOutOfRoot = vi.fn();
    wc.emit('will-navigate', { preventDefault: preventOutOfRoot }, outsideUrl);
    expect(preventOutOfRoot).toHaveBeenCalledTimes(1);

    manager.disposeAllTabs();
  });
});
