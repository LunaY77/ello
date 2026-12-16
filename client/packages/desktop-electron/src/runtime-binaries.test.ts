import path from 'node:path';

import { describe, expect, it } from 'vitest';

import {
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
    const customBin = path.join('/custom', 'ello-server');
    const stagedBin = path.join(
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
    const universalBin = path.join(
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
      path.join('/app.asar.unpacked', 'bin', 'darwin-arm64', 'ello-server'),
    );
    expect(candidates).toContain(universalBin);
    expect(candidates).toContain(
      path.join('/repo', 'dist', 'bin', 'darwin-arm64', 'ello-server'),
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

  it('resolves Windows .exe binaries from repo dist/bin/windows-amd64', () => {
    const distExe = path.join(
      'E:/code/ello',
      'dist',
      'bin',
      'windows-amd64',
      'ello.exe',
    );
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
});
