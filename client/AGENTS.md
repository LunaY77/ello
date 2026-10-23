# Client 开发规范

适用于 `client/` 下的 TypeScript 包。`@ello/app` 与 `@ello/tui` 的代码组织对齐团队的前端参考工程；`@ello/protocol` 是生成物，`@ello/client` 是两端共用的纯 TypeScript Client。

## 1. 包结构（App 与 TUI）

```text
src/
├── app/           外壳：入口、Provider、路由与 route module（App），组合根（TUI）
├── features/      按领域承载实现；每个 feature 的 index.ts 是它对外的全部能力
├── components/    无业务归属、可跨 feature 复用的 UI
├── lib/           跨业务基础设施（平台、快捷键、导航、终端文本、Markdown……）
├── store/         客户端状态（App）
├── hooks/  utils/  config/  testing/
```

各包的具体目录见 [App 工程](../docs/modules/app.md#包结构) 与 [TUI §19](../docs/modules/tui.md#19-文件布局)。

## 2. 单向依赖

```text
app -> features -> components / hooks / lib / store / utils / config
```

- feature 之间只能经对方的 `index.ts` 引用，不深挖别的 feature 的内部文件；同一 feature 内用相对路径。
- feature 不导入 `app`；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`、`testing`）不导入 `features` 与 `app`。
- 需要组合两个 feature 时，在 route module（App）或组合根（TUI）里组装：被组合的组件留出 slot（例如 `banner`、`footer`），而不是互相渲染。
- 一个能力被多个 feature 使用时，上提到 `lib`、`components` 或独立的 feature（例如 App 的 `features/commands`）。
- 这些规则由 ESLint 的 `import-x/no-restricted-paths` 守住，违反即 `make check` 失败。

## 3. 状态（App）

- 连接与会话数据只有一个事实源：`@ello/client` 的 reducer。`store/connections` 是它的只读镜像（`bindClient` 写入，不导出 store 实例）；所有写操作调用 `ElloClient` 的方法。不使用 React Query，不在 store 中复制 reducer 之外的会话事实。
- 偏好（`store/prefs`）与界面内存（`store/ui`）按 slice 组织：`slices/<name>/initial-state.ts`、`slices/<name>/action.ts`（持有 `set` 的 action 类）、`selectors.ts`、`store.ts`（`flattenActions` 合并）、`index.ts`。组件内用 `usePrefsStore(selector)`，React 之外用 `getPrefsState()`。
- 当前连接与当前会话由路由决定（`config/paths.ts`、`lib/navigation.ts`），不进入 store。
- 请求进行中的状态（发送中、正在中断）是组件内的 `useState`。

## 4. 路由（App）

- `createHashRouter`；全部 path 与 href 在 `src/config/paths.ts`，不硬编码路由字符串。
- route module（`src/app/routes/*`）只做读取路由参数、组装 feature 与跳转；可复用的逻辑留在 feature 中。
- React 之外（命令宿主、快捷键）用 `lib/navigation.ts` 的 `navigate()`、`currentRoute()`。

## 5. UI 与文案

- shadcn 组件在 `src/components/ui/<name>/<Name>.tsx` 加 `index.ts`，源码归本仓库所有，按 [App 设计规范](../docs/design/app-ui.md) 修改样式。
- 颜色只来自 `src/index.css` 的 token；组件中出现颜色字面量会被测试拒绝。
- 不引入 i18n：App 的文案是中文，TUI 是英文；共享命令产出的 `Message` 由各端的 `labels.ts` 渲染，文案表覆盖全部 `messageKeys` 与 `commandIds`。
- 只被一个 feature 使用的 UI 留在该 feature 内；进入 `components/` 的前提是可跨 feature 复用。

## 6. 命名与格式

- `*.ts` kebab-case，`*.tsx` PascalCase，目录 kebab-case（`eslint-plugin-check-file`）。
- 跨目录导入用 `@/` 别名；导入顺序为 builtin、external、parent、sibling、index、`@/`（`import-x/order`，`pnpm lint:fix` 可自动排序）。
- 格式由 Prettier 统一（单引号、尾逗号、80 列；App 另用 `prettier-plugin-tailwindcss` 排序类名）。

## 7. 测试

- Vitest：单元、组件、hook 与 store 测试。fixture 来自协议 fixtures（`api/fixtures/v1`）或 `testing/session-builder.ts`，经真实 reducer 折叠；不 mock reducer。需要 Client 时用 `testing/fake-server.ts` 驱动真实的 `ElloClient`。组件测试用 `renderWithProviders`。
- Storybook（App）：共享组件与复杂交互组件补 `*.stories.tsx`，修改这些组件的行为或视觉时同步更新 stories。
- Playwright（App，`make test-live`）：真实 daemon 与真实模型下的跨页面流程、截图与真实浏览器中的 axe。依赖真实后端与副作用的流程写在这里，不在 Vitest 中伪造。
- TUI 的终端验收是 `python/tests/live/test_tui_pty.py`（PTY 中运行 `ello`）。

## 8. 命令

```bash
pnpm install
pnpm typecheck && pnpm lint && pnpm test      # make check 的 client 部分
pnpm --filter @ello/app dev                    # Web 版开发服务器；/ws 代理到本机 daemon
pnpm --filter @ello/app storybook
pnpm --filter @ello/tui build                  # ello 命令
```
