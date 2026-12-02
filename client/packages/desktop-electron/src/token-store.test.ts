import {
  chmodSync,
  mkdtempSync,
  mkdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it } from 'vitest';

import {
  DesktopTokenStore,
  MAX_TOKEN_BYTES,
  readLocalTokenFile,
  resolveLocalTokenPath,
  validateToken,
} from './token-store.js';

const tempDirs: string[] = [];

function createTempDir(prefix: string): string {
  const dir = mkdtempSync(path.join(tmpdir(), prefix));
  tempDirs.push(dir);
  return dir;
}

afterEach(() => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir) {
      rmSync(dir, { recursive: true, force: true });
    }
  }
});

describe('DesktopTokenStore & local token security', () => {
  it('validates tokens cleanly and rejects empty, CR/LF, and oversized tokens', () => {
    expect(validateToken('  abc123  ')).toBe('abc123');
    expect(() => validateToken('')).toThrow(/不合法/);
    expect(() => validateToken('   ')).toThrow(/不合法/);
    expect(() => validateToken('abc\ndef')).toThrow(/不合法/);
    expect(() => validateToken('abc\rdef')).toThrow(/不合法/);
    expect(() => validateToken('x'.repeat(MAX_TOKEN_BYTES + 1))).toThrow(
      /不合法/,
    );
  });

  it('resolves local token path prioritizing ELLO_HOME then ~/.ello', () => {
    expect(resolveLocalTokenPath('/custom/ello', '/Users/alice')).toBe(
      '/custom/ello/run/api.token',
    );
    expect(resolveLocalTokenPath('   ', '/Users/alice')).toBe(
      '/Users/alice/.ello/run/api.token',
    );
  });

  it('reads regular token file, strips trailing newline, and rejects missing/empty/oversized/non-UTF8/CR-LF', () => {
    const root = createTempDir('ello-tok-');
    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    const tokenPath = path.join(runDir, 'api.token');

    // 缺失文件
    expect(() => readLocalTokenFile(tokenPath)).toThrow(/读不到/);

    // 合法文件
    writeFileSync(tokenPath, 'local-secret-token-123\n', 'utf8');
    expect(readLocalTokenFile(tokenPath)).toBe('local-secret-token-123');

    // 空文件
    writeFileSync(tokenPath, '   \n', 'utf8');
    expect(() => readLocalTokenFile(tokenPath)).toThrow(/不是有效的 token/);

    // 内含换行
    writeFileSync(tokenPath, 'line1\nline2', 'utf8');
    expect(() => readLocalTokenFile(tokenPath)).toThrow(/不是有效的 token/);

    // 超出 4096 字节
    writeFileSync(tokenPath, 'a'.repeat(MAX_TOKEN_BYTES + 1), 'utf8');
    expect(() => readLocalTokenFile(tokenPath)).toThrow(/不是有效的 token/);

    // 非法 UTF-8
    writeFileSync(tokenPath, Buffer.from([0xff, 0xfe, 0xfd]));
    expect(() => readLocalTokenFile(tokenPath)).toThrow(/不是有效的 token/);
  });

  it('refuses symlink token file and symlink parent run directory', () => {
    const root = createTempDir('ello-symlink-');
    const realFile = path.join(root, 'real.token');
    writeFileSync(realFile, 'real-token-value', 'utf8');

    // 文件本身是符号链接
    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    const symlinkFile = path.join(runDir, 'api.token');
    symlinkSync(realFile, symlinkFile);
    expect(() => readLocalTokenFile(symlinkFile)).toThrow(/符号链接/);

    // 父目录是符号链接
    const realRunDir = path.join(root, 'real-run');
    mkdirSync(realRunDir, { recursive: true });
    writeFileSync(path.join(realRunDir, 'api.token'), 'token-in-real-run');
    const symlinkRunDir = path.join(root, 'link-run');
    symlinkSync(realRunDir, symlinkRunDir);
    expect(() =>
      readLocalTokenFile(path.join(symlinkRunDir, 'api.token')),
    ).toThrow(/符号链接/);
  });

  it('encrypts, persists with 0600, loads, and clears remote token via safeStorage', () => {
    const userDataDir = createTempDir('ello-remote-tok-');
    const store = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: (plain) => Buffer.from(`sealed:${plain}`, 'utf8'),
        decryptString: (buf) => {
          const text = buf.toString('utf8');
          if (!text.startsWith('sealed:')) {
            throw new Error('bad seal');
          }
          return text.slice('sealed:'.length);
        },
      },
    });

    expect(store.loadRemoteToken()).toBeNull();
    store.saveRemoteToken('remote-bearer-xyz');
    expect(store.loadRemoteToken()).toBe('remote-bearer-xyz');

    const storedPath = path.join(userDataDir, 'remote-token.enc');
    if (process.platform !== 'win32') {
      expect(statSync(storedPath).mode & 0o777).toBe(0o600);
    }

    // 清除后应返回 null
    store.clearRemoteToken();
    expect(store.loadRemoteToken()).toBeNull();

    // safeStorage 不可用时拒绝明文落盘
    const insecureStore = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => false,
        encryptString: (plain) => Buffer.from(plain),
        decryptString: (buf) => buf.toString('utf8'),
      },
    });
    expect(() => {
      insecureStore.saveRemoteToken('secret');
    }).toThrow(/加密|不可用/);

    chmodSync(userDataDir, 0o700);
  });
});
