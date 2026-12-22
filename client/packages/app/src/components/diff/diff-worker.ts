/**
 * `@pierre/diffs` Shiki 语法高亮 Web Worker 入口。
 *
 * 通过独立相对路径模块供 `new Worker(new URL('./diff-worker.ts', import.meta.url), { type: 'module' })`
 * 加载，保证 Vite 8（含 `base: './'` Electron 打包）与 Storybook 构建均可稳定产出独立 Worker chunk。
 */
import '@pierre/diffs/worker/worker.js';
