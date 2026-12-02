# Client 开发规范

适用于 `client/` 下的 `@ello/app`（Web/桌面渲染层）与 `@ello/desktop-electron`（Electron 桌面壳层）：只经 Ello 服务的 HTTP API 读写。代码组织对齐团队的前端参考工程。

## 1. 包结构

```text
src/
├── app/           应用入口：入口、Provider、路由与 route module
├── features/      按领域承载实现；每个 feature 的 index.ts 是它对外的全部能力
├── components/    无业务归属、可跨 feature 复用的 UI
├── lib/           跨业务基础设施（HTTP API 客户端、Electron 桌面桥接、平台、快捷键、导航……）
├── store/         客户端状态
├── hooks/  utils/  config/  testing/
```

App 的具体目录见 [App 工程](../docs/modules/app.md#包结构)。

## 2. 单向依赖

```text
app -> features -> components / hooks / lib / store / utils / config
```

- feature 之间只能经对方的 `index.ts` 引用，不深挖别的 feature 的内部文件；同一 feature 内用相对路径。
- feature 不导入 `app`；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`、`testing`）不导入 `features` 与 `app`。
- 需要组合两个 feature 时，在 route module 里组装：被组合的组件留出 slot（例如 `banner`、`footer`），而不是互相渲染。
- 一个能力被多个 feature 使用时，上提到 `lib`、`components` 或独立的 feature（例如 `features/connection` 的 `Shell`）。
- 这些规则由 ESLint 的 `import-x/no-restricted-paths` 守住，违反即 `make check` 失败。

## 3. 状态与数据层

- 服务端状态由 `@tanstack/react-query` 管理：每个 `ConnectionSession` 独占一个 `QueryClient`，断开或切换服务时销毁重建，防止跨服务器数据泄漏。组件直接通过 `useQuery` / `useInfiniteQuery` + `useShell()?.api` 读取，写操作调用 `ConnectionSession` 方法并由其负责缓存更新与失效。
- 服务端的变更经长轮询 `GET /v1/changes` 到达 `ChangeSyncBridge`，按实体使对应 query 失效，并触发 `OutgoingDeliveryService` 对账；流式输出（`GET /v1/sessions/{id}/stream`）由 `SessionStreamService` 经 `eventsource-parser` 解析并写入 `store/shell` 的 `drafts`，记录仍是唯一事实来源。
- 三个 Zustand store（`shell`、`prefs`、`ui`）都采用纯函数 `StateCreator`（不使用 class 或 `flattenActions`），按 slice 组织：`slices/<name>/initial-state.ts`、`slices/<name>/action.ts`、`selectors.ts`、`store.ts`、`index.ts`。`store/shell` 只保留 `connection`、`drafts`、`outgoing`；`store/ui` 对 `expanded` / `scroll` / `drafts` 实施有界 LRU 并回收 `ObjectURL`。组件内用 `usePrefsStore(selector)`，React 之外用 `getPrefsState()`。
- 当前会话由路由决定（`config/paths.ts`、`lib/navigation.ts` 基于 `matchRoutes`），不进入 store；`lib/` 不反向导入 `store/`。
- token 不进 `localStorage` 与偏好 store：桌面版经 `lib/desktop/` 调用 Electron 主进程受控存取，Web 版放 `sessionStorage`（`features/connection/model/credentials.ts`）。
- 请求进行中的状态（改名中、正在连接）是组件内的 `useState`；待发消息的状态在 `store/shell` 的 `outgoing`。

## 4. 路由

- `createHashRouter`；全部 path 与 href 在 `src/config/paths.ts`，不硬编码路由字符串。
- route module（`src/app/routes/*`）只做读取路由参数、组装 feature 与跳转；可复用的逻辑留在 feature 中。
- React 之外（快捷键、发送成功后的跳转）用 `lib/navigation.ts` 的 `navigate()`。

## 5. UI 与多语言（i18n）

- shadcn 组件在 `src/components/ui/<name>/<Name>.tsx` 加 `index.ts`，源码归本仓库所有，按定型参考稿与设计 Token 维护样式。
- 颜色只来自 `src/index.css` 的 token；组件中出现颜色字面量会被 `no-color-literals.test.ts` 拒绝，亮/暗对比度由 `contrast.test.ts` 守卫。
- **多语言（i18n）**：通过 `src/lib/i18n/` 提供类型安全的双语支持（默认 `zh-CN`，支持切换 `en`，持久化于 `store/prefs` 的 `locale`）。界面文案统一经 `useI18n()` / `t()` 读取，不散落硬编码双语分支；按钮表面禁止印制快捷键文字（仅在 Tooltip 与菜单项右侧呈现）。
- 工作台采用三栏结构（可拖拽左栏 + 主区 + 可拖拽/可最大化右侧辅助栏），右侧采用「固定标签 + 可关闭动态标签 + `+` 启动器」混合模型；只被一个 feature 使用的 UI 留在该 feature 内，进入 `components/` 的前提是可跨 feature 复用。

## 6. 命名与格式

- `*.ts` kebab-case，`*.tsx` PascalCase，目录 kebab-case（`eslint-plugin-check-file`）。
- 跨目录导入用 `@/` 别名；导入顺序为 builtin、external、parent、sibling、index、`@/`（`import-x/order`，`pnpm lint:fix` 可自动排序）。
- 格式由 Prettier 统一（单引号、尾逗号、80 列；App 另用 `prettier-plugin-tailwindcss` 排序类名）。

## 7. 测试

- Vitest：单元、组件、hook 与 store 测试。服务端用 `testing/fake-backend.ts` 的内存假后端（按契约实现会话、记录、事件与长轮询），`createTestShell` 把它接成 `fetch` 并配上手动时钟；记录用 `testing/record-builder.ts` 构造。组件测试用 `renderWithProviders`。不碰真实网络、真实时钟，不写固定 sleep；不 mock `Shell` 或 `ApiClient`。
- Storybook：共享组件与复杂交互组件补 `*.stories.tsx`，修改这些组件的行为或视觉时同步更新 stories。
- Playwright（`make app-smoke`，不进 `make check`）：真实浏览器里对着 `scripts/fake-backend.ts` 的冒烟测试，只放 Vitest 测不到的东西（布局、滚动、CSP、跨源）。
- 真实服务端端到端（`ELLO_LIVE_API_KEY=<key> make app-live`，不进 `make check`）：`e2e/live/` 用 `playwright.live.config.ts`，自己在临时 `ELLO_HOME` 里起 `ello serve` 并在结束时停掉，调用真实模型；只断言主路径，不依赖模型回答的措辞。改了和服务端交互的代码（`lib/api`、`Shell`、记录解析）时跑一次。

## 8. 命令

```bash
pnpm install
pnpm typecheck && pnpm lint && pnpm test      # make client-check 另加 @ello/desktop-electron 与 @ello/app build
make storybook-check                           # 构建 Storybook 并对全部 story 做 light/dark + a11y 自动巡检
scripts/run-smoke.sh                           # 在动态空闲端口跑 Playwright 冒烟测试（app-smoke）
scripts/run-live.sh app-live                   # 加载 .env.live 并在动态端口跑真实服务端端到端测试
pnpm --filter @ello/app dev                    # Web 版开发服务器（127.0.0.1:5173）
pnpm --filter @ello/app fake-backend           # 假后端（127.0.0.1:8765，token dev-token）
pnpm --filter @ello/app storybook
```
