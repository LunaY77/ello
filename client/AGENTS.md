# Client 开发规范

> **Agent 速查卡**
> - **适用包**：`client/packages/app`（`@ello/app`）与 `client/packages/desktop-electron`（桌面端壳 Desktop）。
> - **核心架构**：`app -> features -> 共享层` 单向依赖，由 ESLint `import-x/no-restricted-paths` 强制拦截。
> - **实时同步**：Global Delta SSE（`GET /v1/events/stream` + `Last-Event-ID`，断流兜底 `GET /v1/events/changes`）+ 单会话 SSE。
> - **视觉与双语**：零颜色字面量、中英双语（`zh-CN` / `en`）、五态 Storybook 覆盖。
> - **关联文档**：[前端架构](../docs/frontend/client-architecture.md)、[DESIGN.md](../DESIGN.md)、[研发与测试 SOP](../docs/sop/development-and-qa.md)。

适用于 `client/` 下的 `@ello/app`（Web/桌面渲染层）与 `@ello/desktop-electron`（桌面端壳 Desktop）：客户端只经编译版 Go **Ello 服务端（`ello-server serve`）** 的 HTTP/SSE/WS 接口读写，不直接访问本地数据库或会话文件。

## 1. 包结构

```text
packages/app/src/
├── app/           应用入口、Provider、HashRouter 路由与 route module
├── features/      按业务领域组织；每个 feature 的 index.ts 是其唯一对外出口
├── components/    无业务归属、可跨 feature 复用的基础与布局组件
├── lib/           跨业务基础设施（强类型 API 客户端、桌面端桥接、i18n、快捷键、导航）
├── store/         客户端本地状态（Zustand）
├── hooks/  utils/  config/  testing/
```

更细的模块拆解见 [前端架构](../docs/frontend/client-architecture.md)。

## 2. 单向依赖

```text
app -> features -> components / hooks / lib / store / utils / config
```

- feature 之间只能通过彼此的 `index.ts` 导入，禁止深挖其他 feature 的内部文件；同一 feature 内部使用相对路径。
- feature 不导入 `app`；共享层（`components`、`hooks`、`lib`、`store`、`utils`、`config`）不导入 `features` 或 `app`。`testing/` 为测试装配辅助层，不受共享层 ESLint 禁令拦截（不进入生产构建产物）。
- **Electron IPC 3 处同步铁律**：在 `@ello/desktop-electron` 中新增、删除或改名任何 IPC 通道时，必须同时同步 `src/desktop-ipc.ts`、`src/preload.ts` 与 `sandbox: true` 单文件自包含入口 `src/preload-entry.ts`（并同步更新渲染层 `src/lib/desktop/`）。
- 需要组合两个 feature 时，在 `app/routes/` 的 route module 中拼装，被组合的组件预留 slot（如 `banner`、`footer`），不互相直接渲染。
- 被多个 feature 复用的能力应上提到 `lib`、`components` 或独立的公共 feature（如 `features/connection`）。
- 以上规则由 ESLint `import-x/no-restricted-paths` 守护，违规会导致 `make check` 失败。

## 3. 状态与数据同步

- **服务端状态**：由 `@tanstack/react-query` 管理。每个 `ConnectionSession` 独占一个 `QueryClient`，断开或切换服务端时销毁重建，防止跨实例数据泄漏。组件经 `useQuery` / `useInfiniteQuery` 读取，写操作统一经 `ConnectionSession` 发起并维护缓存一致性。
- **双通道实时同步**：
  - **通道一（全局控制面增量）**：`ChangeSyncBridge` 订阅 Global Delta SSE（`GET /v1/events/stream`，支持 `Last-Event-ID` 断点续传）；断流或首轮补齐时自动走 `GET /v1/events/changes` 兜底追平，按实体类型精准失效对应 query 并触发外发消息对账。
  - **通道二（单会话流式输出）**：`SessionStreamService` 订阅 `GET /v1/sessions/{id}/stream`，经 `eventsource-parser` 解析增量帧写入 `store/shell` 的 `drafts`；服务端落盘的会话记录仍是唯一事实来源。
- **客户端状态（Zustand）**：三个 store（`shell`、`prefs`、`ui`）均使用纯函数 `StateCreator` 按 slice 拆分（`slices/<name>/initial-state.ts`、`action.ts`、`selectors.ts`、`store.ts`、`index.ts`）。`store/shell` 仅保存 `connection`、`drafts`、`outgoing`；`store/ui` 对 `expanded` / `scroll` / `drafts` 做有界 LRU 管理并及时回收 `ObjectURL`。组件内用 `usePrefsStore(selector)`，React 之外用 `getPrefsState()`。
- **路由与凭据**：当前会话由路由决定（`config/paths.ts`、`lib/navigation.ts`），不写入 store；`lib/` 不反向导入 `store/`。API Token 不进 `localStorage` 与偏好 store：桌面端经 `lib/desktop/` 由 Electron 主进程受控存取，Web 端存 `sessionStorage`。
- 短暂的界面交互态（如“改名中”“正在连接”）保留在组件 `useState` 中；待发送队列状态放在 `store/shell` 的 `outgoing`。

## 4. 路由

- 统一使用 `createHashRouter`；所有路径与链接构造集中在 `src/config/paths.ts`，禁止在业务代码中硬编码路由字符串。
- `src/app/routes/*` 只负责读取路由参数、组装 feature 与跳转，可复用逻辑留在 feature 内部。
- 在 React 组件树之外（如全局快捷键、发送后跳转）统一调用 `lib/navigation.ts`：`navigate()` 专用于跳转会话，通用路由使用 `navigateTo()`，Bot 空间使用 `navigateBot()`。

## 5. UI、样式与多语言（i18n）

- 基础 UI 原语位于 `src/components/ui/<name>/<Name>.tsx`（配合 `index.ts`），基于 Radix UI 与 Tailwind CSS 4，遵循 [DESIGN.md](../DESIGN.md) 中的语义 Token 与交互约束。
- 颜色只允许引用 `src/index.css` 语义变量（配合 `color-mix()`）；业务 `.tsx` 中出现 `#hex` / `rgb()` / `hsl()` / `oklch()` 字面量会被 `no-color-literals.test.ts` 直接拦截，亮/暗双主题对比度由 `contrast.test.ts` 自动守卫。
- **中英双语（i18n）**：通过 `src/hooks/use-i18n.ts` 的 `useI18n()` 与 `src/lib/i18n/` 提供类型安全的双语能力（默认 `zh-CN`，支持切换 `en`，持久化在 `store/prefs` 的 `locale`）。统一使用 `t(key, vars?)`（字典强类型键）与 `pick({ zh, en })`（局部或后端结构化双语对象）双轨 API，不散落硬编码 `locale === 'zh-CN'` 分支；按钮表面不印快捷键文字（仅在 Tooltip 与菜单项右侧展示）。
- **桌面端原生视图避让**：弹出模态框、命令面板或覆盖右侧区域的浮层时，必须对称调用 `pushNativeBrowserOcclusion()` / `popNativeBrowserOcclusion()`，避免被 Electron 原生 `WebContentsView` 遮挡。

## 6. 命名与格式

- `*.ts` 使用 `kebab-case`，`*.tsx` 使用 `PascalCase`，目录使用 `kebab-case`（由 `eslint-plugin-check-file` 检查）。
- 跨目录导入统一使用 `@/` 别名；导入顺序为 builtin、external、parent、sibling、index、`@/`（`import-x/order`，可用 `pnpm lint:fix` 自动整理）。
- 代码格式由 Prettier 统一（单引号、尾逗号、80 列；`@ello/app` 配合 `prettier-plugin-tailwindcss` 自动排序类名）。

## 7. 测试分层

- **Vitest**：覆盖单元、组件、hook、store 与 Electron 主进程逻辑。接口测试使用 `testing/fake-backend.ts` 内存版 **本地假后端**（实现会话、记录、Global Delta SSE 与兜底增量接口），配合 `createTestShell` 与手动时钟；不碰真实网络或固定 `sleep`，不 mock `Shell` 或 `ApiClient`。
- **Storybook**：共享组件与复杂交互组件必须维护 `*.stories.tsx`（覆盖正常、空态、加载、错误与极端数据），改动视觉或行为时同步更新并通过 `make storybook-check`。
- **Playwright 离线冒烟（`./scripts/run-smoke.sh`）**：真实浏览器对接 `scripts/fake-backend.ts`，验证布局、滚动、快捷键、SSE 同步与多语言切换。
- **Playwright 真实后端全栈冒烟（`./scripts/run-fullstack-smoke.sh`）**：零模型费用启动编译版 Go `ello-server serve` 与临时 `ELLO_HOME`，验证前后端真实契约与 SSE 联调。
- **Playwright 真机全栈（`make app-live`）**：在临时 `ELLO_HOME` 启动编译版 Go `ello-server serve` 并调用真实模型验证主路径；改动 `lib/api`、`ConnectionSession` 或记录解析时务必运行一次。

## 8. 常用命令

```bash
pnpm install
pnpm typecheck && pnpm lint && pnpm test      # 根目录 make client-check 另含两个包的生产构建
make storybook-check                           # 构建 Storybook 并自动巡检亮/暗主题与 a11y
./scripts/run-smoke.sh                         # 动态端口运行 Playwright 离线冒烟测试
./scripts/run-fullstack-smoke.sh               # 动态端口运行零模型费编译版 Go ello-server serve 全栈冒烟
./scripts/run-live.sh app-live                 # 加载 .env.live 运行真实服务端全栈 E2E
pnpm --filter @ello/app gen:api                # 从 docs/openapi.json 生成前端 API 类型
pnpm --filter @ello/app dev                    # Web 版开发服务器（127.0.0.1:5173）
pnpm --filter @ello/app fake-backend           # 本地假后端（127.0.0.1:8765，token: dev-token）
pnpm --filter @ello/app storybook              # 启动 Storybook（端口 6006）
```
