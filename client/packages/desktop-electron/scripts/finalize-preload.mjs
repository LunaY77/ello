import { renameSync, existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const pkgDir = fileURLToPath(new URL('..', import.meta.url));
const compiledJs = resolve(pkgDir, 'dist', 'preload-entry.js');
const targetCjs = resolve(pkgDir, 'dist', 'preload-entry.cjs');

if (!existsSync(compiledJs)) {
  throw new Error(`Expected compiled preload at ${compiledJs}`);
}

renameSync(compiledJs, targetCjs);
