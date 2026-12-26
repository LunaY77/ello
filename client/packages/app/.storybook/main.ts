import type { StorybookConfig } from '@storybook/react-vite';
import type { PluginOption } from 'vite';

/** 递归展开并剔除 React Compiler Babel 插件，加速 Storybook 构建且不影响组件渲染语义。 */
async function stripReactCompilerBabel(
  plugins: readonly PluginOption[] | undefined,
): Promise<PluginOption[]> {
  if (!plugins) return [];
  const kept: PluginOption[] = [];
  for (const item of plugins) {
    const resolved = await item;
    if (!resolved) continue;
    if (Array.isArray(resolved)) {
      const nested = await stripReactCompilerBabel(resolved);
      if (nested.length > 0) kept.push(nested);
      continue;
    }
    if (
      typeof resolved === 'object' &&
      'name' in resolved &&
      typeof resolved.name === 'string' &&
      (resolved.name === '@rolldown/plugin-babel' ||
        resolved.name.includes('react-compiler'))
    ) {
      continue;
    }
    kept.push(resolved);
  }
  return kept;
}

const config: StorybookConfig = {
  stories: ['../src/**/*.stories.@(tsx|ts)'],
  addons: ['@storybook/addon-docs', '@storybook/addon-a11y'],
  framework: { name: '@storybook/react-vite', options: {} },
  // 构建与开发服务器不向外发送使用数据。
  core: { disableTelemetry: true },
  async viteFinal(viteConfig) {
    return {
      ...viteConfig,
      plugins: await stripReactCompilerBabel(viteConfig.plugins),
    };
  },
};

export default config;
