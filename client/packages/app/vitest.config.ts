import { resolve } from 'node:path';

import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';

const repo = resolve(import.meta.dirname, '../../..');

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { '@': resolve(import.meta.dirname, 'src') } },
  // 测试读取仓库根下的协议 fixtures（api/fixtures/v1）。
  server: { fs: { allow: [repo] } },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['src/testing/setup-tests.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    // 只处理 index.css（对比度测试以 ?raw 读取它）；其他样式不参与测试。
    css: { include: [/index\.css/] },
  },
});
