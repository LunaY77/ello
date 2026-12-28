'use strict';

const { execFileSync } = require('node:child_process');
const { chmodSync, existsSync, statSync } = require('node:fs');
const path = require('node:path');

const ARCH_NAMES = {
  1: 'x64',
  3: 'arm64',
  4: 'universal',
};

function resolveNodePlatform(electronPlatformName) {
  switch (electronPlatformName) {
    case 'darwin':
    case 'mas':
      return 'darwin';
    case 'win32':
      return 'win32';
    default:
      return 'linux';
  }
}

/**
 * electron-builder `afterPack` hook:
 * 1. Verifies bundled `ello-server` and `ello` exist under `Resources/bin/<platform>-<arch>/`,
 *    enforces `0755` permissions on Unix, and asserts `ello-node` is absent.
 * 2. When packaging on macOS without a formal `CSC_LINK` certificate, applies explicit
 *    Apple Silicon ad-hoc signing (`codesign --force --deep -s -`) across the embedded
 *    Go binaries and the outer `Ello.app` bundle.
 */
exports.default = async function afterPack(context) {
  const { appOutDir, electronPlatformName, arch, packager } = context;
  const nodePlatform = resolveNodePlatform(electronPlatformName);
  const archName = ARCH_NAMES[arch] || process.arch;
  const appName = packager.appInfo.productFilename;

  const resourcesDir =
    nodePlatform === 'darwin'
      ? path.join(appOutDir, `${appName}.app`, 'Contents', 'Resources')
      : path.join(appOutDir, 'resources');

  const binDir = path.join(resourcesDir, 'bin', `${nodePlatform}-${archName}`);
  const ext = nodePlatform === 'win32' ? '.exe' : '';
  const serverBin = path.join(binDir, `ello-server${ext}`);
  const cliBin = path.join(binDir, `ello${ext}`);
  const forbiddenNodeBin = path.join(binDir, `ello-node${ext}`);

  if (existsSync(forbiddenNodeBin)) {
    throw new Error(
      `[after-pack] Forbidden ello-node binary detected in desktop resources: ${forbiddenNodeBin}`,
    );
  }
  for (const requiredBin of [serverBin, cliBin]) {
    if (!existsSync(requiredBin) || !statSync(requiredBin).isFile()) {
      throw new Error(
        `[after-pack] Missing required bundled Go binary: ${requiredBin} (run 'bash server/script/build.sh --dual-binary --stage-electron' for ${nodePlatform}/${archName} before packaging)`,
      );
    }
    if (nodePlatform !== 'win32') {
      chmodSync(requiredBin, 0o755);
    }
  }

  if (
    nodePlatform === 'darwin' &&
    process.platform === 'darwin' &&
    !process.env.CSC_LINK?.trim()
  ) {
    const appBundlePath = path.join(appOutDir, `${appName}.app`);
    execFileSync('codesign', ['--force', '-s', '-', serverBin], {
      stdio: 'inherit',
    });
    execFileSync('codesign', ['--force', '-s', '-', cliBin], {
      stdio: 'inherit',
    });
    execFileSync('codesign', ['--force', '--deep', '-s', '-', appBundlePath], {
      stdio: 'inherit',
    });
    console.info(
      `[after-pack] Applied ad-hoc signature to ${appBundlePath} and bundled Go binaries`,
    );
  }
};
