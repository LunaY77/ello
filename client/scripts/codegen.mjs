// 从 api/schema/v1 生成 TypeScript 协议类型与 Ajv standalone 校验函数，并写出 TypeScript 方向的请求样例。
//   node scripts/codegen.mjs          写入生成物，删除过期的生成文件
//   node scripts/codegen.mjs --check  生成物与 schema 不一致时失败
import { mkdir, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { dirname, relative, resolve } from 'node:path';
import { compile } from 'json-schema-to-typescript';
import { requests, tools } from '../packages/protocol/src/fixtures.ts';

const workspace = resolve(import.meta.dirname, '../..');
const schemaDir = resolve(workspace, 'api/schema/v1');
const generatedDir = resolve(workspace, 'client/packages/protocol/src/generated');
const fixtureDir = resolve(workspace, 'api/fixtures/v1/typescript');
const check = process.argv.includes('--check');

// ajv 是 @ello/protocol 的依赖；从该包解析，避免在 workspace 根重复声明。
const require = createRequire(resolve(workspace, 'client/packages/protocol/package.json'));
const { Ajv } = require('ajv');
const standaloneCode = require('ajv/dist/standalone').default;

const readSchema = async (name) => JSON.parse(await readFile(resolve(schemaDir, name), 'utf8'));

/** 校验函数的导出名：方法 result、通知 payload、envelope、`ello -p` 的输出行、工具 input/output。 */
function validatorRefs(protocol, toolSchema) {
  const refs = {};
  const id = (text) => text.replace(/[^A-Za-z0-9]/g, '_');
  for (const method of Object.keys(protocol.properties.methods.properties)) {
    refs[`result_${id(method)}`] = `protocol#/properties/methods/properties/${method}/properties/result`;
    refs[`params_${id(method)}`] = `protocol#/properties/methods/properties/${method}/properties/params`;
  }
  for (const name of Object.keys(protocol.properties.notifications.properties)) {
    refs[`notification_${id(name)}`] = `protocol#/properties/notifications/properties/${name}`;
  }
  for (const name of Object.keys(protocol.properties.envelope.properties)) {
    refs[`envelope_${name}`] = `protocol#/properties/envelope/properties/${name}`;
  }
  for (const name of Object.keys(protocol.properties.stream_json.properties)) {
    refs[`stream_json_${name}`] = `protocol#/properties/stream_json/properties/${name}`;
  }
  for (const name of Object.keys(toolSchema.properties)) {
    refs[`tool_input_${id(name)}`] = `tools#/properties/${name}/properties/input`;
    refs[`tool_output_${id(name)}`] = `tools#/properties/${name}/properties/output`;
  }
  return refs;
}

/** 生成全部文件内容：绝对路径 → 文本。 */
async function render() {
  const files = new Map();
  const protocol = await readSchema('protocol.schema.json');
  const toolSchema = await readSchema('tools.schema.json');
  const options = { bannerComment: '', style: { singleQuote: true }, additionalProperties: false };
  files.set(resolve(generatedDir, 'protocol.ts'), await compile(protocol, 'ElloProtocol', options));
  files.set(resolve(generatedDir, 'tools.ts'), await compile(toolSchema, 'BuiltinTools', options));

  const ajv = new Ajv({ code: { source: true, esm: true }, validateFormats: false, allErrors: false, strict: false });
  ajv.addKeyword('discriminator'); // pydantic 的 OpenAPI 注解；oneOf 成员上的 const 已约束判别字段
  ajv.addSchema({ ...protocol, $id: 'protocol' });
  ajv.addSchema({ ...toolSchema, $id: 'tools' });
  const refs = validatorRefs(protocol, toolSchema);
  // ajv 的 ESM 输出仍以 require 引用运行时函数（字符串长度按码点计）；浏览器里没有 require，内联它。
  const UCS2LENGTH = 'require("ajv/dist/runtime/ucs2length").default';
  const standalone = standaloneCode(ajv, refs).replaceAll(UCS2LENGTH, '((value) => [...value].length)');
  if (standalone.includes('require(')) throw new Error('validators.js still requires a CommonJS module');
  files.set(resolve(generatedDir, 'validators.js'), '// @ts-nocheck\n' + standalone);
  const names = Object.keys(refs);
  files.set(
    resolve(generatedDir, 'validators.d.ts'),
    names.map((name) => `export declare const ${name}: import('../validate.js').Validator;`).join('\n') + '\n',
  );

  for (const [method, request] of Object.entries(requests)) {
    files.set(resolve(fixtureDir, 'methods', `${method}.json`), JSON.stringify(request, null, 2) + '\n');
  }
  files.set(resolve(fixtureDir, 'tools.json'), JSON.stringify(tools, null, 2) + '\n');
  return files;
}

async function walk(dir) {
  const entries = await readdir(dir, { withFileTypes: true }).catch(() => []);
  const paths = await Promise.all(
    entries.map((entry) => (entry.isDirectory() ? walk(resolve(dir, entry.name)) : [resolve(dir, entry.name)])),
  );
  return paths.flat();
}

/** 目录中由本脚本负责、但本次不再生成的文件。 */
async function stale(files) {
  const owned = [...(await walk(generatedDir)), ...(await walk(fixtureDir))];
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
    const shown = drift.map((path) => relative(workspace, path));
    console.error(`Generated client files are out of date; run \`make schema\`:\n  ${shown.join('\n  ')}`);
    process.exit(1);
  }
} else {
  for (const [path, content] of files) {
    await mkdir(dirname(path), { recursive: true });
    await writeFile(path, content);
  }
  await Promise.all(extra.map((path) => rm(path)));
}
