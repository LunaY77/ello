// 从 api/schema/v1 生成 TypeScript 传输类型，并写出 TypeScript 方向的合同样例。
//   node scripts/codegen.mjs          写入生成物，删除过期的生成文件
//   node scripts/codegen.mjs --check  生成物与 schema 不一致时失败
import { readFile, readdir, writeFile, rm } from 'node:fs/promises';
import { basename, resolve } from 'node:path';
import { compile } from 'json-schema-to-typescript';
import { fixtures } from '../packages/protocol/src/fixtures.ts';

const workspace = resolve(import.meta.dirname, '../..');
const schemaDir = resolve(workspace, 'api/schema/v1');
const typesDir = resolve(workspace, 'client/packages/protocol/src/generated');
const fixtureDir = resolve(workspace, 'api/fixtures/v1');
const check = process.argv.includes('--check');

/** 生成全部文件内容：绝对路径 → 文本。 */
async function render() {
  const files = new Map();
  for (const filename of (await readdir(schemaDir)).filter((name) => name.endsWith('.schema.json')).sort()) {
    const schema = JSON.parse(await readFile(resolve(schemaDir, filename), 'utf8'));
    const source = await compile(schema, schema.title, { bannerComment: '', style: { singleQuote: true } });
    files.set(resolve(typesDir, `${basename(filename, '.schema.json')}.ts`), source);
  }
  for (const [name, value] of Object.entries(fixtures)) {
    files.set(resolve(fixtureDir, `${name}.typescript.json`), JSON.stringify(value, null, 2) + '\n');
  }
  return files;
}

/** 目录中由本脚本负责、但本次不再生成的文件。 */
async function stale(files) {
  const owned = [
    ...(await readdir(typesDir)).filter((name) => name.endsWith('.ts')).map((name) => resolve(typesDir, name)),
    ...(await readdir(fixtureDir)).filter((name) => name.endsWith('.typescript.json')).map((name) => resolve(fixtureDir, name)),
  ];
  return owned.filter((path) => !files.has(path));
}

const files = await render();
const extra = await stale(files);
if (check) {
  const drift = [...extra];
  for (const [path, content] of files) {
    if ((await readFile(path, 'utf8').catch(() => null)) !== content) drift.push(path);
  }
  if (drift.length) {
    console.error(`Generated client files are out of date; run \`make schema\`:\n  ${drift.join('\n  ')}`);
    process.exit(1);
  }
} else {
  await Promise.all([...files].map(([path, content]) => writeFile(path, content)));
  await Promise.all(extra.map((path) => rm(path)));
}
