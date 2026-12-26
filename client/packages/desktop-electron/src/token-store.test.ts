import {
  chmodSync,
  existsSync,
  mkdtempSync,
  mkdirSync,
  readFileSync,
  rmdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it } from 'vitest';

import {
  DEFAULT_LOCAL_API_PORT,
  DesktopTokenStore,
  LEGACY_REMOTE_PROFILE_ID,
  MAX_TOKEN_BYTES,
  parseServerDiscoveryJson,
  readLocalApiPort,
  readLocalServerDiscovery,
  readLocalTokenFile,
  resolveLocalTokenPath,
  resolveServerDiscoveryPath,
  validateProfileId,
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

function tryCreateFileSymlink(target: string, linkPath: string): boolean {
  try {
    symlinkSync(target, linkPath);
    return true;
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (
      process.platform === 'win32' &&
      (code === 'EPERM' || code === 'EACCES')
    ) {
      return false;
    }
    throw err;
  }
}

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

  it('resolves local token path prioritizing <ELLO_HOME>/api.token then ~/.ello/api.token', () => {
    expect(resolveLocalTokenPath('/custom/ello', '/Users/alice')).toBe(
      path.join('/custom/ello', 'api.token'),
    );
    expect(resolveLocalTokenPath('   ', '/Users/alice')).toBe(
      path.join('/Users/alice', '.ello', 'api.token'),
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

  it('prioritizes $ELLO_HOME/api.token over stale run/api.token and falls back to run/api.token only when direct api.token is absent', () => {
    const root = createTempDir('ello-direct-tok-');
    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    writeFileSync(
      path.join(runDir, 'api.token'),
      'stale-run-token-999\n',
      'utf8',
    );
    const store = new DesktopTokenStore({
      userDataDir: createTempDir('ello-ud-'),
      elloHome: root,
    });
    // Only run/api.token present -> compatible fallback works.
    expect(store.readLocalToken()).toBe('stale-run-token-999');

    // Both api.token and run/api.token present -> <elloHome>/api.token strictly wins.
    writeFileSync(
      path.join(root, 'api.token'),
      'go-server-token-456\n',
      'utf8',
    );
    expect(store.readLocalToken()).toBe('go-server-token-456');
  });

  it('refuses symlink token file and symlink parent run directory', () => {
    const root = createTempDir('ello-symlink-');
    const realFile = path.join(root, 'real.token');
    writeFileSync(realFile, 'real-token-value', 'utf8');

    // 文件本身是符号链接（无 SeCreateSymbolicLinkPrivilege 的 Windows 跳过文件符号链接断言）
    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    const symlinkFile = path.join(runDir, 'api.token');
    if (tryCreateFileSymlink(realFile, symlinkFile)) {
      expect(() => readLocalTokenFile(symlinkFile)).toThrow(/符号链接/);
    }

    // 父目录是符号链接（Windows 下使用 junction，无需管理员权限也可执行真实拦截校验）
    const realRunDir = path.join(root, 'real-run');
    mkdirSync(realRunDir, { recursive: true });
    writeFileSync(path.join(realRunDir, 'api.token'), 'token-in-real-run');
    const symlinkRunDir = path.join(root, 'link-run');
    symlinkSync(
      realRunDir,
      symlinkRunDir,
      process.platform === 'win32' ? 'junction' : undefined,
    );
    expect(() =>
      readLocalTokenFile(path.join(symlinkRunDir, 'api.token')),
    ).toThrow(/符号链接/);
  });

  it('refuses symlink $ELLO_HOME/run when direct api.token is absent, and never falls back when direct api.token is a symlink', () => {
    const root = createTempDir('ello-run-symlink-');
    const externalRun = createTempDir('ello-ext-run-');
    writeFileSync(
      path.join(externalRun, 'api.token'),
      'external-token\n',
      'utf8',
    );
    symlinkSync(
      externalRun,
      path.join(root, 'run'),
      process.platform === 'win32' ? 'junction' : undefined,
    );

    const store = new DesktopTokenStore({
      userDataDir: createTempDir('ello-ud-'),
      elloHome: root,
    });
    expect(() => store.readLocalToken()).toThrow(/符号链接/);

    // Direct api.token symlink must fail even when a valid run/api.token exists.
    const root2 = createTempDir('ello-direct-link-no-fallback-');
    mkdirSync(path.join(root2, 'run'), { recursive: true });
    writeFileSync(
      path.join(root2, 'run', 'api.token'),
      'valid-run-token\n',
      'utf8',
    );
    const outsideFile = path.join(
      createTempDir('ello-ext-tok-'),
      'secret.token',
    );
    writeFileSync(outsideFile, 'outside-secret\n', 'utf8');
    if (tryCreateFileSymlink(outsideFile, path.join(root2, 'api.token'))) {
      const store2 = new DesktopTokenStore({
        userDataDir: createTempDir('ello-ud-'),
        elloHome: root2,
      });
      expect(() => store2.readLocalToken()).toThrow(/符号链接/);
    }
  });

  it('refuses symlink $ELLO_HOME/api.token when run/api.token is absent', () => {
    const root = createTempDir('ello-direct-symlink-');
    const outsideFile = path.join(
      createTempDir('ello-ext-file-'),
      'real.token',
    );
    writeFileSync(outsideFile, 'outside-secret-token\n', 'utf8');

    // 文件符号链接场景（无 SeCreateSymbolicLinkPrivilege 的 Windows 跳过文件符号链接断言）
    if (tryCreateFileSymlink(outsideFile, path.join(root, 'api.token'))) {
      const store = new DesktopTokenStore({
        userDataDir: createTempDir('ello-ud-'),
        elloHome: root,
      });
      expect(() => store.readLocalToken()).toThrow(/符号链接/);
    }

    // 父目录 $ELLO_HOME 为符号链接/junction 场景（Windows 无需管理员权限亦可验证拒绝读取）
    const realHome = createTempDir('ello-real-home-');
    writeFileSync(
      path.join(realHome, 'api.token'),
      'real-home-token\n',
      'utf8',
    );
    const linkHome = path.join(createTempDir('ello-link-wrap-'), 'home-link');
    symlinkSync(
      realHome,
      linkHome,
      process.platform === 'win32' ? 'junction' : undefined,
    );
    const linkedStore = new DesktopTokenStore({
      userDataDir: createTempDir('ello-ud-'),
      elloHome: linkHome,
    });
    expect(() => linkedStore.readLocalToken()).toThrow(/符号链接/);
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

    // 远端 token 文件不存在时不应触发 safeStorage 报错
    expect(insecureStore.loadRemoteToken()).toBeNull();

    // encryptString 拒绝时返回友好错误，不暴露底层原始异常
    const deniedStore = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: () => {
          throw new Error('OSStatus -25293 Keychain denied');
        },
        decryptString: () => '',
      },
    });
    expect(() => {
      deniedStore.saveRemoteToken('secret');
    }).toThrow(/钥匙串|安全加密存储/);

    chmodSync(userDataDir, 0o700);
  });

  it('discovers live local server endpoint from $ELLO_HOME/run/server.json and defaults to 18421', () => {
    expect(DEFAULT_LOCAL_API_PORT).toBe(18421);
    expect(resolveServerDiscoveryPath('/custom/ello', '/Users/alice')).toBe(
      path.join('/custom/ello', 'run', 'server.json'),
    );
    expect(resolveServerDiscoveryPath('   ', '/Users/alice')).toBe(
      path.join('/Users/alice', '.ello', 'run', 'server.json'),
    );

    expect(
      parseServerDiscoveryJson(
        JSON.stringify({
          url: 'http://127.0.0.1:19421',
          pid: 4242,
          started_at: '2026-12-20T01:00:00Z',
        }),
      ),
    ).toEqual({
      url: 'http://127.0.0.1:19421',
      port: 19421,
      pid: 4242,
      startedAt: '2026-12-20T01:00:00Z',
    });

    // 严拒非回环地址、内嵌凭据、查询参数、子路径或非法 PID
    expect(
      parseServerDiscoveryJson(
        JSON.stringify({ url: 'https://evil.example.com:18421', pid: 4242 }),
      ),
    ).toBeNull();
    expect(
      parseServerDiscoveryJson(
        JSON.stringify({ url: 'http://user:pw@127.0.0.1:18421', pid: 4242 }),
      ),
    ).toBeNull();
    expect(
      parseServerDiscoveryJson(
        JSON.stringify({ url: 'http://127.0.0.1:18421/sub', pid: 4242 }),
      ),
    ).toBeNull();
    expect(
      parseServerDiscoveryJson(
        JSON.stringify({ url: 'http://127.0.0.1:18421', pid: 0 }),
      ),
    ).toBeNull();

    const root = createTempDir('ello-disc-');
    // 缺失 run/server.json 时统一回退 18421（即使残留旧 config.toml 亦彻底忽略）
    writeFileSync(
      path.join(root, 'config.toml'),
      '[api]\nport = 8765\n',
      'utf8',
    );
    expect(readLocalServerDiscovery({ elloHome: root })).toBeNull();
    expect(readLocalApiPort({ elloHome: root })).toBe(18421);

    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    const discFile = path.join(runDir, 'server.json');
    writeFileSync(
      discFile,
      JSON.stringify({
        url: 'http://127.0.0.1:19234',
        pid: process.pid,
        started_at: '2026-12-20T02:00:00Z',
      }),
      'utf8',
    );

    // PID 存活时返回真实发现地址与端口
    expect(readLocalServerDiscovery({ elloHome: root })?.url).toBe(
      'http://127.0.0.1:19234',
    );
    expect(readLocalApiPort({ elloHome: root })).toBe(19234);

    // PID 已死亡时忽略陈旧 server.json 并回退 18421
    expect(
      readLocalServerDiscovery({ elloHome: root, isPidAlive: () => false }),
    ).toBeNull();
    expect(readLocalApiPort({ elloHome: root, isPidAlive: () => false })).toBe(
      18421,
    );

    // 符号链接 server.json 或符号链接/junction run 目录一律拒绝并回退 18421
    const linkHome = createTempDir('ello-disc-link-');
    mkdirSync(path.join(linkHome, 'run'), { recursive: true });
    if (
      tryCreateFileSymlink(discFile, path.join(linkHome, 'run', 'server.json'))
    ) {
      expect(readLocalServerDiscovery({ elloHome: linkHome })).toBeNull();
      expect(readLocalApiPort({ elloHome: linkHome })).toBe(18421);
    }

    const junctionHome = createTempDir('ello-disc-junc-');
    symlinkSync(
      runDir,
      path.join(junctionHome, 'run'),
      process.platform === 'win32' ? 'junction' : undefined,
    );
    expect(readLocalServerDiscovery({ elloHome: junctionHome })).toBeNull();
    expect(readLocalApiPort({ elloHome: junctionHome })).toBe(18421);
  });

  it('isolates per-profile safeStorage tokens, supports legacy migration fallback, and blocks path traversal profileIds', () => {
    const userDataDir = createTempDir('ello-multi-host-');
    const store = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: (plain) => Buffer.from(`sealed:${plain}`, 'utf8'),
        decryptString: (buf) => {
          const text = buf.toString('utf8');
          if (!text.startsWith('sealed:')) throw new Error('bad seal');
          return text.slice('sealed:'.length);
        },
      },
    });

    // 非法 profileId（穿越、反斜杠、Windows ADS、空串）必须严格拒绝
    for (const badId of [
      '',
      '../escape',
      'a/b',
      'a\\b',
      'prof:stream',
      'prof.enc',
      'a'.repeat(97),
    ]) {
      expect(() => validateProfileId(badId)).toThrow(/profileId/);
      expect(() => {
        store.saveRemoteToken('tok', badId);
      }).toThrow(/profileId/);
    }

    // 遗留单连接兼容：仅 LEGACY_REMOTE_PROFILE_ID 可回退读取旧 remote-token.enc，其它新主机严禁串用
    store.saveRemoteToken('legacy-single-token');
    expect(store.loadRemoteToken(LEGACY_REMOTE_PROFILE_ID)).toBe(
      'legacy-single-token',
    );
    expect(store.loadRemoteToken('host_prof_brand_new')).toBeNull();

    // 多主机独立隔离存储：吊销/清理主机 A 绝不影响主机 B
    store.saveRemoteToken('token-host-a', 'host_prof_a');
    store.saveRemoteToken('token-host-b', 'host_prof_b');
    expect(store.loadRemoteToken('host_prof_a')).toBe('token-host-a');
    expect(store.loadRemoteToken('host_prof_b')).toBe('token-host-b');

    store.clearRemoteToken('host_prof_a');
    expect(store.loadRemoteToken('host_prof_a')).toBeNull();
    expect(store.loadRemoteToken('host_prof_b')).toBe('token-host-b');
  });

  it('rejects Windows reserved device names and leading/trailing whitespace in profileId, and refuses clearRemoteToken across NTFS Junction/symlink', () => {
    // 1. 拒绝前导/尾部空白（禁止静默 trim）与末尾点号
    for (const badWhitespaceOrDot of [
      'host_a ',
      ' host_a',
      ' host_a ',
      '\thost_a',
      'host_a\n',
      'host_a.',
    ]) {
      expect(() => validateProfileId(badWhitespaceOrDot)).toThrow(/profileId/);
    }

    // 2. 拒绝 Windows 保留设备名（大小写不敏感）
    for (const reserved of [
      'CON',
      'con',
      'PRN',
      'Aux',
      'NUL',
      'nul',
      'COM1',
      'com9',
      'LPT1',
      'lpt9',
      'CON.txt',
    ]) {
      expect(() => validateProfileId(reserved)).toThrow(/profileId/);
    }

    // 3. Windows NTFS Directory Junction / POSIX symlink 下 clearRemoteToken 严禁删除外部目录文件
    const userDataDir = createTempDir('ello-junction-user-');
    const victimDir = createTempDir('ello-junction-victim-');
    const victimFile = path.join(victimDir, 'target.enc');
    writeFileSync(victimFile, 'external-protected-file', 'utf8');

    const store = new DesktopTokenStore({
      userDataDir,
      safeStorage: {
        isEncryptionAvailable: () => true,
        encryptString: (plain) => Buffer.from(`sealed:${plain}`, 'utf8'),
        decryptString: (buf) => buf.toString('utf8').slice('sealed:'.length),
      },
    });

    symlinkSync(
      victimDir,
      store.profileTokensDir,
      process.platform === 'win32' ? 'junction' : undefined,
    );
    try {
      expect(() => {
        store.clearRemoteToken('target');
      }).toThrow(/符号链接|越界/);
      expect(existsSync(victimFile)).toBe(true);
      expect(readFileSync(victimFile, 'utf8')).toBe('external-protected-file');
    } finally {
      // 仅移除目录连接点本身，绝不递归触碰目标目录
      if (process.platform === 'win32') {
        rmdirSync(store.profileTokensDir);
      } else {
        rmSync(store.profileTokensDir, { force: true });
      }
    }
  });

  it('caches readLocalToken by (dev, ino, mtimeMs, size) and invalidates fail-closed on modification, chmod, deletion, symlink replacement, or primary token promotion', () => {
    const root = createTempDir('ello-tok-cache-');
    const runDir = path.join(root, 'run');
    mkdirSync(runDir, { recursive: true });
    const primaryPath = path.join(root, 'api.token');
    const fallbackPath = path.join(runDir, 'api.token');

    const diskReads: string[] = [];
    const store = new DesktopTokenStore({
      userDataDir: createTempDir('ello-ud-'),
      elloHome: root,
      onLocalTokenDiskRead: (readPath) => {
        diskReads.push(readPath);
      },
    });

    // 1. 回退读取 run/api.token 后重复调用命中缓存，零重复磁盘打开读取
    writeFileSync(fallbackPath, 'fallback-token-01\n', 'utf8');
    expect(store.readLocalToken()).toBe('fallback-token-01');
    expect(store.readLocalToken()).toBe('fallback-token-01');
    expect(store.readLocalToken()).toBe('fallback-token-01');
    expect(diskReads).toEqual([fallbackPath]);

    // 2. 创建高优 $ELLO_HOME/api.token 后立即失效回退缓存并读取主 token
    writeFileSync(primaryPath, 'primary-token-alpha\n', 'utf8');
    expect(store.readLocalToken()).toBe('primary-token-alpha');
    expect(store.readLocalToken()).toBe('primary-token-alpha');
    expect(diskReads).toEqual([fallbackPath, primaryPath]);

    // 3. 文件大小/内容变化时立即重读
    writeFileSync(primaryPath, 'primary-token-beta-rotated\n', 'utf8');
    expect(store.readLocalToken()).toBe('primary-token-beta-rotated');
    expect(diskReads).toHaveLength(3);

    // 4. POSIX 权限变化（mode/ctimeMs 变化）立即失效并复核重读
    if (process.platform !== 'win32') {
      chmodSync(primaryPath, 0o600);
      expect(store.readLocalToken()).toBe('primary-token-beta-rotated');
      expect(diskReads).toHaveLength(4);
      // 权限未再变动时继续命中缓存
      expect(store.readLocalToken()).toBe('primary-token-beta-rotated');
      expect(diskReads).toHaveLength(4);
    }

    // 5. 替换为符号链接后 fail-closed 立即拒绝，绝不返回旧缓存
    const outsideToken = path.join(
      createTempDir('ello-outside-tok-'),
      'secret.token',
    );
    writeFileSync(outsideToken, 'outside-secret\n', 'utf8');
    rmSync(primaryPath);
    if (tryCreateFileSymlink(outsideToken, primaryPath)) {
      expect(() => store.readLocalToken()).toThrow(/符号链接/);
      rmSync(primaryPath);
    }

    // 6. 两个 token 文件均被删除后 fail-closed 立即报错，绝不继续吐出旧缓存
    rmSync(fallbackPath);
    expect(() => store.readLocalToken()).toThrow(/读不到/);
  });
});
