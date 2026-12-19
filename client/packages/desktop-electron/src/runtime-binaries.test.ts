import path from 'node:path';

import { describe, expect, it } from 'vitest';

import {
  buildBundledServerEnv,
  formatBinaryFilename,
  listRuntimeBinaryCandidates,
  nodeArchToGoArch,
  nodePlatformToGoOS,
  resolveRuntimeBinary,
} from './runtime-binaries.js';

describe('runtime-binaries', () => {
  it('maps Node platform and arch identifiers to Go targets', () => {
    expect(nodePlatformToGoOS('win32')).toBe('windows');
    expect(nodePlatformToGoOS('darwin')).toBe('darwin');
    expect(nodePlatformToGoOS('linux')).toBe('linux');
    expect(nodeArchToGoArch('x64')).toBe('amd64');
    expect(nodeArchToGoArch('arm64')).toBe('arm64');
    expect(formatBinaryFilename('ello-server', 'win32')).toBe(
      'ello-server.exe',
    );
    expect(formatBinaryFilename('ello', 'darwin')).toBe('ello');
  });

  it('prefers explicit env override over staged and dist binaries', () => {
    const customBin = path.posix.join('/custom', 'ello-server');
    const stagedBin = path.posix.join(
      '/pkg',
      'resources',
      'bin',
      'linux-x64',
      'ello-server',
    );
    const resolved = resolveRuntimeBinary('ello-server', {
      platform: 'linux',
      arch: 'x64',
      env: { ELLO_SERVER_BIN: customBin },
      packageRoot: '/pkg',
      repoRoot: '/repo',
      fileExists: (candidate) =>
        candidate === customBin || candidate === stagedBin,
    });
    expect(resolved).toBe(customBin);
  });

  it('resolves Electron extraResources and universal macOS fallback cleanly', () => {
    const universalBin = path.posix.join(
      '/app.asar.unpacked',
      'bin',
      'darwin-universal',
      'ello-server',
    );
    const candidates = listRuntimeBinaryCandidates('ello-server', {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      resourcesPath: '/app.asar.unpacked',
      repoRoot: '/repo',
    });
    expect(candidates[0]).toBe(
      path.posix.join(
        '/app.asar.unpacked',
        'bin',
        'darwin-arm64',
        'ello-server',
      ),
    );
    expect(candidates).toContain(universalBin);
    expect(candidates).toContain(
      path.posix.join('/repo', 'dist', 'bin', 'darwin-arm64', 'ello-server'),
    );

    const resolved = resolveRuntimeBinary('ello-server', {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      resourcesPath: '/app.asar.unpacked',
      repoRoot: '/repo',
      fileExists: (candidate) => candidate === universalBin,
    });
    expect(resolved).toBe(universalBin);
  });

  it('resolves Windows .exe binaries from repo dist/bin/windows-amd64 with pure Windows separators', () => {
    const distExe = path.win32.join(
      'E:/code/ello',
      'dist',
      'bin',
      'windows-amd64',
      'ello.exe',
    );
    expect(distExe).toBe('E:\\code\\ello\\dist\\bin\\windows-amd64\\ello.exe');
    const resolved = resolveRuntimeBinary('ello', {
      platform: 'win32',
      arch: 'x64',
      env: {},
      repoRoot: 'E:/code/ello',
      fileExists: (candidate) => candidate === distExe,
    });
    expect(resolved).toBe(distExe);
  });

  it('returns null when no compiled binary exists', () => {
    expect(
      resolveRuntimeBinary('ello-server', {
        platform: 'linux',
        arch: 'x64',
        env: {},
        repoRoot: '/missing',
        fileExists: () => false,
      }),
    ).toBeNull();
  });

  describe('buildBundledServerEnv', () => {
    it('prepends bundled ello bin dir to POSIX PATH with deduplication, sets ELLO_CLI_BIN, and preserves input env', () => {
      const bundledDir = path.posix.join(
        '/pkg',
        'resources',
        'bin',
        'darwin-arm64',
      );
      const bundledCli = path.posix.join(bundledDir, 'ello');
      const inputEnv: NodeJS.ProcessEnv = {
        PATH: `/usr/local/bin:${bundledDir}/:/usr/bin`,
        KEEP_ME: '1',
      };

      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: inputEnv,
        packageRoot: '/pkg',
        overrides: {
          ELLO_HOME: '/tmp/ello-home',
        },
        fileExists: (candidate) => candidate === bundledCli,
      });

      expect(env.ELLO_CLI_BIN).toBe(bundledCli);
      expect(env.PATH).toBe(`${bundledDir}:/usr/local/bin:/usr/bin`);
      expect(env.ELLO_HOME).toBe('/tmp/ello-home');
      expect(env.KEEP_ME).toBe('1');
      // Never mutates caller's env object
      expect(inputEnv.ELLO_CLI_BIN).toBeUndefined();
      expect(inputEnv.PATH).toBe(`/usr/local/bin:${bundledDir}/:/usr/bin`);
    });

    it('resolves Windows packageRoot bundled ello without mixed slashes on any host OS', () => {
      const expectedDir = 'C:\\Ello\\resources\\bin\\win32-x64';
      const expectedCli = `${expectedDir}\\ello.exe`;

      const env = buildBundledServerEnv({
        platform: 'win32',
        arch: 'x64',
        env: { Path: 'C:\\Windows\\System32' },
        packageRoot: 'C:\\Ello',
        fileExists: (candidate) => candidate === expectedCli,
      });

      expect(env.ELLO_CLI_BIN).toBe(expectedCli);
      expect(env.Path).toBe(`${expectedDir};C:\\Windows\\System32`);
      expect(env.ELLO_CLI_BIN).not.toContain('/');
      expect(env.Path).not.toContain('/');
    });

    it('falls back to sibling ello next to serverBinPath, and prepends server dir even if ello is absent', () => {
      const serverDir = '/opt/ello/bin';
      const serverBin = `${serverDir}/ello-server`;
      const siblingCli = `${serverDir}/ello`;

      const withSibling = buildBundledServerEnv({
        platform: 'linux',
        arch: 'x64',
        env: { PATH: '/usr/bin' },
        serverBinPath: serverBin,
        fileExists: (candidate) =>
          candidate === serverBin || candidate === siblingCli,
      });
      expect(withSibling.ELLO_CLI_BIN).toBe(siblingCli);
      expect(withSibling.PATH).toBe(`${serverDir}:/usr/bin`);

      const withoutCli = buildBundledServerEnv({
        platform: 'linux',
        arch: 'x64',
        env: { PATH: '/usr/bin' },
        serverBinPath: serverBin,
        fileExists: (candidate) => candidate === serverBin,
      });
      expect(withoutCli.ELLO_CLI_BIN).toBeUndefined();
      expect(withoutCli.PATH).toBe(`${serverDir}:/usr/bin`);
    });

    it('handles Windows Path/PATH casing, semicolon delimiter, and case-insensitive deduplication', () => {
      const serverDir = 'C:\\Ello\\resources\\bin\\win32-x64';
      const serverExe = `${serverDir}\\ello-server.exe`;
      const cliExe = `${serverDir}\\ello.exe`;

      const env = buildBundledServerEnv({
        platform: 'win32',
        arch: 'x64',
        env: {
          Path: 'C:\\Windows\\System32;c:\\ello\\resources\\bin\\win32-x64\\',
          PATH: 'C:\\Tools',
        },
        serverBinPath: serverExe,
        fileExists: (candidate) =>
          candidate === serverExe || candidate === cliExe,
      });

      expect(env.ELLO_CLI_BIN).toBe(cliExe);
      expect(env.Path).toBe(`${serverDir};C:\\Windows\\System32;C:\\Tools`);
      expect(Object.prototype.hasOwnProperty.call(env, 'PATH')).toBe(false);
    });

    it('leaves PATH and ELLO_CLI_BIN untouched when no bundled binary exists', () => {
      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: { PATH: '/usr/bin' },
        packageRoot: '/missing',
        repoRoot: '/missing',
        serverBinPath: '/missing/ello-server',
        fileExists: () => false,
      });

      expect(env.PATH).toBe('/usr/bin');
      expect(env.ELLO_CLI_BIN).toBeUndefined();
    });

    it('initializes PATH cleanly when base env has no PATH key', () => {
      const serverBin = '/bundled/bin/ello-server';
      const cliBin = '/bundled/bin/ello';
      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: {},
        serverBinPath: serverBin,
        fileExists: (candidate) => candidate === cliBin,
      });

      expect(env.PATH).toBe('/bundled/bin');
      expect(env.ELLO_CLI_BIN).toBe(cliBin);
    });
  });
});
