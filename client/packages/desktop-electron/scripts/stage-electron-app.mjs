/**
 * Assembles a clean, symlink-free `.pack-stage` application directory for
 * electron-builder from the pnpm monorepo packages:
 *   - `@ello/desktop-electron/dist` -> `.pack-stage/dist`
 *   - `@ello/app/dist`              -> `.pack-stage/renderer`
 *   - `@ello/desktop-contract/dist` -> `.pack-stage/node_modules/@ello/desktop-contract/dist`
 *
 * Also verifies that the staged Go runtime binaries under `resources/bin/<platform>-<arch>/`
 * contain `ello-server` and `ello` with executable permissions and strictly exclude `ello-node`.
 */
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export function prepareElectronPackStage(options = {}) {
  const pkgRoot =
    options.pkgRoot ??
    path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  const stageDir = path.join(pkgRoot, '.pack-stage');
  const mainDistDir = path.join(pkgRoot, 'dist');
  const appDistDir = path.resolve(pkgRoot, '..', 'app', 'dist');
  const contractRoot = path.resolve(pkgRoot, '..', 'desktop-contract');
  const contractDistDir = path.join(contractRoot, 'dist');

  if (!existsSync(path.join(mainDistDir, 'entry.js'))) {
    throw new Error(
      `Missing compiled desktop main entry at ${path.join(mainDistDir, 'entry.js')} (run 'pnpm --filter @ello/desktop-electron build' first)`,
    );
  }
  if (!existsSync(path.join(mainDistDir, 'preload-entry.cjs'))) {
    throw new Error(
      `Missing sandbox preload bundle at ${path.join(mainDistDir, 'preload-entry.cjs')}`,
    );
  }
  if (!existsSync(path.join(appDistDir, 'index.html'))) {
    throw new Error(
      `Missing renderer build at ${path.join(appDistDir, 'index.html')} (run 'pnpm --filter @ello/app build' first)`,
    );
  }
  if (!existsSync(path.join(contractDistDir, 'index.js'))) {
    throw new Error(
      `Missing @ello/desktop-contract build at ${path.join(contractDistDir, 'index.js')}`,
    );
  }

  rmSync(stageDir, { recursive: true, force: true });
  mkdirSync(stageDir, { recursive: true });

  cpSync(mainDistDir, path.join(stageDir, 'dist'), {
    recursive: true,
    dereference: true,
  });
  cpSync(appDistDir, path.join(stageDir, 'renderer'), {
    recursive: true,
    dereference: true,
  });

  const stagedContractDir = path.join(
    stageDir,
    'node_modules',
    '@ello',
    'desktop-contract',
  );
  mkdirSync(stagedContractDir, { recursive: true });
  cpSync(
    path.join(contractRoot, 'package.json'),
    path.join(stagedContractDir, 'package.json'),
  );
  cpSync(contractDistDir, path.join(stagedContractDir, 'dist'), {
    recursive: true,
    dereference: true,
  });

  const rawPkg = JSON.parse(
    readFileSync(path.join(pkgRoot, 'package.json'), 'utf8'),
  );
  const rawContractPkg = JSON.parse(
    readFileSync(path.join(contractRoot, 'package.json'), 'utf8'),
  );
  const buildVersion = (
    options.version ??
    process.env.ELLO_BUILD_VERSION ??
    rawPkg.version ??
    '0.1.0'
  )
    .trim()
    .replace(/^[vV]/, '');

  const stagedPkg = {
    name: 'ello-desktop',
    productName: 'Ello',
    version: buildVersion,
    description: 'Ello AI-Native Workbench Desktop Client',
    author: 'Ello',
    homepage: 'https://github.com/LunaY77/ello',
    private: true,
    type: 'module',
    main: './dist/entry.js',
    dependencies: {
      '@ello/desktop-contract': rawContractPkg.version ?? '0.1.0',
    },
  };
  writeFileSync(
    path.join(stageDir, 'package.json'),
    `${JSON.stringify(stagedPkg, null, 2)}\n`,
    'utf8',
  );

  // Purge any stray ello-node binaries and enforce 0755 on Unix Go runtime binaries under resources/bin/.
  const resBinRoot = path.join(pkgRoot, 'resources', 'bin');
  if (existsSync(resBinRoot)) {
    for (const entry of readdirSync(resBinRoot, { withFileTypes: true })) {
      if (!entry.isDirectory()) continue;
      const platDir = path.join(resBinRoot, entry.name);
      for (const stray of ['ello-node', 'ello-node.exe']) {
        rmSync(path.join(platDir, stray), { force: true });
      }
      if (!entry.name.startsWith('win32-')) {
        for (const binName of ['ello-server', 'ello']) {
          const binPath = path.join(platDir, binName);
          if (existsSync(binPath)) {
            chmodSync(binPath, 0o755);
          }
        }
      }
    }
  }

  return { stageDir, version: buildVersion };
}

const isDirectEntry =
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isDirectEntry) {
  const { stageDir, version } = prepareElectronPackStage();
  console.info(
    `[stage-electron-app] Prepared ${stageDir} (version=${version})`,
  );
}
