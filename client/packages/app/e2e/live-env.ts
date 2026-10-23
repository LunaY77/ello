import { readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/** global-setup 写下的环境：临时 ELLO_HOME、fixture 仓库与 preview 进程。 */
export interface LiveEnv {
  home: string;
  work: string;
  previewPid: number;
}

export const PORT = 4174;
export const ARTIFACTS = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '.artifacts',
);
export const LIVE = process.env.ELLO_LIVE_TESTS === '1';

export function liveEnv(): LiveEnv {
  return JSON.parse(
    readFileSync(join(ARTIFACTS, 'live-env.json'), 'utf8'),
  ) as LiveEnv;
}
