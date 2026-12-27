/**
 * Wrapper around `electron-builder` that:
 * 1. Prepares the clean `.pack-stage` application bundle (`stage-electron-app.mjs`);
 * 2. Resolves target-platform signing configuration without cross-platform interference:
 *    - macOS: disables identity auto-discovery and sets `-c.mac.identity=null` only when `CSC_LINK`
 *      is unset (letting `scripts/after-pack.cjs` apply deterministic ad-hoc signing); enables
 *      Apple notarization when `CSC_LINK` + `APPLE_API_KEY` + `APPLE_API_KEY_ID` + `APPLE_API_ISSUER`
 *      are present.
 *    - Windows: honors `WIN_CSC_LINK` (or `CSC_LINK`) for Authenticode signing and disables
 *      identity auto-discovery only when neither credential is configured.
 *    - Linux: leaves signing env untouched and never appends macOS flags.
 */
import { spawnSync } from 'node:child_process';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { prepareElectronPackStage } from './stage-electron-app.mjs';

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
  process.exit(result.status ?? 1);
}

const isDirectEntry =
  typeof process.argv[1] === 'string' &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isDirectEntry) {
  runElectronBuilderCli();
}
