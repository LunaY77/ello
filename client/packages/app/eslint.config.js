import js from '@eslint/js';
import checkFile from 'eslint-plugin-check-file';
import importX from 'eslint-plugin-import-x';
import playwright from 'eslint-plugin-playwright';
import reactHooks from 'eslint-plugin-react-hooks';
import reactRefresh from 'eslint-plugin-react-refresh';
import { createTypeScriptImportResolver } from 'eslint-import-resolver-typescript';
import globals from 'globals';
import tseslint from 'typescript-eslint';
import { readdirSync } from 'node:fs';

const FEATURES = readdirSync(new URL('./src/features', import.meta.url), {
  withFileTypes: true,
})
  .filter((entry) => entry.isDirectory())
  .map((entry) => entry.name);

/**
 * 单向依赖：app -> features -> components / hooks / lib / store / utils / config。
 * feature 之间只能经对方的 index.ts 引用；feature 不导入 app；共享层不导入 features 与 app。
 */
const boundaries = [
  ...FEATURES.map((feature) => ({
    target: `./src/features/${feature}`,
    from: './src/features',
    except: [
      `./${feature}`,
      ...FEATURES.filter((other) => other !== feature).map(
        (other) => `./${other}/index.ts`,
      ),
    ],
    message: '跨 feature 只能经对方的 index.ts 引用',
  })),
  {
    target: './src/features',
    from: './src/app',
    message: 'feature 不能导入 app',
  },
  {
    target: [
      './src/components',
      './src/hooks',
      './src/lib',
      './src/store',
      './src/utils',
      './src/config',
    ],
    from: ['./src/features', './src/app'],
    message: '共享层不能导入 features 或 app',
  },
];

/**
 * 生产代码导入围栏：在基础单向依赖边界之上，硬拦截任何生产源码导入 `src/testing/**`。
 * 仅测试文件、Storybook 文件、`src/testing/**` 及既有 Story 辅助文件经下方 override 豁免。
 */
const productionBoundaries = [
  ...boundaries,
  {
    target: './src',
    from: './src/testing',
    message:
      '生产代码禁止导入 src/testing/**（仅测试、Storybook 与 Story 辅助文件可引用）',
  },
];

export default tseslint.config(
  {
    ignores: [
      'dist',
      'node_modules',
      'coverage',
      'storybook-static',
      'src/lib/api/schema.d.ts',
    ],
  },
  {
    files: ['**/*.{ts,tsx}'],
    extends: [js.configs.recommended, ...tseslint.configs.strictTypeChecked],
    languageOptions: {
      ecmaVersion: 2023,
      globals: { ...globals.browser, ...globals.es2023 },
      parserOptions: {
        project: [
          './tsconfig.app.json',
          './tsconfig.test.json',
          './tsconfig.node.json',
        ],
        tsconfigRootDir: import.meta.dirname,
      },
    },
    plugins: {
      'react-hooks': reactHooks,
      'react-refresh': reactRefresh,
      'import-x': importX,
      'check-file': checkFile,
    },
    settings: {
      'import-x/resolver-next': [
        createTypeScriptImportResolver({
          project: [
            './tsconfig.app.json',
            './tsconfig.test.json',
            './tsconfig.node.json',
          ],
        }),
      ],
      'import-x/internal-regex': '^@/',
    },
    rules: {
      '@typescript-eslint/no-unused-vars': [
        'error',
        {
          argsIgnorePattern: '^_',
          varsIgnorePattern: '^_',
          caughtErrorsIgnorePattern: '^_',
        },
      ],
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'error',
      'react-refresh/only-export-components': [
        'error',
        { allowConstantExport: true },
      ],
      '@typescript-eslint/restrict-template-expressions': [
        'error',
        { allowNumber: true },
      ],
      'import-x/order': [
        'error',
        {
          groups: [
            'builtin',
            'external',
            'parent',
            'sibling',
            'index',
            'internal',
          ],
          'newlines-between': 'always',
          alphabetize: { order: 'asc', caseInsensitive: true },
        },
      ],
      'import-x/no-restricted-paths': [
        'error',
        { zones: productionBoundaries },
      ],
      // 显式拦截所有 `@/features/<name>/*` 深层路径导入：跨 Feature 必须经顶层 `index.ts`，同 Feature 内用相对路径。
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: ['@/features/*/*', '@/features/*/**'],
              message:
                '禁止深层导入 Feature 内部路径：跨 Feature 引用请走 `@/features/<name>` 顶层 index.ts，同一 Feature 内部请使用相对路径导入。',
            },
          ],
        },
      ],
      'check-file/filename-naming-convention': [
        'error',
        { '**/*.ts': 'KEBAB_CASE', '**/*.tsx': 'PASCAL_CASE' },
        { ignoreMiddleExtensions: true },
      ],
      'check-file/folder-naming-convention': [
        'error',
        { 'src/**/': 'KEBAB_CASE' },
      ],
    },
  },
  {
    // 入口与 Vite/Storybook 约定的文件名。
    files: ['src/Main.tsx', '.storybook/**', '*.config.ts'],
    rules: {
      'check-file/filename-naming-convention': 'off',
      'react-refresh/only-export-components': 'off',
    },
  },
  {
    // 豁免测试、Storybook、src/testing 内部及既有 3 个具体 Story 辅助文件导入 src/testing/**，
    // 仍严格保留跨 feature / app / 共享层的单向架构边界。
    files: [
      '**/*.test.{ts,tsx}',
      '**/*.stories.{ts,tsx}',
      'src/testing/**',
      'src/features/approvals/components/StoryShell.tsx',
      'src/features/settings/components/SettingsStoryBoundary.tsx',
      'src/features/settings/components/settings-story-data.ts',
    ],
    rules: {
      'import-x/no-restricted-paths': ['error', { zones: boundaries }],
    },
  },
  {
    // shadcn 组件同时导出 variants（buttonVariants 等）。
    files: [
      '**/*.test.{ts,tsx}',
      '**/*.stories.tsx',
      'src/testing/**',
      'src/components/ui/**',
    ],
    rules: { 'react-refresh/only-export-components': 'off' },
  },
  {
    files: ['**/*.test.{ts,tsx}'],
    rules: { '@typescript-eslint/unbound-method': 'off' },
  },
  {
    // 业务模块禁止直接挂载裸 window/document keydown 监听，强制收口至五重守卫原语 useGlobalKeydown。
    files: ['src/features/**/*.{ts,tsx}'],
    rules: {
      'no-restricted-syntax': [
        'error',
        {
          selector:
            'CallExpression[callee.type="MemberExpression"][callee.property.name="addEventListener"][arguments.0.value="keydown"][callee.object.name=/^(window|document|globalThis)$/]',
          message:
            '禁止在 src/features/** 中直接调用裸 window/document.addEventListener("keydown", ...)；请改用 `@/lib/shortcuts/use-global-keydown` 的 `useGlobalKeydown` 以统一获得 defaultPrevented、repeat、IME、[inert] 保活容器与前景模态/可编辑元素五重守卫。',
        },
        {
          selector:
            'CallExpression[callee.type="MemberExpression"][callee.property.name="addEventListener"][arguments.0.value="keydown"][callee.object.type="MemberExpression"][callee.object.object.name="globalThis"][callee.object.property.name=/^(window|document)$/]',
          message:
            '禁止在 src/features/** 中直接调用裸 globalThis.window/document.addEventListener("keydown", ...)；请改用 `@/lib/shortcuts/use-global-keydown` 的 `useGlobalKeydown`。',
        },
      ],
    },
  },
  {
    // 开发用的 Node 脚本（模拟服务）。
    files: ['scripts/**/*.ts', 'playwright.config.ts'],
    languageOptions: { globals: { ...globals.node } },
  },
  {
    // 冒烟测试（Playwright）。
    files: ['e2e/**/*.ts'],
    ...playwright.configs['flat/recommended'],
    languageOptions: { globals: { ...globals.node } },
    rules: {
      ...playwright.configs['flat/recommended'].rules,
      'check-file/filename-naming-convention': 'off',
    },
  },
);
