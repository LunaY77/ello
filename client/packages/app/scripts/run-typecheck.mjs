import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const APP_DIR = fileURLToPath(new URL('..', import.meta.url));
const TSC_BIN = require.resolve('typescript/bin/tsc');

const PROJECTS = [
  'tsconfig.app.json',
  'tsconfig.test.json',
  'tsconfig.node.json',
];

/**
 * 并发执行单个 tsconfig 的 `tsc --noEmit` 检查，完整缓存输出后按任务顺序打印，避免并行交错。
 */
function runTsc(project) {
  return new Promise((resolve) => {
    const chunks = [];
    const child = spawn(process.execPath, [TSC_BIN, '-p', project], {
      cwd: APP_DIR,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    child.stdout.on('data', (chunk) => chunks.push(chunk));
    child.stderr.on('data', (chunk) => chunks.push(chunk));
    child.on('error', (err) => {
      resolve({ project, code: 1, output: `${err.message}\n` });
    });
    child.on('close', (code) => {
      resolve({
        project,
        code: code ?? 1,
        output: Buffer.concat(chunks).toString('utf8'),
      });
    });
  });
}

const results = await Promise.all(PROJECTS.map((project) => runTsc(project)));
let exitCode = 0;
for (const result of results) {
  if (result.output.trim().length > 0) {
    const stream = result.code === 0 ? process.stdout : process.stderr;
    stream.write(result.output);
  }
  if (result.code !== 0) {
    exitCode = result.code;
  }
}
process.exit(exitCode);
