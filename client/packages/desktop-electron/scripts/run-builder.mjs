/**
 * Wrapper around `electron-builder` that:
 * 1. Prepares the clean `.pack-stage` application bundle (`stage-electron-app.mjs`);
 * 2. Resolves target-platform signing configuration without cross-platform interference:
 *    - macOS: disables identity auto-discovery and sets `-c.mac.identity=null` only when `CSC_LINK`
 *      is unset (letting `scripts/after-pack.cjs` apply deterministic ad-hoc signing); enables
 *      Apple notarization when `CSC_LINK` + `APPLE_API_KEY` + `APPLE_API_KEY_ID` + `APPLE_API_ISSUER`
 *      are present, automatically materializing PEM/Base64 `APPLE_API_KEY` secrets into a `0600`
 *      temporary `.p8` file required by `xcrun notarytool` / `@electron/notarize` and securely
 *      erasing it in `finally`.
 *    - Windows: honors `WIN_CSC_LINK` (or `CSC_LINK`) for Authenticode signing and disables
 *      identity auto-discovery only when neither credential is configured.
 *    - Linux: leaves signing env untouched and never appends macOS flags.
 */
import { spawnSync } from 'node:child_process';
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { prepareElectronPackStage } from './stage-electron-app.mjs';

const PEM_BEGIN_MARKER = '-----BEGIN';
const PEM_END_MARKER = 'PRIVATE KEY-----';

/**
 * Resolve the effective packaging target platform from CLI flags (falling back to host OS).
 *
 * @param {readonly string[]} userArgs
 * @param {NodeJS.Platform} [hostPlatform]
 * @returns {'darwin' | 'win32' | 'linux'}
 */
export function resolveBuilderTargetPlatform(
  userArgs,
  hostPlatform = process.platform,
) {
  for (const arg of userArgs) {
    if (arg === '--win' || arg === '-w' || arg === '--windows') {
      return 'win32';
    }
    if (arg === '--mac' || arg === '-m' || arg === '--macos') {
      return 'darwin';
    }
    if (arg === '--linux' || arg === '-l') {
      return 'linux';
    }
  }
  if (
    hostPlatform === 'darwin' ||
    hostPlatform === 'win32' ||
    hostPlatform === 'linux'
  ) {
    return hostPlatform;
  }
  return 'linux';
}

/**
 * Materialize `APPLE_API_KEY` for `@electron/notarize` / `xcrun notarytool`, which strictly
 * require a filesystem path to a `.p8` file:
 * - If `rawValue` already points to an existing local regular file, pass it through without
 *   copying or deleting it on cleanup.
 * - If `rawValue` contains PEM private key text (including single-line `\n`-escaped PEM) or
 *   Base64-encoded `.p8` bytes, decode and write a `0600` temporary `.p8` file inside a `0700`
 *   temporary directory and return an idempotent `cleanup()` that zero-fills and removes it.
 *
 * @param {string | undefined} rawValue
 * @param {{ tempRoot?: string }} [options]
 * @returns {{ filePath: string; materialized: boolean; cleanup: () => void }}
 */
export function materializeAppleApiKeyFile(rawValue, options = {}) {
  const trimmed = typeof rawValue === 'string' ? rawValue.trim() : '';
  if (!trimmed) {
    throw new Error('APPLE_API_KEY must not be empty when notarizing');
  }

  // Existing local file path: pass through directly without owning its lifecycle.
  if (
    !trimmed.includes('\n') &&
    !trimmed.includes('\r') &&
    !trimmed.includes(PEM_BEGIN_MARKER) &&
    existsSync(trimmed) &&
    statSync(trimmed).isFile()
  ) {
    return {
      filePath: path.resolve(trimmed),
      materialized: false,
      cleanup: () => undefined,
    };
  }

  let pemText = '';
  if (trimmed.includes(PEM_BEGIN_MARKER)) {
    const normalized =
      trimmed.includes('\\n') && !trimmed.includes('\n')
        ? trimmed.replace(/\\n/g, '\n')
        : trimmed;
    pemText = normalized.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  } else {
    const compact = trimmed.replace(/\s+/g, '');
    if (!/^[A-Za-z0-9+/=]+$/.test(compact)) {
      throw new Error(
        'APPLE_API_KEY must be an existing .p8 file path, PEM private key text, or Base64-encoded .p8 content',
      );
    }
    pemText = Buffer.from(compact, 'base64')
      .toString('utf8')
      .replace(/\r\n/g, '\n')
      .replace(/\r/g, '\n');
  }

  if (
    !pemText.includes(PEM_BEGIN_MARKER) ||
    !pemText.includes(PEM_END_MARKER)
  ) {
    throw new Error(
      'Decoded APPLE_API_KEY content is not a valid PEM private key (.p8)',
    );
  }
  if (!pemText.endsWith('\n')) {
    pemText += '\n';
  }

  const baseTempRoot = options.tempRoot
    ? path.resolve(options.tempRoot)
    : tmpdir();
  const tempDir = mkdtempSync(path.join(baseTempRoot, 'ello-notarize-'));
  try {
    chmodSync(tempDir, 0o700);
  } catch {
    // Best-effort directory permissions on non-POSIX filesystems.
  }

  const keyFilePath = path.join(tempDir, 'AuthKey.p8');
  const keyBytes = Buffer.from(pemText, 'utf8');
  let cleaned = false;

  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    try {
      if (existsSync(keyFilePath)) {
        // Overwrite private key material in-place before unlinking.
        writeFileSync(keyFilePath, Buffer.alloc(keyBytes.byteLength), {
          mode: 0o600,
        });
      }
    } catch {
      // Best-effort zero-fill before removal.
    }
    try {
      rmSync(tempDir, { recursive: true, force: true });
    } catch {
      // Best-effort directory cleanup.
    }
  };

  try {
    writeFileSync(keyFilePath, keyBytes, { mode: 0o600 });
    chmodSync(keyFilePath, 0o600);
  } catch (error) {
    cleanup();
    throw error;
  }

  return {
    filePath: keyFilePath,
    materialized: true,
    cleanup,
  };
}

/**
 * Compute per-platform signing env overrides and extra `electron-builder` arguments.
 *
 * @param {{
 *   userArgs: readonly string[];
 *   env: Record<string, string | undefined>;
 *   hostPlatform?: NodeJS.Platform;
 * }} params
 * @returns {{
 *   targetPlatform: 'darwin' | 'win32' | 'linux';
 *   signed: boolean;
 *   notarize: boolean;
 *   childEnv: Record<string, string | undefined>;
 *   extraBuilderArgs: string[];
 * }}
 */
export function resolveBuilderSigningPlan({
  userArgs,
  env,
  hostPlatform = process.platform,
}) {
  const targetPlatform = resolveBuilderTargetPlatform(userArgs, hostPlatform);
  const childEnv = { ...env };
  const extraBuilderArgs = [];

  if (targetPlatform === 'win32') {
    const hasWinCert = Boolean(
      childEnv.WIN_CSC_LINK?.trim() || childEnv.CSC_LINK?.trim(),
    );
    if (!hasWinCert) {
      childEnv.CSC_IDENTITY_AUTO_DISCOVERY = 'false';
    }
    return {
      targetPlatform,
      signed: hasWinCert,
      notarize: false,
      childEnv,
      extraBuilderArgs,
    };
  }

  if (targetPlatform === 'darwin') {
    const hasMacCert = Boolean(childEnv.CSC_LINK?.trim());
    const hasAppleNotarizeCreds = Boolean(
      hasMacCert &&
      childEnv.APPLE_API_KEY?.trim() &&
      childEnv.APPLE_API_KEY_ID?.trim() &&
      childEnv.APPLE_API_ISSUER?.trim(),
    );
    if (!hasMacCert) {
      // Prevent accidental auto-discovery of unrelated local Apple Development certificates;
      // scripts/after-pack.cjs applies deterministic ad-hoc signing (`codesign --force --deep -s -`).
      childEnv.CSC_IDENTITY_AUTO_DISCOVERY = 'false';
      extraBuilderArgs.push('-c.mac.identity=null');
    } else if (hasAppleNotarizeCreds) {
      extraBuilderArgs.push('-c.mac.notarize=true');
    }
    return {
      targetPlatform,
      signed: hasMacCert,
      notarize: hasAppleNotarizeCreds,
      childEnv,
      extraBuilderArgs,
    };
  }

  return {
    targetPlatform,
    signed: false,
    notarize: false,
    childEnv,
    extraBuilderArgs,
  };
}

function runElectronBuilderCli() {
  const pkgRoot = path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    '..',
  );

  const { version } = prepareElectronPackStage({ pkgRoot });
  const userArgs = process.argv.slice(2);
  const plan = resolveBuilderSigningPlan({
    userArgs,
    env: process.env,
    hostPlatform: process.platform,
  });

  let apiKeyCleanup = () => undefined;
  if (plan.notarize) {
    const keyHandle = materializeAppleApiKeyFile(plan.childEnv.APPLE_API_KEY);
    plan.childEnv.APPLE_API_KEY = keyHandle.filePath;
    apiKeyCleanup = keyHandle.cleanup;
  }

  const onSignal = (signal) => {
    apiKeyCleanup();
    process.exit(signal === 'SIGINT' ? 130 : 143);
  };
  process.once('SIGINT', onSignal);
  process.once('SIGTERM', onSignal);

  try {
    const builderArgs = [
      '--config',
      'electron-builder.yml',
      '--publish',
      'never',
      ...plan.extraBuilderArgs,
      ...userArgs,
    ];

    const req = createRequire(import.meta.url);
    const electronBuilderCli = req.resolve('electron-builder/cli.js');

    console.info(
      `[run-builder] Packaging Ello Desktop v${version} (target=${plan.targetPlatform}, signed=${String(plan.signed)}, notarize=${String(plan.notarize)})...`,
    );

    const result = spawnSync(
      process.execPath,
      [electronBuilderCli, ...builderArgs],
      {
        cwd: pkgRoot,
        env: plan.childEnv,
        stdio: 'inherit',
      },
    );

    if (result.error) {
      throw result.error;
    }
    apiKeyCleanup();
    process.exit(result.status ?? 1);
  } finally {
    process.removeListener('SIGINT', onSignal);
    process.removeListener('SIGTERM', onSignal);
    apiKeyCleanup();
  }
}

const isDirectEntry =
  typeof process.argv[1] === 'string' &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isDirectEntry) {
  runElectronBuilderCli();
}
