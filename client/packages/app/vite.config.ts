import { resolve } from 'node:path';

import babel from '@rolldown/plugin-babel';
import tailwindcss from '@tailwindcss/vite';
import react, { reactCompilerPreset } from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

import pkg from './package.json' with { type: 'json' };

export default defineConfig({
  base: './',
  plugins: [
    react(),
    babel({ presets: [reactCompilerPreset()] }),
    tailwindcss(),
  ],
  define: {
    __APP_VERSION__: JSON.stringify(
      process.env.ELLO_BUILD_VERSION?.trim().replace(/^[vV]/, '') ||
        pkg.version,
    ),
  },
  resolve: { alias: { '@': resolve(import.meta.dirname, 'src') } },
  // 只绑定 loopback；App 直接请求服务的 HTTP API，不经过 dev server 转发。
  server: { host: '127.0.0.1', port: 5173, strictPort: true },
  preview: { host: '127.0.0.1', port: 4173, strictPort: true },
  worker: {
    format: 'es',
  },
  build: {
    target: 'es2023',
    chunkSizeWarningLimit: 500,
    rolldownOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes('node_modules')) return undefined;
          if (id.includes('/react-dom/') || id.includes('/react/')) {
            return 'vendor-react';
          }
          if (id.includes('/react-router')) return 'vendor-router';
          if (id.includes('/radix-ui/') || id.includes('/@radix-ui/')) {
            return 'vendor-radix';
          }
          if (id.includes('/lucide-react/')) return 'vendor-icons';
          if (id.includes('/@streamdown/')) return 'vendor-streamdown-plugins';
          if (id.includes('/streamdown/')) return 'vendor-streamdown';
          if (id.includes('/@pierre/diffs/') && !id.includes('/worker/')) {
            return 'vendor-diffs';
          }
          if (id.includes('/@pierre/')) {
            return undefined;
          }
          if (id.includes('/ghostty-web/')) {
            return 'vendor-ghostty';
          }
          if (
            id.includes('/micromark') ||
            id.includes('/mdast') ||
            id.includes('/remark') ||
            id.includes('/rehype') ||
            id.includes('/hast') ||
            id.includes('/unist') ||
            id.includes('/unified/')
          ) {
            return 'vendor-md-ast';
          }
          if (
            id.includes('/@shikijs/core/') ||
            id.includes('/@shikijs/engine-javascript/') ||
            id.includes('/@shikijs/types/') ||
            id.includes('/shiki/dist/core')
          ) {
            return 'vendor-shiki-core';
          }
          if (id.includes('/@shikijs/') || id.includes('/shiki/')) {
            return undefined;
          }
          return 'vendor-misc';
        },
      },
    },
  },
  clearScreen: false,
});
