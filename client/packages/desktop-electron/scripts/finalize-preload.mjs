import { existsSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const REQUIRE_CALL_RE = /\brequire\(\s*(['"])([^'"]+)\1\s*\)/g;

/** 提取脚本中全部静态 `require('...')` 模块名。 */
export function listStaticRequires(source) {
  return [...source.matchAll(REQUIRE_CALL_RE)].map((match) => match[2]);
}

/**
 * 将 `tsc -p tsconfig.preload.json` 产出的 `preload-entry.js` 与
 * `@ello/desktop-contract` 的纯 CJS 运行时内联为单文件自包含 `dist/preload-entry.cjs`。
 *
 * 严格满足 Electron `sandbox: true` 约束：
 * - 产物内部除唯一 `require('electron')` 外不允许任何相对路径或第三方 `require(...)`；
 * - 任何意外依赖都在构建期直接失败，防止沙盒 Preload 启动崩溃。
 */
export function buildSelfContainedPreloadBundle(
  preloadJsSource,
  contractCjsSource,
) {
  const contractRequires = listStaticRequires(contractCjsSource);
  if (contractRequires.length > 0) {
    throw new Error(
      `Expected zero require() calls in @ello/desktop-contract CJS runtime, found: ${contractRequires.join(', ')}`,
    );
  }

  const preloadRequires = listStaticRequires(preloadJsSource);
  const disallowedPreloadRequires = preloadRequires.filter(
    (spec) => spec !== 'electron' && spec !== '@ello/desktop-contract',
  );
  if (disallowedPreloadRequires.length > 0) {
    throw new Error(
      `Disallowed require() in preload-entry.js under sandbox: true: ${disallowedPreloadRequires.join(', ')}`,
    );
  }

  // 把 preload 源码中的 require("@ello/desktop-contract") / require("electron") 交给局部调度器，
  // 确保最终文件中仅存在一处真实的 require('electron')。
  const rewrittenPreload = preloadJsSource.replace(
    REQUIRE_CALL_RE,
    (_full, _quote, spec) => `__elloPreloadRequire(${JSON.stringify(spec)})`,
  );

  const bundle = [
    "'use strict';",
    '// Auto-generated self-contained Electron sandbox: true preload bundle.',
    '// External runtime dependency: electron only.',
    'const __elloElectron = require("electron");',
    'const __elloDesktopContract = (() => {',
    '  const exports = {};',
    '  const module = { exports };',
    contractCjsSource.trimEnd(),
    '  return module.exports;',
    '})();',
    'function __elloPreloadRequire(specifier) {',
    '  if (specifier === "electron") return __elloElectron;',
    '  if (specifier === "@ello/desktop-contract") return __elloDesktopContract;',
    '  throw new Error("Forbidden runtime require in sandboxed preload: " + specifier);',
    '}',
    '(() => {',
    rewrittenPreload.trimEnd(),
    '})();',
    '',
  ].join('\n');

  const finalRequires = listStaticRequires(bundle);
  if (finalRequires.length !== 1 || finalRequires[0] !== 'electron') {
    throw new Error(
      `Preload bundle sandbox check failed: expected only ["electron"], got ${JSON.stringify(finalRequires)}`,
    );
  }

  return bundle;
}

function runCli() {
  const pkgDir = fileURLToPath(new URL('..', import.meta.url));
  const compiledJs = resolve(pkgDir, 'dist', 'preload-entry.js');
  const contractCjs = resolve(
    pkgDir,
    '..',
    'desktop-contract',
    'dist',
    'cjs',
    'runtime.js',
  );
  const targetCjs = resolve(pkgDir, 'dist', 'preload-entry.cjs');

  if (!existsSync(compiledJs)) {
    throw new Error(`Expected compiled preload at ${compiledJs}`);
  }
  if (!existsSync(contractCjs)) {
    throw new Error(
      `Expected compiled @ello/desktop-contract CJS runtime at ${contractCjs}`,
    );
  }

  const preloadJsSource = readFileSync(compiledJs, 'utf8');
  const contractCjsSource = readFileSync(contractCjs, 'utf8');
  const bundle = buildSelfContainedPreloadBundle(
    preloadJsSource,
    contractCjsSource,
  );

  writeFileSync(targetCjs, bundle, 'utf8');
  unlinkSync(compiledJs);
}

const isDirectEntry =
  process.argv[1] &&
  resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isDirectEntry) {
  runCli();
}
