import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const fixtureDir = fileURLToPath(
  new URL('../../../../../api/fixtures/v1/', import.meta.url),
);

export function fixture<T = any>(path: string): T {
  return JSON.parse(readFileSync(`${fixtureDir}/${path}`, 'utf8')) as T;
}

/** streams/*.jsonl 的全部帧。 */
export function stream(name: string): any[] {
  return readFileSync(`${fixtureDir}/streams/${name}.jsonl`, 'utf8')
    .trim()
    .split('\n')
    .map((line) => JSON.parse(line));
}
