/** 把设计稿打成一个 HTML：node docs/design/final/source/build.mjs（先在 client/ 下 pnpm install）。 */
import { readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const app = resolve(here, '../../../../client/packages/app');
const load = async (name) => import(pathToFileURL(createRequire(resolve(app, 'package.json')).resolve(name)).href);
const { build } = await load('vite');
const react = (await load('@vitejs/plugin-react')).default;
const tailwind = (await load('@tailwindcss/vite')).default;

const out = await build({
  root: here,
  configFile: false,
  logLevel: 'warn',
  resolve: { alias: { '@': resolve(app, 'src') } },
  plugins: [
    // 设计稿不在 client/ 里，依赖仍从应用的 node_modules 取
    { name: 'app-deps', enforce: 'pre', resolveId(id, from) { return from?.startsWith(here) && /^[a-z@]/.test(id) && !id.startsWith('@/') ? this.resolve(id, resolve(app, 'src/Main.tsx'), { skipSelf: true }) : null; } },
    react(),
    tailwind(),
  ],
  build: { write: false, assetsInlineLimit: 1e8, cssCodeSplit: false, chunkSizeWarningLimit: 1e6, rolldownOptions: { output: { codeSplitting: false } } },
});
const files = [out].flat()[0].output;
const js = files.filter((f) => f.type === 'chunk').map((f) => f.code).join('\n').replaceAll('</script', '<\\/script');
const css = files.filter((f) => f.fileName.endsWith('.css')).map((f) => f.source).join('\n');
const html = readFileSync(resolve(here, 'index.html'), 'utf8')
  .replace('</head>', () => `  <style>${css}</style>\n  </head>`)
  .replace('<script type="module" src="./main.tsx"></script>', () => `<script type="module">${js}</script>`);
writeFileSync(resolve(here, '../design.html'), html);
console.log(`design.html ${(html.length / 1e6).toFixed(1)} MB, ${files.length} files inlined`);
