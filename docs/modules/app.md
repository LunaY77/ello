# App 工程

状态：已实现 Web 版（连接、登录、侧栏、transcript、composer 与补全、命令面板、设置、快捷键）与 Tauri 桌面壳（本机 daemon 的连接与转发、远端连接管理、目录选择、导出保存、外链）。本文件定义 `client/packages/app` 的技术栈、shadcn/ui 组件、主题 token 的共用方式、状态管理、会话命令注册表与命令面板启动器的代码契约、Tauri 桥接、连接管理、构建与测试；界面规范见 [App 设计规范](../design/app-ui.md)。

## 职责与边界

`@ello/app` 拥有：

- 一套 React 前端，打包为 Web 版（随 claw 镜像部署）和 Tauri 桌面版；
- 连接注册表：本机 daemon 与多个远端 claw 的连接、状态与切换；
- 界面状态：从 `@ello/client` 投影单向同步的 zustand store，以及界面偏好 store；
- composer 的 `/`、`@`、`$`、`!` 交互：消费 `@ello/client` 的会话命令注册表与排序函数，实现命令的界面回调（`CommandHost`）；
- 命令面板：App 独有的全局启动器及其注册表（只负责“去哪”）；
- Tauri 主进程（Rust）：发现并按需启动本机 daemon，把 Unix socket 上的 WebSocket 帧原样转发给 webview；读写远端连接配置与 token；导出文件的保存；
- webview 侧的 Tauri transport：实现 TS Client 的可注入 transport 接口；
- 界面组件（以源码引入的 shadcn/ui）、主题、快捷键与可访问性（按 [App 设计规范](../design/app-ui.md)）。

不负责：

- 协议方法、通知与 JSON-RPC envelope（[协议设计](../protocol/README.md)）；
- 请求关联、握手、订阅、revision 校验、重连与会话投影 reducer（TS Client，`@ello/client`）；
- 会话命令注册表、共享命令与排序函数的实现（`@ello/client`，契约见[会话命令注册表](#会话命令注册表)，由 App 与 TUI 共同消费）；
- Server 端认证、TLS 与 WSS 监听（远端 WSS 与认证设计）；
- daemon 的锁、发现与生命周期（[daemon 与 Launcher](daemon.md)）；App 只调用它提供的启动命令。

依赖方向：

```text
@ello/app（React 组件）
  -> src/store（zustand：投影的只读镜像、偏好、界面内存）
  -> @ello/client（Client、reducer、transport 接口、工具视图模型、命令注册表与排序）
       -> @ello/protocol（生成的类型与 schema）
  -> src/features/connection/api/tauri-transport.ts --invoke/Channel--> src-tauri（Rust）
                                                           -> ello-bridge crate --Unix socket--> daemon
```

组件不直接调用 `@tauri-apps/api`；所有 Tauri 调用集中在 `src/lib/tauri.ts`，Web 构建中不会被执行到。组件不直接调用 `ElloClient` 的读接口，只经 store 读取；写操作（请求）经 `ElloClient` 的方法发出。

## 技术栈

全部依赖写精确版本（不带 `^`/`~`），由 `client/pnpm-lock.yaml` 与 `src-tauri/Cargo.lock` 锁定。版本为实现时 npm 与 crates.io 上的最新稳定版（`client/packages/app/package.json` 为准）。代码组织、分层与命名对齐团队的前端参考工程（见[包结构](#包结构)）。

| 用途 | 选型 | 版本 | 理由 |
| --- | --- | --- | --- |
| UI 框架 | React、react-dom | 19.3.0 | streamdown 的 peer；TUI 已用 React |
| 类型 | TypeScript | 5.9.3 | 与 `@ello/protocol` 一致 |
| 构建 | Vite + `@vitejs/plugin-react` | 8.3.5 / 6.1.2 | Tauri 官方模板；同一产物供 Web 与桌面 |
| 路由 | `react-router` | 8.5.0 | `createHashRouter`；路径集中在 `config/paths.ts` |
| 样式 | Tailwind CSS + `@tailwindcss/vite` | 4.3.3 / 4.3.3 | shadcn/ui 与 streamdown 都基于 Tailwind 4 与同一组语义变量 |
| 组件 | shadcn/ui（源码引入，见下节） | CLI 4.22.1 | 组件源码进仓库，可以按设计规范直接改样式；底层是 Radix，焦点管理与 aria 现成可用 |
| 无样式原语 | `radix-ui` | 1.8.1 | shadcn 组件的依赖（统一包） |
| 命令菜单 | `cmdk` | 1.1.1 | shadcn `Command` 的依赖；combobox/listbox 角色、`aria-activedescendant`、输入法保护、分组与 loading 项现成 |
| 变体 | `class-variance-authority` | 0.7.1 | shadcn 组件的变体定义 |
| 动画 | `tw-animate-css` | 1.4.0 | shadcn 组件的进入/退出动画类 |
| Toast | `sonner` | 2.0.8 | shadcn `Sonner` 的依赖；内置 `aria-live` |
| 状态 | `zustand` | 5.0.16 | 见“状态管理” |
| Markdown | `streamdown`、`@streamdown/code`、`@streamdown/cjk` | 2.7.1 / 2.0.0 / 1.0.4 | 内置 remend 处理流式未闭合语法，Shiki 高亮 |
| 词级 diff | `diff` | 9.0.0 | 只用 `diffWords` 做配对行的词级高亮；hunk 由后端给出 |
| 图标 | `lucide-react` | 1.61.0 | shadcn 与 streamdown 同一套图标 |
| class 合并 | `clsx`、`tailwind-merge` | 2.1.1 / 3.7.0 | shadcn 的 `cn()`；满足 streamdown 的 `^3.6.0` |
| 桌面壳 | `@tauri-apps/api`、`@tauri-apps/cli` | 2.12.4 / 2.12.4 | 3.x 仍是 alpha |
| Tauri 插件 | `@tauri-apps/plugin-dialog`、`@tauri-apps/plugin-opener` | 2.8.3 / 2.7.2 | 执行目录选择；外链用系统浏览器打开 |
| 组件测试 | Vitest、jsdom、`@testing-library/react`、`@testing-library/user-event`、`@testing-library/jest-dom`、`axe-core` | 5.0.5 / 30.1.3 / 16.3.3 / 14.6.8 / 7.0.1 / 4.14.0 | Vitest 5 与 Vite 8 匹配 |
| 组件文档 | `storybook`、`@storybook/react-vite`、`@storybook/addon-a11y`、`@storybook/addon-docs` | 10.6.3 | 共享组件与复杂交互组件的 stories；a11y 面板 |
| E2E | `@playwright/test`、`@axe-core/playwright` | 1.54.2 / 4.14.0 | Web 版端到端、截图、真实浏览器里的 axe 与对比度检查；固定在与本机已安装 Chromium（rev 1181）匹配的版本 |
| 代码规范 | `eslint`、`typescript-eslint`、`eslint-plugin-import-x`、`eslint-plugin-check-file`、`eslint-plugin-react-hooks`、`eslint-plugin-react-refresh`、`eslint-plugin-playwright`、`prettier`、`prettier-plugin-tailwindcss` | 10.13.0 / 8.72.0 / 4.17.1 / 3.3.2 / 7.1.1 / 0.5.7 / 2.12.1 / 3.9.10 / 0.8.1 | 单向依赖、命名规则与导入顺序由 lint 守住 |

`shadcn` CLI 不进 `dependencies`：它只在添加或更新组件时以 `pnpm dlx shadcn@4.22.1 add <组件>` 运行，生成的源码按参考工程的组件目录约定移入 `src/components/ui/<name>/<Name>.tsx` 并加 `index.ts`，提交到仓库。不引入 `next-themes`（主题由偏好 store 管理）、`react-hook-form`（表单只有远端连接与登录两处）、`fuse.js`（排序函数见[会话命令注册表](#会话命令注册表)）。

Rust 侧（`src-tauri/Cargo.toml` 写 `=x.y.z`）：

| crate | 版本 | 用途 |
| --- | --- | --- |
| `tauri`、`tauri-build` | 2.12.1 / 2.7.1 | 桌面壳；不启用 `devtools` 以外的可选特性 |
| `tauri-plugin-dialog`、`tauri-plugin-opener` | 2.8.1 / 2.7.0 | 与前端插件配对；导出的保存对话框也由 Rust 侧经 dialog 插件打开 |
| `tokio` | 1.53.1 | `net`、`rt-multi-thread`、`sync`、`macros`、`process`、`time`、`fs` |
| `tokio-tungstenite` | 0.30.0 | WebSocket over Unix socket（`client_async`，不启用 TLS 特性） |
| `futures-util` | 0.3.34 | 拆分读写流 |
| `serde`、`serde_json` | 1.0.229 / 1.0.151 | 命令参数与事件 |
| `toml_edit` | 0.25.15 | 读写远端连接配置并保留用户注释 |
| `thiserror` | 2.0.21 | 桥接错误 |

工具链最低 Rust 1.90（tauri 2.12 的要求）。

## shadcn/ui

`client/packages/app/components.json`：

```json
{
  "$schema": "https://ui.shadcn.com/schema.json",
  "style": "new-york",
  "rsc": false,
  "tsx": true,
  "tailwind": { "config": "", "css": "src/index.css", "baseColor": "neutral", "cssVariables": true, "prefix": "" },
  "aliases": { "components": "@/components", "ui": "@/components/ui", "utils": "@/utils/cn", "lib": "@/lib", "hooks": "@/hooks" },
  "iconLibrary": "lucide"
}
```

`@/` 是 `src/` 的别名（`tsconfig.json` 的 `paths` 与 `vite.config.ts` 的 `resolve.alias`）。生成的组件位于 `src/components/ui/<name>/<Name>.tsx`（目录 kebab-case、文件 PascalCase，`index.ts` 导出），提交后归本仓库所有：按设计规范修改样式时直接改源码；更新时 `add --overwrite` 生成到临时位置，逐个审阅 diff 后合入，保留本地改动。

引入的组件（每个都列出调用方，没有调用方的组件不引入）：

| 组件 | 调用方 |
| --- | --- |
| `button` | 全部按钮；增加 `pill` 变体（新会话、登录的“连接”）与 `icon-sm` 尺寸（28px 图标按钮） |
| `dialog` | 设置对话框、图片预览 |
| `alert-dialog` | 删除确认、回退确认、删除远端确认 |
| `command` | 命令面板（`CommandDialog`、`CommandInput`、`CommandList`、`CommandGroup`、`CommandItem`、`CommandEmpty`、`CommandSeparator`） |
| `dropdown-menu` | 会话行“更多”、SessionHeader 会话操作、思考强度与模型药丸（`DropdownMenuRadioGroup`）、执行目录选择器、侧栏底部的连接菜单 |
| `context-menu` | 会话行右键菜单（与“更多”菜单共用菜单项定义） |
| `tooltip` | 图标按钮的名称提示与快捷键提示、状态点 |
| `sheet` | 窄屏侧栏抽屉 |
| `tabs` | 设置对话框的分区导航（`orientation="vertical"`） |
| `radio-group` | 设置“外观”的主题 |
| `checkbox`、`label`、`input` | Web 登录页、远端连接表单 |
| `collapsible` | 思考块、工具行、工具组、执行目录组、超长用户消息 |
| `separator` | 设置对话框、菜单 |
| `skeleton` | 会话列表与 transcript 的加载骨架 |
| `kbd` | 命令面板、快捷键对话框、侧栏“新会话”与“搜索”、tooltip、空状态中的快捷键 |
| `sonner` | Toast |

生成后对源码的改动：

- `sonner.tsx`：去掉 `next-themes` 的 `useTheme`，从偏好 store 读取生效主题。
- `command.tsx`：`CommandDialog` 增加视觉隐藏的 `DialogTitle`/`DialogDescription`（Radix 要求，§命令面板的 aria），`Command` 根元素设 `vimBindings={false}`、`shouldFilter={false}`（过滤与排序由 `rankItems` 完成，cmdk 只负责渲染与键盘）、`loop`。
- 所有组件的 `focus-visible` 样式统一为 2px `ring` 加 2px 偏移（设计规范 §7）。
- 圆角、尺寸、阴影按设计规范 §1.4 调整（例如 `CommandItem` 36px、`rounded-lg`）。

composer 的补全浮层（`/`、`@`、`$`）不用 `command` 或 `popover`：焦点必须留在 textarea，cmdk 自带输入框、Popover 会移走焦点。它是 `features/session/components/composer/CompletionList.tsx` 中的一个 listbox 组件，由 textarea 的 `aria-activedescendant` 驱动。

## 主题 token 与 streamdown 共用

`src/index.css` 是唯一的样式入口（`Main.tsx` 只导入它）：

```css
@import "tailwindcss";
@import "tw-animate-css";
@import "streamdown/styles.css";

/* 让 Tailwind 扫描 streamdown 及插件编译产物中的类名；路径相对本文件，指向 @ello/app 的 node_modules */
@source "../node_modules/streamdown/dist/*.js";
@source "../node_modules/@streamdown/code/dist/*.js";
@source "../node_modules/@streamdown/cjk/dist/*.js";

@custom-variant dark (&:is(.dark *));

:root {
  --radius: 0.857rem;            /* 12px @ 14px 根字号 */
  --background: #ffffff;
  --foreground: #1a1a1a;
  /* … 设计规范 §1.1 的全部亮色 token … */
}

.dark {
  --background: #0a0a0a;
  --foreground: #f0f0f0;
  /* … 全部暗色 token … */
}

@theme inline {
  --color-background: var(--background);
  --color-foreground: var(--foreground);
  /* shadcn 的全部语义色：card、popover、primary、secondary、muted、accent、destructive、border、input、ring、sidebar-* */
  --color-success: var(--success);
  --color-warning: var(--warning);
  --color-diff-add-bg: var(--diff-add-bg);
  /* … diff 的 6 个 token … */
  --radius-sm: calc(6rem / 14);   /* sm 6px、md 8px、lg 12px、xl 16px，设计规范 §1.4 */
  --radius-md: calc(8rem / 14);
  --radius-lg: var(--radius);
  --radius-xl: calc(16rem / 14);
  --font-sans: …;
  --font-mono: …;
  --spacing: calc(4rem / 14);
  --text-2xs: calc(11rem / 14);
  /* text-xs … text-xl 按设计规范 §1.3 覆盖 */
}
```

- 变量名与 shadcn 的 `new-york` 模板一致，因此 shadcn 组件和 streamdown 的 `bg-sidebar`、`bg-muted`、`text-muted-foreground`、`border-border`、`bg-primary`、`text-primary` 直接读取同一组值，App 不为 streamdown 另设变量。
- 颜色写 hex（而不是 shadcn 模板的 oklch）：对比度测试按 hex 计算，避免色彩空间换算误差。
- 暗色只有 `.dark` 一个开关，加在 `<html>` 上。
- 设计规范 §1.1 之外的颜色不进入这个文件；组件中出现颜色字面量视为缺陷（Vitest 中的源码扫描测试守住，见测试要点）。

## 状态管理

用 zustand 5，三个 store，各自只有一个写入方：

| store | 目录 | 内容 | 唯一写入方 | 持久化 |
| --- | --- | --- | --- | --- |
| 连接投影 | `src/store/connections/` | 每个连接的 `ElloClient` 状态快照（连接状态、会话列表投影、已订阅会话的投影） | `bindClient()` 同步桥 | 否 |
| 偏好 | `src/store/prefs/` | 主题、侧栏、字号、最近访问等 | 偏好 store 自己的 action | `localStorage` 的 `ello.prefs` |
| 界面内存 | `src/store/ui/` | 草稿、展开状态、滚动位置、浮层开关 | 界面内存 store 自己的 action | 否 |

偏好与界面内存按参考工程的 slice 结构组织：每个 slice 一个目录，`initial-state.ts` 定义状态与缺省值，`action.ts` 是持有 `set` 的 action 类（`XxxActionImpl`，公开类型为 `Pick<Impl, keyof Impl>`）；`store.ts` 用 `flattenActions` 合并各 slice，`selectors.ts` 放常用 selector，`index.ts` 是对外入口。组件内用 `usePrefsStore(selector)`、`useUiStore(selector)`，React 之外（命令宿主、快捷键处理器）用 `getPrefsState()`、`getUiState()`。偏好的 slice 是 `appearance`（主题、字号）、`layout`（侧栏、目录组折叠）、`history`（缺省执行目录、最近访问）；界面内存的 slice 是 `drafts`（草稿与草稿参数）、`view`（展开、滚动）、`overlays`（命令面板、对话框、esc 防误触时刻）。

### 连接投影：从 reducer 单向同步

`@ello/client` 的 reducer 是连接与会话数据的唯一事实源。连接投影 store 只是它的只读镜像，不保存任何 reducer 之外的事实，也不提供 setter：

```ts
// src/store/connections/store.ts
import type { ClientState, ElloClient } from "@ello/client";   // ClientState：Client 的 getSnapshot() 返回类型

interface ConnectionsState {
  views: Readonly<Record<string, ClientState>>;   // key 为连接 ID（"local"、"remote:<name>"、"origin"）
}

const store = createStore<ConnectionsState>()(() => ({ views: {} }));   // 不导出

/** 把一个 Client 的快照同步进 store：订阅 client，在 requestAnimationFrame 中写入最新快照；返回解绑函数（解绑时删除该连接的条目）。 */
export function bindClient(id: string, client: ElloClient): () => void;

/** 组件读取投影的唯一入口；selector 返回 ClientState 中的引用，不复制。 */
export function useConnectionView<T>(id: string, selector: (s: ClientState) => T): T;

/** 跨连接的读取（侧栏的连接卡片、命令面板的会话搜索）。 */
export function useConnections<T>(selector: (views: ConnectionsState["views"]) => T): T;
```

不变量与守护方式：

- **单向**：数据只从 `client.getSnapshot()` 流向 store。`store` 不导出，模块只导出 `bindClient` 与两个读 hook，其他模块在类型上无法写入。所有写操作（提交输入、中断、删除、`session.update`……）调用 `ElloClient` 的方法，结果经 reducer 回到 store。
- **不复制**：`bindClient` 写入的是 `getSnapshot()` 返回的同一个引用；reducer 的结构共享因此直接传到组件，`React.memo` 与 selector 的引用比较有效。
- **按帧合并**：一个 rAF 内的多次通知只写一次 store；两帧之间 selector 读到的引用不变。reducer 本身不节流。
- **一致**：rAF 回调执行后 `views[id] === client.getSnapshot()`；测试直接断言这一点。
- **乐观状态**：发送中、正在中断、删除中等请求进行中的状态是组件内的 `useState`（请求的 Promise 决定），不进入连接投影 store。

### 偏好 store

```ts
// src/store/prefs —— zustand persist 中间件，name "ello.prefs"，version 1；三个 slice 的状态合起来
type PrefsState = {
  theme: "system" | "light" | "dark";
  fontSize: number;                                   // 12..18，缺省 14；Web 版不暴露设置，恒为 14
  sidebar: { collapsed: boolean; width: number };     // width 220..400，缺省 280
  collapsedGroups: Record<string, true>;              // key `${connectionId}\n${cwd}`
  lastCwd: string | null;                             // 本机新会话的缺省执行目录
  lastSession: Record<string, string>;                // 连接 ID -> 最近打开的会话 ID（切换连接、空路由时恢复）
  recentSessions: { connectionId: string; sessionId: string; at: number }[];   // 最多 20 条，新的在前
};
```

- 每个字段的消费方：`theme`/`fontSize` → `index.html` 首帧脚本、主题 provider、设置“外观”；`sidebar` → 布局；`collapsedGroups` → 执行目录组；`lastCwd` → 执行目录选择器；`lastSession` → 连接切换与路由恢复；`recentSessions` → 命令面板的“最近”组与会话排序。
- action 校验取值范围（越界钳制），读取时 `version` 不等于 1 的数据直接丢弃，回到缺省值；持久化数据逐字段校验（`sanitize.ts`）。
- token 不进入偏好 store（Web 版的 token 由 `features/connection/api/web.ts` 单独存取）。

### 界面内存 store

```ts
// src/store/ui —— 三个 slice 的状态合起来
type UiState = {
  drafts: Record<string, Draft>;                       // key `${connectionId}/${sessionId | "new"}`；Draft = { text, images }
  draftParams: Record<string, DraftParams>;            // 连接 ID -> 新会话草稿的模型与思考强度
  draftCwd: Record<string, string | null>;             // 连接 ID -> 新会话草稿的执行目录
  expanded: Record<string, boolean>;                   // key `${sessionId}/${blockKey}`；思考块、工具行、工具组的用户展开状态
  scroll: Record<string, number>;                      // key `${connectionId}/${sessionId}`；切回会话时恢复滚动位置
  palette: { open: boolean; returnFocus: HTMLElement | null; initialPage: 'sessions' | null };
  dialog: 'settings' | 'shortcuts' | null;
  dismissedAt: number;                                 // 最近一次关闭浮层的时刻（esc 防误触）
};
```

当前连接与当前会话不进入任何 store：它们由 hash 路由决定（react-router 的 `createHashRouter`，路径在 `config/paths.ts`；组件用 `lib/navigation.ts` 的 `useRoute()`，React 之外用 `currentRoute()` 与 `navigate()`），路由是唯一事实源。

## 包结构

代码组织对齐团队的前端参考工程：`app/` 是外壳与路由，`features/` 按业务领域承载实现，`components/` 只放无业务归属的共享 UI，`lib/` 是跨业务基础设施，`store/` 是客户端状态。依赖单向：

```text
app/routes -> features -> components / hooks / lib / store / utils / config
```

规则（ESLint 的 `import-x/no-restricted-paths` 守住，违反即 `make check` 失败）：

- feature 之间只能经对方的 `index.ts` 引用，不深挖别的 feature 的内部文件；
- feature 不导入 `app`；`components`、`hooks`、`lib`、`store`、`utils`、`config` 不导入 `features` 与 `app`；
- 页面组装在 `app/routes`：route module 读取路由参数、把一个 feature 的组件放进另一个 feature 留出的位置（例如 `SessionView` 的 `banner`、`Sidebar` 的 `footer`），feature 之间因此不互相渲染；
- 路由字符串只从 `config/paths.ts` 取；
- `*.ts` 用 kebab-case，`*.tsx` 用 PascalCase，目录 kebab-case（`eslint-plugin-check-file`）；导入顺序为 builtin、external、parent、sibling、index、`@/`（`import-x/order`）；格式由 Prettier（`prettier-plugin-tailwindcss` 排序类名）统一。

```text
client/packages/app/
├── package.json              # @ello/app；scripts 见“构建”
├── components.json           # shadcn 配置
├── eslint.config.js          # 单向依赖、命名、导入顺序、hooks、playwright 规则
├── .prettierrc               # 与参考工程一致：单引号、尾逗号、80 列，Tailwind 类名排序
├── index.html                # 首帧主题与字号脚本（public/theme-boot.js）、CSP
├── vite.config.ts            # React、Tailwind 插件、@ 别名；dev/preview 把 /ws 代理到 ELLO_DEV_SERVER 或本机 daemon socket
├── vitest.config.ts          # jsdom；setup 为 src/testing/setup-tests.ts
├── playwright.config.ts      # E2E：临时 ELLO_HOME 的 daemon + vite preview（见“需要真实 Server 的验收”）
├── .storybook/               # main.ts、preview.tsx
├── e2e/                      # Playwright：global-setup.ts、fixtures.ts、tests/*.spec.ts
├── src/
│   ├── Main.tsx              # 入口：创建连接（createConnectionEnv）、挂载 <App>
│   ├── index.css             # 唯一样式入口：设计 token、Tailwind 主题映射
│   ├── app/
│   │   ├── App.tsx           # AppProvider + AppRouter
│   │   ├── AppProvider.tsx   # 错误边界、ConnectionProvider、Tooltip、主题、Toast、播报区、确认对话框
│   │   ├── AppRouter.tsx     # createHashRouter；登记 lib/navigation 的 navigator
│   │   ├── use-global-shortcuts.ts
│   │   └── routes/           # Root（两栏外壳、浮层、登录跳转）、Index、Session、Draft、Login
│   ├── config/               # paths.ts（路由 path 与 href、parseRoute）、env.ts（版本、WS 路径）
│   ├── features/
│   │   ├── connection/       # 连接注册表、Tauri/Web transport、ConnectionProvider 与 hooks、横幅、状态行、登录表单
│   │   ├── commands/         # AppCommandHost、共享命令注册表单例、中文文案表（labels.ts）、会话操作（重命名、导出、删除）
│   │   ├── sessions/         # 侧栏：会话列表（按执行目录分组、日期分段）、会话行与菜单
│   │   ├── session/          # 会话视图：header、transcript、工具行与 diff、composer 与补全、草稿视图
│   │   │   ├── api/          # 基于 ElloClient 的 hooks：useOpenSession、useModels、useCompletion
│   │   │   ├── model/        # 纯函数：transcript 块、diff、补全 provider、图片校验、思考尾部
│   │   │   └── components/   # SessionView、DraftView、SessionHeader、transcript/、tools/、composer/
│   │   ├── palette/          # 启动器注册表（launcher.ts）、内置来源（sources.ts）、CommandPalette、后台预读
│   │   └── settings/         # 设置对话框、快捷键对话框
│   ├── components/
│   │   ├── ui/               # shadcn 组件：<name>/<Name>.tsx + index.ts
│   │   ├── layouts/          # AppShell（两栏、窄屏抽屉、skip link）、ResizeHandle、useShellChrome
│   │   ├── announcer/        # 全局 aria-live 状态区与 announce()
│   │   ├── confirm/          # 确认对话框与 confirm()
│   │   ├── errors/           # ErrorBoundary、MainErrorFallback
│   │   ├── inline-edit/      # 原地编辑（会话行、标题的重命名）
│   │   └── status/           # 状态点、呼吸点、运行状态文字
│   ├── hooks/                # use-delayed（超过 300ms 才显示骨架）、use-now（计时）
│   ├── lib/                  # tauri.ts（唯一调用 @tauri-apps/api）、keymap、navigation、platform、errors（错误码文案）、clipboard、links、theme/
│   ├── store/                # connections/、prefs/、ui/（slice 结构）、utils/flatten-actions.ts、types.ts
│   ├── testing/              # setup-tests、RenderWithProviders、FakeServer、协议 fixtures、SessionBuilder
│   └── utils/                # cn、format（相对时间、计时）、path、clamp
└── src-tauri/                # 桌面壳（见“Tauri 桥接”）
    ├── Cargo.toml            # workspace：成员 bridge 与 app
    ├── tauri.conf.json
    ├── tauri.macos.conf.json # macOS 叠加标题栏
    ├── capabilities/main.json
    ├── bridge/               # ello-bridge：不依赖 tauri 的纯 tokio crate
    └── src/                  # ello-app：tauri 命令、连接表、Channel 转发、导出保存
```

每个 feature 的 `index.ts` 是它对外的全部能力；只被一个 feature 使用的 UI 留在该 feature 内，可跨 feature 复用的才进入 `components/`。

`ello-bridge` 独立成 crate 的理由：桥接逻辑的集成测试不需要 webkit2gtk 等 GUI 依赖，在任何有 Rust 工具链的机器上都能 `cargo test`；`ello-app` 只做 Tauri 胶水。

## Tauri 桥接

### 转发方式

webview 调用 Tauri 命令发帧，Rust 用 `tauri::ipc::Channel` 把收到的帧推给 webview。

- 采用 `Channel`：Tauri 2 为流式数据提供的原生机制，按 `send` 顺序投递（JS 侧对乱序到达做缓冲），大消息自动走 fetch 通道；每个连接一个 Channel，天然按连接路由。
- 不用全局 event（`emit`）：event 是广播语义，需要自己按连接 ID 过滤，也不保证大负载的性能。
- 不用自定义 URI 协议：它是请求/响应模型，表达不了 Server 主动推送的通知与 server request。

Rust 不解析 JSON-RPC：帧以 UTF-8 文本原样进出，握手、请求关联与重连都由 webview 中的 `@ello/client` 完成。协议演进因此不需要改 Rust。

### 命令契约

webview 侧由 `src/lib/tauri.ts` 封装，Rust 侧在 `src-tauri/src/commands.rs` 与 `export.rs`：

```rust
/// 连接本机 daemon 的 Unix socket 并完成 WebSocket 升级；返回连接 ID，之后的帧与关闭事件经 `events` 推送。
/// `start` 为 true 时，socket 不可连接则先执行 `ello daemon start`；为 false 时直接返回 `DaemonNotRunning`。
#[tauri::command]
async fn daemon_connect(webview: Webview, start: bool, events: Channel<BridgeEvent>) -> Result<String, BridgeError>;

/// 向连接写一帧文本。返回时帧已交给写任务（有界队列满时等待）。
#[tauri::command]
async fn daemon_send(connection_id: String, frame: String) -> Result<(), BridgeError>;

/// 主动关闭连接；未知 ID 视为已关闭，直接返回 Ok。
#[tauri::command]
async fn daemon_close(connection_id: String) -> Result<(), BridgeError>;

/// 本机 daemon 的信息：ELLO_HOME 与 socket 路径（设置页显示）。
#[tauri::command]
fn local_info() -> Result<LocalInfo, BridgeError>;

/// 远端连接配置的读写（见“远端连接与 token”）。
#[tauri::command] fn remotes_list() -> Result<Vec<RemoteSummary>, BridgeError>;
#[tauri::command] fn remote_save(remote: RemoteInput) -> Result<(), BridgeError>;
#[tauri::command] fn remote_delete(name: String) -> Result<(), BridgeError>;
#[tauri::command] fn remote_token(name: String) -> Result<String, BridgeError>;

/// 弹出系统保存对话框（缺省文件名为 `name` 的最后一段），把 `content`（最大 64 MiB）写入所选路径。
/// 返回写入的路径；用户取消时返回 None。
#[tauri::command]
async fn export_save(app: AppHandle, name: String, content: String) -> Result<Option<String>, BridgeError>;
```

```rust
#[derive(Serialize, Clone)]
#[serde(tag = "type", rename_all = "snake_case")]
enum BridgeEvent {
    Frame { data: String },                          // 一帧完整的 JSON-RPC 文本
    Closed { code: Option<u16>, reason: String },    // 连接结束；之后不会再有事件
}

#[derive(Serialize, Debug, thiserror::Error)]
#[serde(tag = "kind", rename_all = "snake_case")]
enum BridgeError {
    DaemonNotRunning,                        // start = false 且 socket 不存在或拒绝连接
    DaemonUnavailable { message: String },   // 找不到 ello 命令、启动命令失败或超时
    ConnectFailed { message: String },       // socket 存在但连接或 WebSocket 升级失败
    NotConnected,                            // send 时连接已关闭或 ID 未知
    Config { message: String },              // 远端配置文件不可读或格式错误
    Io { message: String },                  // 导出文件写入失败
}

struct LocalInfo { ello_home: String, socket: String }
struct RemoteSummary { name: String, url: String, has_token: bool }
struct RemoteInput { name: String, url: String, token: Option<String> }  // token 为 None 表示不修改
```

`BridgeError` 是 App 进程内的错误，不进入协议，也不分配错误码；`tauri-transport.ts` 把它转换为 `Error` 并设置字符串 `code`（`DaemonNotRunning` → `code = "daemon_not_running"`），Client 原样保留在 `ConnectFailure.transport.code` 中（[TS Client 的 Transport](client.md#transport)），界面据此区分文案（`daemon_not_running` → “本机服务未运行”横幅）。

`export_save` 由 Rust 打开保存对话框并写文件，webview 不能指定写入路径：即使 webview 中的内容被注入脚本，也只能触发一次需要用户确认的保存。这是 App 唯一的写文件入口，不授予 fs 插件。

### 桥接行为规则

- **一连接一 Client**：每个 `daemon_connect` 建立一条独立的 socket 连接，连接表 `HashMap<String, Connection>` 由 `connections.rs` 持有，记录写队列发送端、所属 webview label 与读任务句柄。
- **读**：一个 tokio 任务读 WebSocket 消息。Text 帧转为 `BridgeEvent::Frame`；Ping/Pong 由 tungstenite 处理；Binary 帧不属于协议，读任务以 1003 关闭连接并发出 `Closed`。连接结束（daemon 关闭、读错误、EOF）时发出唯一一次 `Closed`，再从连接表移除。`Closed` 是连接结束的唯一信号。
- **写**：每连接一个写任务，从容量 256 的 `mpsc` 队列取帧，逐帧 `send`。所有写入都经过这一个任务，帧不会交错。队列满时 `daemon_send` 等待，形成背压。
- **Channel 投递失败**：`Channel::send` 返回错误说明 webview 已不在（关闭或重载），读任务关闭这条 socket 连接并退出，不重试、不缓冲。webview 重新加载后由 `@ello/client` 重新连接并从快照恢复。
- **webview 重载**：监听 webview 的页面加载开始事件，关闭该 webview label 下的全部连接，避免旧页面的连接成为孤儿。
- **帧大小**：tungstenite 的 `max_message_size` 与 `max_frame_size` 不小于协议的 `MAX_OUTBOUND_FRAME`（129 MiB，[协议 v1](../protocol/README.md)），不截断任何帧（截断会破坏 JSON-RPC）。上限覆盖 `session.export` 的 64 MiB 内容加 envelope（[会话操作](session-ops.md#协议需求)）与 JSON 转义，以及 base64 后约 5 MB 的图片输入。
- **关闭**：`daemon_close` 发送 1000 Close 帧并等待读任务结束，最长 2s，超时则直接丢弃连接。应用退出时关闭全部连接。
- **并发**：命令可以并发调用；连接表用 `tokio::sync::Mutex`，只在增删条目时持有，不跨 socket IO 持有。

### daemon 发现与启动

`ello-bridge::daemon` 负责：

```rust
pub struct DaemonPaths { pub ello_home: PathBuf, pub socket: PathBuf }

/// 按 `ELLO_HOME` 环境变量（缺省 `~/.ello`）得到 socket 路径 `<ELLO_HOME>/run/daemon.sock`。
pub fn resolve_paths() -> Result<DaemonPaths, BridgeError>;

/// socket 可连接时直接返回；否则 start 为 true 时执行 `ello daemon start` 并等待它退出再连接，为 false 时返回 DaemonNotRunning。
pub async fn connect(paths: &DaemonPaths, start: bool) -> Result<UnixStream, BridgeError>;
```

- App 只调用 `ello daemon start`，它的语义（幂等、失败时退出 1 且 stderr 为根因、并发安全）由 [daemon 与 Launcher §对 App 的契约](daemon.md#对-app-的契约)给出；App 不实现锁、健康探测或启动逻辑。
- **超时 30 s**：启动器自身上限约 20 s 加一次探测，开发检出首次 `uv run` 可能更久。超过 30 s 时 App 结束它启动的那个 `ello` 进程（不处理 daemon 本身：daemon 已脱离时由它自己的生命周期管理），返回 `DaemonUnavailable { message: "启动本机服务超时（30 s）" }`。
- 非零退出时把 stderr 最后 20 行放进 `DaemonUnavailable.message`。
- `ello` 取环境变量 `ELLO_CLI`，没有时从 `PATH` 查找。找不到时返回 `DaemonUnavailable`，文案提示安装方式。TODO：从 macOS Dock 启动时 `PATH` 不含用户 shell 的路径，打包发布时再定 `ello` 的定位方式。
- **何时 `start = true`**：`tauri-transport.ts` 的 connector 以 `reason !== "auto"` 决定 `start`：首次连接（`initial`）与用户点击“重试”“启动”（`user`）时为 true；TS Client 的自动重连（`auto`）为 false（用户可能刚执行了 `ello daemon stop`，自动重连不应把它拉起）。`ConnectReason` 见 [TS Client 的 Transport](client.md#transport)。
- 连接成功后，协议握手（版本、daemon ID、`ELLO_HOME` 身份）由 `@ello/client` 完成，Rust 不参与。daemon ID 变化后的重新订阅同样由 Client 完成（[daemon 与 Launcher §对 Client 的需求](daemon.md#对-client-的需求)），App 只按设计规范 §4.6 重建界面。

### 窗口

`tauri.conf.json` 的 `app.windows[0]`：`label: "main"`、`width: 1200`、`height: 800`、`minWidth: 720`、`minHeight: 480`、`dragDropEnabled: false`、`zoomHotkeysEnabled: false`（缩放由 App 改根字号，设计规范 §1.3）。

`tauri.macos.conf.json`（Tauri 按平台合并）重复同一窗口配置，并加 `titleBarStyle: "Overlay"`、`hiddenTitle: true`、`trafficLightPosition: { x: 16, y: 18 }`。拖动区用 `data-tauri-drag-region`，需要 capability `core:window:allow-start-dragging`。Linux 与 Windows 使用原生标题栏。

### 不引入 TCP 监听

这是硬约束，由 reviewer 逐项检查：

- 生产构建的前端通过 Tauri 的自定义 URI 协议加载，不启动任何本地 HTTP 服务；不使用 `tauri-plugin-localhost`。
- Rust 代码中不出现 `TcpListener` 或 `UnixListener`：Unix socket 只用 `UnixStream` 作客户端。
- `tauri dev` 时 Vite 开发服务器监听 localhost，这只存在于开发模式。
- 桌面验收时在 App 运行期间检查 `ss -ltnp`，确认 App 进程没有监听端口。

### 安全配置

- CSP（`tauri.conf.json` 与 Web 版 `index.html` 的 meta）：`default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; connect-src 'self' ipc: http://ipc.localhost wss:; object-src 'none'; frame-src 'none'`。`style-src` 的 `unsafe-inline` 是 Shiki 行内着色所需；Web 版的 `connect-src` 是 `'self' wss:`。`index.html` 的首帧脚本是外部文件 `theme-boot.js`（`script-src 'self'` 不允许内联脚本）。
- capabilities 只授予 `main` 窗口：`core:default`、`core:window:allow-start-dragging`、上面列出的 App 命令、`dialog:allow-open`、`opener:allow-open-url`、`opener:allow-reveal-item-in-dir`（导出完成 Toast 的“在文件夹中显示”）。不授予 fs、shell 插件。
- `dragDropEnabled: false`：拖放交给 HTML5 事件处理，桌面与 Web 走同一段代码（Composer 的图片拖放）。

## 连接管理

### ConnectionRegistry

`features/connection/api/registry.ts` 的 `ConnectionRegistry` 持有全部连接，负责它们的创建、替换与关闭，并对每个连接调用 `bindClient()`。

```ts
type ConnectionKind = "local" | "remote" | "origin";   // 本机 daemon / 桌面版的远端 / Web 版的同源 Server

interface ConnectionEntry {
  id: string;            // "local"、"remote:<name>"、"origin"；出现在路由中
  label: string;         // 连接卡片显示：“本机”、远端名称、Web 版为页面 host
  kind: ConnectionKind;
  client: ElloClient;    // @ello/client 的实例，每个连接一个
}

interface ConnectionRegistry {
  entries(): readonly ConnectionEntry[];      // 稳定顺序：local、远端按配置顺序；Web 版只有 origin
  get(id: string): ConnectionEntry | undefined;
  subscribe(listener: () => void): () => void;  // 条目增删时通知；侧栏连接卡片与命令面板用 useSyncExternalStore 读取
  reloadRemotes(): Promise<void>;             // 设置页保存或删除远端后调用
}
```

| 形态 | 连接来源 |
| --- | --- |
| 桌面版 | `local`（Tauri transport）+ 远端配置中的每一项（`@ello/client` 的 WSS transport，token 由 `remote_token` 取得） |
| Web 版 | 只有 `origin`：`wss://<location.host>/<WSS 路径>`（开发与测试时为 `ws://`），token 来自登录页 |

- 条目（id、label、kind）是 registry 自己的事实；连接状态与会话数据只在 `@ello/client` 中，经连接投影 store 读取。两者不重叠。
- 启动时全部连接并行建立；一个连接失败不影响其他连接。
- 远端配置变更后，`reloadRemotes` 关闭被删除或被修改的连接（解绑并删除其投影）、建立新的连接；未变的连接不受影响。
- 当前路由指向的连接不存在时（例如远端被删除），路由到第一个连接的草稿。
- **连接期限**：本机连接构造 `ElloClient` 时 `connectTimeoutMs` 不小于 35_000，因为 `daemon_connect(start=true)` 最长等 `ello daemon start` 30 s（见[daemon 发现与启动](#daemon-发现与启动)）；远端连接用缺省的 10 s。

### 远端连接与 token

桌面版的远端连接配置在 `<ELLO_HOME>/remotes.toml`，与 Server 的 `config.toml` 分开（App 会写它，Server 配置只读）：

```toml
[remotes.claw]
url = "wss://claw.example.com/ws"
token = "..."
```

- 读写在 `ello-bridge::remotes`（`toml_edit`）：保留用户的注释与未知键；先写同目录下 0600 的临时文件再改名，权限保持 0600。
- 名称为 1–40 个小写字母、数字或 `-`，连接 ID 为 `remote:<name>`；地址必须是 `wss://`，本机回环地址允许 `ws://`（开发与测试）。新增时必须给出 token，编辑时 token 留空表示不修改。
- token 只在 Rust 侧读写磁盘；webview 在建立该远端连接时调用 `remote_token` 取得，只保存在该连接的内存中，不写入 `localStorage`、日志或错误详情。
- 设置的“连接”分区（`features/settings/components/ConnectionsTab.tsx`）列出本机与每个远端，新增与编辑在内联表单中完成：保存前以填写的地址与 token 试连一次（握手成功才保存），失败时表单保留并显示错误；删除前确认。保存或删除后调用 `ConnectionEnv.reloadRemotes()`，注册表关闭被删除或地址、token 变化的连接，建立新的连接，未变的连接不受影响。
- 远端连接用 `@ello/client` 的浏览器 WebSocket transport 直连，token 随握手发送；远端会话的执行目录由 Server 使用 workspace，草稿不显示执行目录选择器。

Web 版：

- 页面与 `/ws` 由 `ello-server serve --profile remote` 同源提供（`[remote].app_dir`），或由反向代理同源提供。
- token 来自登录页。勾选“在此设备上记住”时存 `localStorage`，否则存 `sessionStorage`（同一标签页刷新后仍能恢复会话，关闭标签页即失效）。
- 认证失败时路由到 `/login`，登录页显示错误并保留输入；连接成功后回到上次的会话或草稿。设置中的“退出”清除保存的 token 并回到登录页。
- token 随协议握手请求发送（握手参数，见[对远端认证的需求](#对远端认证的需求)）。

## 会话命令注册表

作用于当前会话的命令（composer 的 `/` 命令）定义在 `@ello/client`（`client/packages/client/src/commands/`），TUI 与 App 共用同一份清单、参数与执行规则；两端只实现界面回调 `CommandHost`（确认、保存文件、打开会话、写入输入框、提示），并按 `ParamSpec` 渲染各自的选择列表。契约以 [TS Client](client.md#命令注册表) 为准。命令面板不使用这个注册表（见[命令面板启动器](#命令面板启动器)）。

### 契约（`@ello/client` 导出）

契约（`CommandSpec`、`ParamSpec`、`Message`、`messageKeys`、`commandIds`、`CommandHost`、`CommandRegistry`、`sharedCommands`、`parseSlash`）与 11 条共享命令见 [TS Client 的命令注册表](client.md#命令注册表)；`rankItems`、`skillReference`、`rewindTargets`、`loadRewindTargets`、`exportFileName` 见 [TS Client 的纯函数](client.md#纯函数)。

- **回退目标**：`/rewind` 的选项来自异步的 `loadRewindTargets(client, sessionId, signal)`（向前补页，最多 5000 条），用户消息上的“从这里重新编辑”目标已在视图中，用纯函数 `rewindTargets(state)` 即可；目标字段为 `{seq, content, preview, images, at}`。
- **导出文件名**：缺省名由 `exportFileName` 给出，规则见 TS Client。
- **草稿中的 `/model`、`/effort`**：`sessionId` 为 null 时 App 的 composer 不调用共享命令，只改草稿参数（app-ui §4.7）。这条分支属于 App，共享命令只处理已打开的会话。
- `!cmd`、`@file`、`$skill` 不是注册表命令：它们是输入的一部分，由 composer 直接处理（`!` 调 `shell.run`，`@` 调 `fs.search`，`$` 调 `skill.list`）。
- 每个前端可以在同一个 `CommandRegistry` 中追加只作用于自身外壳的命令（TUI 的 `/help`、`/theme`、`/quit`）；App 不追加：外壳操作在命令面板与快捷键中。

### App 侧

- `features/commands/command-host.ts`：`AppCommandHost implements CommandHost`，每个连接一个（`hostFor(entry)`）。`client`、`sessionId` 取自路由与 ConnectionRegistry；`newSession` 改路由到草稿并预设参数；`confirm` 打开设计规范 §3.2 的 AlertDialog，以 Promise 返回结果；`saveExport` 在桌面版调 `export_save`，Web 版用 `Blob` 加 `<a download>`；`pickSession` 打开命令面板并直接进入会话搜索；`showDocument` 随 Memory 一起实现；`notify` 调 Sonner。`Message` 经 `features/commands/labels.ts` 的中文文案表渲染，命令标题与说明也按 id 在这里提供。
- `features/commands/command-host.ts` 的 `registry`：一个 `CommandRegistry<AppCommandHost>` 单例，按 `sharedCommands` 的顺序注册全部共享命令，不追加 App 自己的命令。菜单项（SessionHeader、会话行、用户消息的“从这里重新编辑”）通过 `registry.get(id).run(host, arg)` 调用同一批命令。
- `features/session/model/completion.ts`：四个补全 provider——`/` 命令（`rankItems(registry.list())`）、命令参数（按 `ParamSpec` 渲染选项）、`@` 文件（调 `fs.search`，不重排结果）、`$` skill；`features/session/api/use-completion.ts` 负责去抖、取消与高亮。`!` 命令模式在 `Composer.tsx` 中（调 `shell.run`）。

## 命令面板启动器

命令面板（⌘J）是 App 独有的全局启动器，只负责“去哪”。它有自己的注册表，与会话命令注册表分开：两者的执行环境、可用范围和扩展者都不同。

```ts
// src/features/palette/launcher.ts
/** 面板条目能做的全部事情。不暴露 ElloClient：面板在类型上无法改动任何会话。 */
export interface Navigator {
  openSession(connectionId: string, sessionId: string): void;
  newDraft(connectionId: string, cwd: string | null): void;
  pickFolder(connectionId: string): Promise<string | null>;   // 桌面版系统目录选择；Web 版不提供
  switchConnection(connectionId: string): void;
  startLocalDaemon(): void;                                   // 以“用户启动”原因连接本机 daemon
  openDialog(name: "settings" | "shortcuts"): void;
  openPage(route: string): void;                              // 记忆、定时任务等后续页面
  setTheme(theme: "system" | "light" | "dark"): void;
}

export interface LauncherItem extends Rankable {
  group: "recent" | "sessions" | "new" | "connection" | "go" | "appearance";
  icon: LucideIcon | { statusDot: SessionStatus };
  trailing?: { text?: string; shortcutId?: string; checked?: boolean; badge?: string; hasPage?: boolean };
  run(nav: Navigator): void | LauncherPage;                   // 返回子页时面板进入该页
}

export interface LauncherPage { title: string; placeholder: string; items(signal: AbortSignal): readonly LauncherItem[] | Promise<readonly LauncherItem[]> }

/** 一个条目来源：读取 store 产出条目，store 变化时重新调用。 */
export type LauncherSource = (ctx: { query: string; route: Route }) => readonly LauncherItem[];

/** 注册来源，返回注销函数。后续页面（记忆、定时任务、Subagent）在自己的模块里注册。 */
export function registerLauncherSource(id: string, source: LauncherSource): () => void;
```

内置来源（`features/palette/sources.ts`）：会话（最近 5 个与跨连接搜索，`recency` = max(最近访问, 最近活动)）、新建（新会话与“在其他位置新建会话…”子页）、连接（切换连接、启动本机服务）、前往（设置、快捷键）、外观（三个主题）。`features/palette/components/CommandPalette.tsx` 汇总内置来源与 `registerLauncherSource` 注册的来源，调用 `rankItems` 后按 app-ui §5.3 分组与截断。

- **不变量**：`run` 只能拿到 `Navigator`。面板模块不导入 `@ello/client` 的会话方法；一个类型测试与一个 import 规则测试守住（见测试要点）。
- `lib/keymap.ts`：全局快捷键 id → 键位（`app.new-session` → ⌘⇧O、`app.palette` → ⌘J、`app.shortcuts` → ⌘/ 等），处理器（`app/use-global-shortcuts.ts`）调用导航或布局 action；面板条目按 `shortcutId` 显示键位。快捷键不放在任何注册表的条目中：TUI 与 App 的键位不同，面板与菜单只需要显示文本。
- 后台预读：`sessions.ts` 在连接建立后的空闲时间（`requestIdleCallback`）把每个连接的会话补读到 200 条，面板打开时不等网络。

## 渲染与性能

- **按帧合并**：在连接投影 store 的同步桥中完成（见“状态管理”），每帧最多一次 React 更新。
- **结构共享**：reducer 只替换变化路径上的对象（[TS Client §通知顺序、并发与取消](client.md#通知顺序并发与取消)），App 的条目组件用 `React.memo` 按引用比较，流式期间只有最后一条重渲染。
- **selector**：组件用窄 selector 读取（例如会话行只取 `[title, status, updatedAt]`，配合 zustand 的 `useShallow`），侧栏不因 transcript 的流式更新而重渲染。
- **streamdown**：按块 memo，只重新解析最后一块；`components` 映射与插件对象定义在模块顶层，保持引用稳定。
- **分页**：打开会话只读取最近一页记录，向上滚动时按 `seq` 读取更早的一页（对协议的需求）。
- **工具组折叠**：折叠时不渲染子行内容。
- **命令面板与补全**：`rankItems` 每次输入在全部条目上同步执行（面板约 15 个固定条目加每个连接最多 200 个会话；`/` 为 11 条共享命令；`$` 为 skill 列表），条目数在千以内，不做去抖。面板的会话数据来自后台预读，打开时不发请求。面板关闭时卸载列表。

## 对上下游的需求

协议 v1 与 TS Client 与本文件同期设计。下面列出 App 依赖的能力，具体方法名、字段名与形状以协议设计和 TS Client 设计为准；App 实现时按它们的定稿对接，不自行定义协议。

### 对 TS Client 的需求

1. **可注入 transport**：一个双向的文本帧通道接口，包含连接、发送、接收帧、关闭和关闭原因。`connect` 接收本次连接的原因（首次 / 自动重连 / 用户重试），`tauri-transport.ts` 据此决定 `daemon_connect` 的 `start`。浏览器 WSS transport 由 TS Client 提供，桌面版远端与 Web 版直接使用。已由 [TS Client](client.md) 满足。
2. **store**：`subscribe(listener)` 与 `getSnapshot()`；状态更新时未变的部分保持引用（结构共享）。App 的 `bindClient` 只依赖这两个方法。已由 [TS Client](client.md) 满足。
3. **连接状态**：连接中 / 已连接 / 重连中（第几次、下次重试时间）/ 不可用（原因区分认证失败、版本不兼容、transport 失败、本机 daemon 未运行），以及“立即重试”（以“用户重试”原因连接）。已由 [TS Client](client.md) 满足。
4. **daemon ID 变化**：重连握手发现 daemon ID 变化时重新订阅当前会话，并在会话投影中标记“已重新同步”（App 据此插入系统提示、丢弃流式临时内容）。已由 [TS Client](client.md) 满足。
5. **会话列表投影**：按连接给出会话条目（ID、标题、状态、最近活动时间、执行目录），按游标分页（每页 50 条，命令面板补读到 200 条）；提供“重新读取第一页”。
6. **会话投影**：transcript 条目有稳定 ID；用户输入区分用户提交与系统投递；流式中的助手文本与思考（含思考耗时）；工具调用的生命周期状态与所属 ToolRound；待交付输入队列；当前运行的状态与 `run_id`；compaction、模型重试（丢弃已显示的增量）、断线恢复的标记；会话参数（模型、effort、标题）以及每次 `session.updated` 的变化项（App 的切换提示）。已由 [TS Client](client.md) 满足。
7. **工具视图模型**：一个纯函数，从 工具调用、结果 part 和 `display`/`summary` 算出卡片数据：状态、标题、参数摘要、结果摘要，以及通过 Ajv 校验后的内置工具 `input`/`output`（校验失败时为空，界面走通用渲染）。TUI 与 App 共用它。已由 [TS Client](client.md) 满足。
8. **操作**：新建、删除、订阅/退订、提交输入（类型 steer/follow_up、文本与图片 part，自动生成并在重发时复用输入 ID）、中断（带 `run_id`，返回被撤回的未交付输入）、按 `seq` 读取更早的记录、`fs.search`（可取消）、`shell.run`、`session.update`、`session.fork`、`session.export`、`session.compact`、`skill.list`、模型列表。已由 [TS Client](client.md) 满足。
9. **会话命令注册表**：见 [TS Client 的命令注册表](client.md#命令注册表)与[纯函数](client.md#纯函数)。
10. **错误**：请求失败统一为带 `code`、`message`、`data` 的错误对象。已由 [TS Client](client.md) 满足。

### 对协议的需求

1. **会话列表**：`session.list` 不带 `cwd`、`agent` 返回全部会话（[会话操作 §列表](session-ops.md#列表)）；`limit` 可到 200。没有“列表已变化”通知，App 按设计规范 §3.1.1 的时机刷新。
2. **新建**：远端入口可以不传执行目录，由 Server 使用 profile 的 workspace；本机入口必须传。
3. **删除**：Server 拒绝删除有活动运行的会话（B2002），App 先中断再删除（设计规范 §4.4）；订阅该会话的 Client 收到关闭通知。
4. **订阅快照**：包含最近一页 transcript、队列、运行状态（含 `run_id`）、会话参数，以及最早已加载记录的 `seq`，供向上分页。
5. **读取记录**：按 `seq` 向前分页读取（`before_seq` 与 `limit`）。
6. **输入**：文本与图片 part（图片为 base64 的 `image_url`（data URL）内容块），类型 steer/follow_up，输入 ID 幂等。
7. **中断**：可以携带 `run_id`；`run_id` 不是当前运行时不产生效果；响应中返回被撤回的未交付输入（与 TUI 的需求相同）。
8. **文件补全**：`fs.search(cwd, query)`，浏览与搜索两种模式、范围与顺序由 Server 决定（与 TUI 相同，见[协议 v1](../protocol/README.md)），可取消，结果带截断标记。
8a. **`!` 命令**：`shell.run` 在会话执行目录中执行命令；空闲时结果写入会话历史、不开始运行；运行中立即执行，结果像 steer 一样在下一次模型请求前交付（与 TUI 相同）。结果以可回放的记录出现在 transcript 中。
9. **模型列表**：返回当前连接可用的模型（模型档案名、是否接受图片），供模型药丸与 `/model`；会话快照给出当前模型是否接受图片，供 composer 禁用附件入口。
10. **skill 列表**：`skill.list` 以会话或执行目录为范围，返回名称与描述（[Skill](skills.md)）。
11. **会话操作**：`session.update`（模型、effort、标题）、`session.fork`、`session.export`、`session.compact`（[会话操作](session-ops.md#协议需求)、[Engine §切换](engine.md#切换)）。
12. **帧大小**：传输层单条消息上限大于 `EXPORT_MAX_BYTES` 加 envelope；Server 接受至少 8 MiB 的单帧输入。已由[协议的帧大小](../protocol/README.md#帧大小)满足（出站 129 MiB、入站 32 MiB）。

### 对远端认证的需求

1. 浏览器的 `WebSocket` 不能设置 `Authorization` 头：token 放在协议握手请求的参数里；握手完成之前只接受握手请求，失败返回错误后断开。
2. 开发与测试允许 loopback 地址上的非 TLS `ws://`。
3. WSS 端点使用固定路径；Web 版构建产物由 claw 的反向代理与 WSS 端点同源提供。
4. 认证失败返回明确的错误码（`A0005`、`A0008`、`A0009`），再关闭连接。
5. 远端连接配置文件的格式与 TUI 共用，满足“远端连接与 token”中 App 的写入需求。

## 构建

`@ello/app` 的 scripts：

| 命令 | 行为 |
| --- | --- |
| `dev` | Vite 开发服务器（Web 版，只监听 127.0.0.1），`/ws` 代理到 `ELLO_DEV_SERVER`（`ws://…`），缺省代理到 `$ELLO_HOME/run/daemon.sock` 上的本机 daemon |
| `build` | `tsc --noEmit && vite build`，输出 `client/packages/app/dist/` |
| `preview` | 用 `dist/` 启动 vite preview，同样代理 `/ws`（E2E 使用） |
| `typecheck`、`test` | `tsc --noEmit`、`vitest run` |
| `lint`、`lint:fix`、`format`、`format:check` | ESLint 与 Prettier |
| `storybook`、`build-storybook` | Storybook 开发服务器（6006）与静态构建 |
| `e2e` | `playwright test`（需要 `ELLO_LIVE_TESTS=1`，调用真实模型） |
| `tauri:dev`、`tauri:build` | `tauri dev`、`tauri build --bundles deb,rpm` |
| `bridge:test` | `cargo test --manifest-path src-tauri/Cargo.toml -p ello-bridge` |

- **Web 构建产物**：`client/packages/app/dist/`（`index.html`、`theme-boot.js` 加带内容哈希的静态资源）。claw 镜像把这个目录作为静态站点，与 WSS 端点同源提供。产物不含任何连接地址或 token，运行时从 `location` 推导。
- **桌面构建**：`tauri.conf.json` 的 `frontendDist` 指向 `../dist`，`beforeBuildCommand` 为 `pnpm build`。同一份前端产物，运行时用 `@tauri-apps/api/core` 的 `isTauri()` 选择连接来源。Linux 包输出到 `src-tauri/target/release/bundle/deb/` 与 `bundle/rpm/`。
- **Linux 包格式**：deb 与 rpm，均由 Tauri bundler 直接生成（rpm 需要 `rpmbuild`，本机已有）。不打 AppImage：它在构建时联网下载 linuxdeploy，运行时依赖 FUSE。
- **Linux 系统依赖**：`webkit2gtk-4.1`、`libsoup-3.0`、`javascriptcoregtk-4.1`、`gtk+-3.0` 的开发包。本机已安装（pkg-config 查得 2.52.1、3.4.2、2.52.1、3.24.38）；`ello-bridge` 不需要它们。App 不使用托盘图标，不需要 appindicator。
- **根目录编排**：
  - `client/package.json` 的 `typecheck`、`test`、`lint`（含 `format:check`）以 `pnpm -r` 覆盖所有包；
  - `make check` 执行 `pnpm --dir client lint` 与 `pnpm --dir client --filter @ello/app build`，桥接实现后再加 `bridge:test`（离线、无 GUI 依赖）；
  - `make test-live` 增加 `pnpm --dir client --filter @ello/app e2e`（调用真实模型）；
  - 新增 `make app-desktop`，执行 `tauri:build`，不纳入 `make check`。

## 测试要点

### Vitest 组件测试（`make check`）

fixture 来自协议 fixtures 与录制的通知序列，经 `@ello/client` 的 reducer 得到投影，再经 `bindClient` 进入连接投影 store 后渲染。不 mock reducer。

- **正常**：流式 Markdown 的中间态（代码块围栏未闭合、表格只收到一半、加粗未闭合）不出现裸露的 `**`、`|` 或围栏字符，最终渲染与一次性渲染完整文本相同；`edit` 行默认展开 diff，配对行有词级高亮；`bash` 成功折叠、失败展开；思考进行中显示尾部 120 字符，结束后折叠且显示耗时；composer 空闲 ↩ 发送、⇧↩ 换行、运行中 ↩ 提交 steer、⌘↩（非 macOS 为 Ctrl+Enter）提交 follow_up；QueueStrip 显示待交付输入并在交付后消失；会话列表按执行目录分组、组内按日期小标题分段，单一执行目录的连接不显示组头；活动行按最后一个未结束的 part 显示阶段，计时每秒更新；切回看过的会话恢复滚动位置；输入框为空时 ↑ 取上一条已发送文本。
- **边界**：草稿与未选择会话的空状态；同一 ToolRound 2 个调用不分组、3 个分组，组内的 `edit` 单独显示；图片恰好 3.75 MB 被接受、超过 1 字节被拒；思考尾部在空格处截断；输入法组字中按 ↩ 不发送；用户展开的思考块在运行结束后保持展开；侧栏宽度拖到 219 与 401 时钳制为 220 与 400；字号设置 11 与 19 被钳制。
- **非法输入**：未知工具名、内置工具的 output 未通过校验、`retry-prompt` 均走通用渲染且不抛错；Markdown 渲染抛错时降级为 `<pre>`；不支持的图片类型被拒；`javascript:` 链接不可点击；`ello.prefs` 中 `version` 不为 1 或 JSON 损坏时回到缺省偏好；composer 中 `/不存在` 按普通文本发送。
- **下游失败**：新建失败时草稿保留并显示错误；删除失败时对话框保留并显示错误；连接进入重连中时横幅出现、发送按钮禁用；`DaemonNotRunning` 显示“本机服务未运行”与“启动”按钮，点击后以“用户重试”原因连接；认证失败显示“更新 token”；未知错误码显示 Server 文案；`/fork` 失败时命令文本放回输入框、错误显示在 composer 上方；导出失败显示错误 Toast。
- **取消**：点击中断后按钮进入“正在中断”，收到运行取消事件后恢复，被撤回的输入回填到 composer 草稿之前；esc 的优先级（补全浮层 → 面板子页 → 面板或对话框 → 抽屉 → 中断）逐级验证；文件补全的新查询丢弃旧请求的结果；`/model` 参数阶段关闭浮层时模型列表请求被 abort，`$` 补全关闭时 skill 列表请求被 abort；esc 关闭浮层后 300 ms 内的 esc 不中断（fake timer）。
- **删除运行中的会话**：确认后先发中断、收到运行结束后再删除；10 s 内未结束时对话框显示错误且没有发出删除请求（fake timer）。
- **可访问性**：各主要视图渲染后 axe 无违规（jsdom 不计算 CSS 变量，此处关闭 `color-contrast`）；删除对话框打开时焦点在“取消”，关闭后回到触发行；所有图标按钮有可访问名称；侧栏分隔线有 `role="separator"` 与 `aria-valuenow`，←/→ 改变宽度。
- **token 对比度**：`lib/theme/contrast.test.ts` 解析 `index.css`，对 [App 设计规范 §1.1](../design/app-ui.md#11-颜色) 列出的每个组合计算对比度，文字 ≥ 4.5、控件边界与焦点环 ≥ 3。
- **颜色字面量**：`components/no-color-literals.test.ts` 扫描 `src/**/*.tsx`（除 `src/components/ui/` 与测试、stories），不出现 `#[0-9a-f]{3,8}`、`rgb(`、`oklch(` 字面量。

### 状态管理测试（`make check`）

- **单向一致**：对一个 fake transport 驱动的真实 `ElloClient` 推送 50 条通知，运行一次 rAF 后 `views[id] === client.getSnapshot()`；50 条通知只触发一次 store 写入。
- **结构共享传递**：流式更新最后一条助手消息时，其余 transcript 条目组件不重渲染（渲染计数）；侧栏会话行不重渲染。
- **解绑**：`reloadRemotes` 删除一个远端后，`views` 中没有该连接的键，旧 client 的通知不再写入。
- **写入边界**：`store/connections/store.ts` 不导出 store 实例（模块只导出 `bindClient` 与读 hook）。
- **偏好持久化**：修改主题、侧栏宽度后重新创建 store，从 `localStorage` 恢复相同值；`recentSessions` 超过 20 条时丢弃最旧的。

### 会话命令注册表与排序（`make check`）

解析、注册表、共享命令与排序的测试属于 `@ello/client`（[TS Client 的测试要点](client.md#测试要点)）。App 只保留：

- **文案完整性**：`features/commands/labels.ts` 覆盖 `commandIds` 与 `messageKeys` 的每一项，缺一条测试失败。

### composer 补全（`make check`）

- **`/`**：输入 `/` 立即列出全部命令且顺序等于 `registry.list()`；`/fo` ↩ 执行 `/fork` 并清空输入框；`/fo` Tab 只补全为 `/fork `；`/mo` ↩ 后浮层切为模型选项，当前模型带对勾且被高亮，↓ ↩ 发出 `session.update`；`/rename` 接受后输入框为 `/rename <当前标题>` 且标题被选中；`/effort high` ↩ 直接执行；`/export xml` 显示格式选项而不执行；不可用命令 ↩ 不执行并显示原因；`/不存在` ↩ 按普通文本发送；命令失败时文本放回输入框。
- **`@`**：浮层顺序与 fake `fs.search` 返回的顺序一致（App 不重排）；接受目录后插入 `@dir/` 且浮层保持打开并以新查询请求；⌫ 删到 `/` 回到上一级列表；接受文件插入 `@path ` 并关闭；请求 80 ms 去抖，新查询发出时旧请求被 abort 且其结果不显示，等待期间保留旧结果、300 ms 后才显示“搜索中…”；路径过宽时只截断目录部分；空结果时 ↩ 照常发送。
- **`$`**：第一次输入 `$` 请求一次 skill 列表，再次输入不请求；窗口重新获得焦点后再次输入时重新请求；接受后插入 `$name `。
- **`!`**：首字符为 `!` 时外框进入命令模式并显示“Shell”标签；↩ 调 `shell.run` 而不是提交输入；删掉 `!` 退出模式。
- **键盘与 aria**：焦点始终在 textarea；`aria-activedescendant` 指向高亮的 `role="option"`；↑/↓ 在端点循环；esc 关闭浮层但保留文本；组字中 ↩ 不接受。

### 命令面板（`make check`）

- **打开与关闭**：⌘J（Linux 测试中为 Ctrl+J）打开后同一帧内输入框聚焦，打开过程不发出任何网络请求；再按 ⌘J 关闭，焦点回到打开前的元素；设置对话框打开时 ⌘J 无效果；每次打开查询为空。
- **ARIA**：输入框 `role="combobox"`、`aria-expanded="true"`、`aria-controls` 指向 `role="listbox"`；方向键移动后 `aria-activedescendant` 指向带 `aria-selected="true"` 的 `role="option"`；分组为 `role="group"` 且有可访问名称；对话框可访问名称为“命令面板”；打开状态下 axe 无违规。
- **条目与排序**：空查询时组顺序为“最近 → 新建 → 连接 → 前往 → 外观”，“最近”不含当前会话；只有一个连接时没有“连接”组；本机服务未运行时出现“启动本机服务”；输入目录名能找到该目录下的会话；会话匹配超过 8 条时出现“查看全部匹配的会话（N）”；执行条目后条目顺序不变（没有使用频度）。
- **只负责“去哪”**：类型测试——`LauncherItem.run` 的参数类型上不存在 `client`；import 规则——`features/palette/**` 不导入 `@ello/client` 中除类型与 `rankItems` 以外的符号。面板中的会话条目没有删除、重命名入口。
- **子页**：“在其他位置新建会话…”进入子页，输入框清空并出现页名标签；esc 与空输入框的 ⌫ 返回根页并恢复原查询与高亮项。
- **执行**：选中会话后路由改变、面板关闭、焦点在 composer；选中当前会话只关闭面板；“键盘快捷键”关闭面板并打开快捷键对话框，焦点在对话框内；主题条目切换后焦点回到打开前的元素。
- **快捷键提示**：条目的 `kbd` 文本与 `aria-keyshortcuts` 在 macOS 平台为 `⌘⇧O` / `Meta+Shift+O`，在 Linux 平台为 `Ctrl+Shift+O` / `Control+Shift+O`（模拟 `navigator.platform`）。


### 快捷键（`make check`）

- `keymap.ts` 的每个快捷键在两个平台上都生成显示文本；全局处理器在 macOS 平台对 `ctrlKey+metaKey` 的组合不触发，对 `repeat` 与 `defaultPrevented` 的事件不触发。
- 冲突表守护：一个测试断言 `keymap.ts` 中不出现 §6.2 列出的系统保留组合（⌘Q、⌘W、⌘H、⌘M、⌘C、⌘V、⌘X、⌘A、⌘Z、⌘⇧Z、⌘`、⌘K、⌘F）与任何 ⌥、⌃ 修饰的组合，且 cmdk 的 `vimBindings` 为 false。

### Rust 测试（`make check`）

- `ello-bridge`（`bridge/tests/bridge.rs`）：测试代码内起一个 `UnixListener` 加 tungstenite 服务端，验证文本帧按序往返、Binary 帧导致 1003 关闭、20 MiB 的大帧完整通过、对端关闭只产生一次 `Closed`、webview 已不在时连接被关闭、socket 不存在时 `connect(start=false)` 返回 `DaemonNotRunning`、找不到 `ello` 时 `connect(start=true)` 返回 `DaemonUnavailable`、启动失败时错误文案为 stderr 的末尾、启动超时（以可配置的超时缩短到 300 ms 测试）返回 `DaemonUnavailable` 且该进程已被结束、启动成功后连接可用；`ello-app` 的导出文件名不能指向其他目录。
- webview 侧（Vitest，`@tauri-apps/api/mocks`）：自动重连不启动 daemon、`BridgeError` 的 `kind` 成为 transport 的 `code`、`daemon_connect` 返回前到达的帧在 Client 接过 transport 之后投递、`Closed` 之后的帧丢弃、帧按 `send` 顺序写出。

### 需要真实 Server 的验收

- **桥接集成测试**（`bridge/tests/daemon.rs`，`make test-live` 中以 `ELLO_BRIDGE_CLI` 指向 `client/packages/tui/dist/cli.js` 运行，不调用模型）：用临时 `ELLO_HOME` 经 `connect(start=true)` 启动真实 daemon，发送握手请求，收到合法的握手响应；`ello daemon stop` 后收到 `Closed`，随后 `connect(start=false)` 返回 `DaemonNotRunning`；再次 `connect(start=true)` 后握手中的 daemon ID 与第一次不同。
- **Playwright E2E（`make test-live`）**：`e2e/global-setup.ts` 在 `/tmp` 下建临时 `ELLO_HOME`（配置复制自 `$ELLO_HOME/config.toml`，缺省 `~/.ello`，主模型取 `ELLO_LIVE_PROFILE`）与 fixture 仓库，经 `ello-server daemon` 启动本机 daemon，再启动 `vite preview`（`/ws` 代理到 daemon 的 Unix socket）；`global-teardown.ts` 停止两者并删除临时目录。Web 版的远端 WSS 与 token 登录随远端认证实现后补登录用例。用例（`e2e/tests/`，Chromium）：
  1. `session.spec.ts`：新会话发送一个读文件并修改的任务 → 流式回答、`Read` 行折叠、`Edit` 行展开 diff，文件被改对 → 刷新页面后路由与 transcript 恢复；运行中 ⌘↩（Linux 为 Ctrl+Enter）排队，QueueStrip 出现“排队”，esc 中断后那条消息回到输入框并出现“已中断”；`@secret` 补全出 `notes/secret.txt`，Tab 接受后提问，回答含文件中的代号；`!ls` 出现“你运行的命令”条目；`/effort` → 选项浮层 → `high`，出现“思考强度：高”提示且药丸更新，下一条消息成功；`/fork` 路由到标题带 `(fork)` 的新会话，`/rewind` 选第一条并确认，输入框出现原文；`/export markdown` 下载的文件以 `# ` 开头并含用户输入；⌘⇧O 新建、⌘J 打开面板且输入框聚焦（页面收到按键，浏览器没有打开下载页），输入另一个会话标题的一部分 ↩ 切换过去、焦点在 composer；会话行“更多”→“删除”，确认框焦点在“取消”，确认后侧栏少一行。
  2. `remote.spec.ts`：global-setup 另起一个 `serve --profile remote`（另一个临时 ELLO_HOME 与 workspace，loopback，`app_dir` 为 `dist/`）。错误 token 留在登录页并显示“认证失败”、保留输入；正确 token 进入，草稿没有执行目录选择器；远端会话在 workspace 中读文件并修改；未勾选“记住”时同一标签页刷新后会话恢复；勾选后“退出”清除 `localStorage` 中的 token 并回到登录页；登录页无 axe 违规。
  3. `accessibility.spec.ts`：亮、暗两种主题下，主界面、命令面板打开、`/` 补全浮层打开各跑一次 axe（启用 `color-contrast`，等有限次动画结束后再测）；⌘B、⌘/ 被页面接收；375px 窄屏出现“打开会话列表”。
- **截图**：E2E 在 `e2e/.artifacts/screens/` 保存空草稿、流式中、工具行与 diff、QueueStrip、`@` 补全、`/` 补全的命令与参数阶段、回退确认、命令面板、删除确认、亮色与暗色、375px 窄屏，供人工复核；失败时的截图与 trace 在 `e2e/.artifacts/results/`，HTML 报告在 `playwright-report/`。
- **Storybook**：共享组件（`components/ui`、`components/status`、`inline-edit`、`confirm`）与复杂交互组件（transcript、工具行、diff、思考块、用户消息、composer、会话行、命令面板）有 `*.stories.tsx`；fixture 来自 `testing/session-builder.ts`（经真实 reducer 折叠的会话状态），composer 与面板接 `FakeServer` 驱动的真实 `ElloClient`。工具栏切换亮暗，`@storybook/addon-a11y` 以 `error` 级别检查。stories 随 `tsc` 进入 `make check`；`build-storybook` 不进入 `make check`（构建较慢），修改共享组件时本地运行。
- **桌面构建**：本机 `make app-desktop` 产出 deb 与 rpm（`src-tauri/target/release/bundle/`）；在本机安装 rpm 后启动 App，连接本机 daemon，运行期间 `ss -ltnp` 不显示 App 进程的监听端口。本机无显示服务时如实说明，以 `tauri build` 成功加上桥接集成测试替代 GUI 启动。macOS 叠加标题栏与红绿灯位置需要在 macOS 上人工复核。

## 不做

- Rust 侧解析或改写 JSON-RPC：协议由 `@ello/client` 处理，Rust 只转发，协议变化不需要改壳。
- Rust 代理远端 WSS：webview 直连远端，Rust 只保存 token；代理会让桌面与 Web 走两套连接代码。
- 单帧截断：截断会破坏 JSON-RPC；大内容由工具输出截断与产物机制在 Server 侧控制。
- 自动看门狗或“卡死”检测：连接状态只来自 transport 与 `@ello/client` 的重连，不在界面上猜测。
- 自动重连时拉起本机 daemon：用户停止 daemon 是有意的操作，只在首次连接与用户点击时启动。
- 路由库：路由只有两级，hash 加 `useSyncExternalStore` 足够。
- 在 store 中保存 reducer 之外的会话事实或乐观副本：会造成两份事实源；请求进行中的状态留在组件内。
- OS keyring 存 token：Linux 无头与最小桌面环境常没有 Secret Service；与 TUI 共用的配置文件更简单。
- fs 插件与 webview 指定写入路径：导出只经 `export_save` 的系统保存对话框。
- AppImage：构建联网下载 linuxdeploy、运行依赖 FUSE；deb 与 rpm 覆盖目标发行版。
- 自动更新、代码签名与公证：属于打包发布。
- 功能面板与 Subagent 导航：属于后续 App 功能与 Multi-Agent 设计。
