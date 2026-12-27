/**
 * Wrapper around `electron-builder` that:
 * 1. Prepares the clean `.pack-stage` application bundle (`stage-electron-app.mjs`);
 * 2. Configures certificate-free ad-hoc packaging automatically when `CSC_LINK` is unset,
 *    or enables formal Apple Developer ID signing + notarization when `CSC_LINK` and
 *    `APPLE_API_KEY` (+ `APPLE_API_KEY_ID` + `APPLE_API_ISSUER`) are present.
 */
import { spawnSync } from 'node:child_process';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { prepareElectronPackStage } from './stage-electron-app.mjs';

const pkgRoot = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '..',
);

const { version } = prepareElectronPackStage({ pkgRoot });

const userArgs = process.argv.slice(2);
const builderArgs = ['--config', 'electron-builder.yml', '--publish', 'never'];

const childEnv = { ...process.env };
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
  builderArgs.push('-c.mac.identity=null');
} else if (hasAppleNotarizeCreds) {
  builderArgs.push('-c.mac.notarize=true');
}

builderArgs.push(...userArgs);

const req = createRequire(import.meta.url);
const electronBuilderCli = req.resolve('electron-builder/cli.js');

console.info(
  `[run-builder] Packaging Ello Desktop v${version} (signed=${String(hasMacCert)}, notarize=${String(hasAppleNotarizeCreds)})...`,
);

const result = spawnSync(
  process.execPath,
  [electronBuilderCli, ...builderArgs],
  {
    cwd: pkgRoot,
    env: childEnv,
    stdio: 'inherit',
  },
);

if (result.error) {
  throw result.error;
}
process.exit(result.status ?? 1);
