# App 工程

状态：设计中。本文件定义 `client/packages/app` 的技术栈、shadcn/ui 组件、主题 token 的共用方式、状态管理、会话命令注册表与命令面板启动器的代码契约、Tauri 桥接、连接管理、构建与测试；界面规范见 [App 设计规范](../design/app-ui.md)。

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
  -> src/stores（zustand：投影的只读镜像、偏好、界面内存）
  -> @ello/client（Client、reducer、transport 接口、工具视图模型、命令注册表与排序）
       -> @ello/protocol（生成的类型与 schema）
  -> src/connection/tauri-transport.ts --invoke/Channel--> src-tauri（Rust）
                                                           -> ello-bridge crate --Unix socket--> daemon
```

组件不直接调用 `@tauri-apps/api`；所有 Tauri 调用集中在 `src/connection/tauri.ts`，Web 构建中不会被执行到。组件不直接调用 `ElloClient` 的读接口，只经 store 读取；写操作（请求）经 `ElloClient` 的方法发出。

## 技术栈

全部依赖写精确版本（不带 `^`/`~`），由 `client/pnpm-lock.yaml` 与 `src-tauri/Cargo.lock` 锁定。版本为设计时 npm 与 crates.io 上的最新稳定版。

| 用途 | 选型 | 版本 | 理由 |
| --- | --- | --- | --- |
| UI 框架 | React、react-dom | 19.3.0 | streamdown 的 peer；TUI 已用 React |
| 类型 | TypeScript | 5.9.3 | 与 `@ello/protocol` 一致 |
| 构建 | Vite + `@vitejs/plugin-react` | 8.3.1 / 6.1.1 | Tauri 官方模板；同一产物供 Web 与桌面 |
| 样式 | Tailwind CSS + `@tailwindcss/vite` | 4.3.3 / 4.3.3 | shadcn/ui 与 streamdown 都基于 Tailwind 4 与同一组语义变量 |
| 组件 | shadcn/ui（源码引入，见下节） | CLI 4.21.0 | 组件源码进仓库，可以按设计规范直接改样式；底层是 Radix，焦点管理与 aria 现成可用 |
| 无样式原语 | `radix-ui` | 1.6.7 | shadcn 组件的依赖（统一包） |
| 命令菜单 | `cmdk` | 1.1.1 | shadcn `Command` 的依赖；combobox/listbox 角色、`aria-activedescendant`、输入法保护、分组与 loading 项现成 |
| 变体 | `class-variance-authority` | 0.7.1 | shadcn 组件的变体定义 |
| 动画 | `tw-animate-css` | 1.4.0 | shadcn 组件的进入/退出动画类 |
| Toast | `sonner` | 2.0.8 | shadcn `Sonner` 的依赖；内置 `aria-live` |
| 状态 | `zustand` | 5.0.15 | 见“状态管理” |
| Markdown | `streamdown`、`@streamdown/code`、`@streamdown/cjk` | 2.7.0 / 2.0.0 / 1.0.4 | 内置 remend 处理流式未闭合语法，Shiki 高亮 |
| 词级 diff | `diff` | 9.0.0 | 只用 `diffWords` 做配对行的词级高亮；hunk 由后端给出 |
| 图标 | `lucide-react` | 1.49.0 | shadcn 与 streamdown 同一套图标 |
| class 合并 | `clsx`、`tailwind-merge` | 2.1.1 / 3.7.0 | shadcn 的 `cn()`；满足 streamdown 的 `^3.6.0` |
| 桌面壳 | `@tauri-apps/api`、`@tauri-apps/cli` | 2.12.1 / 2.12.1 | 3.x 仍是 alpha |
| Tauri 插件 | `@tauri-apps/plugin-dialog`、`@tauri-apps/plugin-opener` | 2.8.1 / 2.7.0 | 执行目录选择；外链用系统浏览器打开 |
| 组件测试 | Vitest、jsdom、`@testing-library/react`、`@testing-library/user-event`、`@testing-library/jest-dom`、`axe-core` | 5.0.3 / 30.1.1 / 16.3.3 / 14.6.7 / 7.0.1 / 4.13.0 | Vitest 5 与 Vite 8 匹配 |
| E2E | `@playwright/test`、`@axe-core/playwright` | 1.63.0 / 4.13.0 | Web 版端到端、截图、真实浏览器里的 axe 与对比度检查 |

`shadcn` CLI 不进 `dependencies`：它只在添加或更新组件时以 `pnpm dlx shadcn@4.21.0 add <组件>` 运行，生成的源码提交到仓库。不引入 `next-themes`（主题由偏好 store 管理）、`react-hook-form`（表单只有远端连接与登录两处）、`fuse.js`（排序函数见[会话命令注册表](#会话命令注册表)）。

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
  "tailwind": { "config": "", "css": "src/theme/tokens.css", "baseColor": "neutral", "cssVariables": true, "prefix": "" },
  "aliases": { "components": "@/ui", "ui": "@/ui", "utils": "@/lib/utils", "lib": "@/lib", "hooks": "@/hooks" },
  "iconLibrary": "lucide"
}
```

`@/` 是 `src/` 的别名（`tsconfig.json` 的 `paths` 与 `vite.config.ts` 的 `resolve.alias`）。生成的组件位于 `src/ui/`，提交后归本仓库所有：按设计规范修改样式时直接改源码；更新时重新 `add --overwrite` 后逐个审阅 diff，保留本地改动。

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

composer 的补全浮层（`/`、`@`、`$`）不用 `command` 或 `popover`：焦点必须留在 textarea，cmdk 自带输入框、Popover 会移走焦点。它是 `src/composer/completion-list.tsx` 中的一个 listbox 组件，由 textarea 的 `aria-activedescendant` 驱动。

## 主题 token 与 streamdown 共用

`src/theme/tokens.css` 是唯一的样式入口（`main.tsx` 只导入它）：

```css
@import "tailwindcss";
@import "tw-animate-css";
@import "streamdown/styles.css";

/* 让 Tailwind 扫描 streamdown 及插件编译产物中的类名；路径相对本文件，指向 @ello/app 的 node_modules */
@source "../../node_modules/streamdown/dist/*.js";
@source "../../node_modules/@streamdown/code/dist/*.js";
@source "../../node_modules/@streamdown/cjk/dist/*.js";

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

| store | 文件 | 内容 | 唯一写入方 | 持久化 |
| --- | --- | --- | --- | --- |
| 连接投影 | `src/stores/connections.ts` | 每个连接的 `ElloClient` 状态快照（连接状态、会话列表投影、已订阅会话的投影） | `bindClient()` 同步桥 | 否 |
| 偏好 | `src/stores/prefs.ts` | 主题、侧栏、字号、最近访问等 | 偏好 store 自己的 action | `localStorage` 的 `ello.prefs` |
| 界面内存 | `src/stores/ui.ts` | 草稿、展开状态、命令面板开关 | 界面内存 store 自己的 action | 否 |

### 连接投影：从 reducer 单向同步

`@ello/client` 的 reducer 是连接与会话数据的唯一事实源。连接投影 store 只是它的只读镜像，不保存任何 reducer 之外的事实，也不提供 setter：

```ts
// src/stores/connections.ts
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
// src/stores/prefs.ts —— zustand persist 中间件，name "ello.prefs"，version 1
interface Prefs {
  theme: "system" | "light" | "dark";
  fontSize: number;                                   // 12..18，缺省 14；Web 版不暴露设置，恒为 14
  sidebar: { collapsed: boolean; width: number };     // width 220..400，缺省 280
  collapsedGroups: Record<string, true>;              // key `${connectionId}\n${cwd}`
  lastCwd: string | null;                             // 本机新会话的缺省执行目录
  lastSession: Record<string, string>;                // 连接 ID -> 最近打开的会话 ID（切换连接、空路由时恢复）
  recentSessions: { connectionId: string; sessionId: string; at: number }[];   // 最多 20 条，新的在前
}
```

- 每个字段的消费方：`theme`/`fontSize` → `index.html` 首帧脚本、主题 provider、设置“外观”；`sidebar` → 布局；`collapsedGroups` → 执行目录组；`lastCwd` → 执行目录选择器；`lastSession` → 连接切换与路由恢复；`recentSessions` → 命令面板的“最近”组与会话排序。
- action 校验取值范围（越界钳制），读取时 `version` 不等于 1 的数据直接丢弃，回到缺省值。
- token 不进入偏好 store（Web 版的 token 由 `src/connection/web.ts` 单独存取）。

### 界面内存 store

```ts
// src/stores/ui.ts
interface UiState {
  drafts: Record<string, Draft>;                       // key `${connectionId}/${sessionId | "new"}`；Draft = { text, images }
  expanded: Record<string, boolean>;                   // key `${sessionId}/${entryId}`；思考块、工具行、工具组的用户展开状态
  scroll: Record<string, number>;                      // key `${connectionId}/${sessionId}`；切回会话时恢复滚动位置
  palette: { open: boolean; page: LauncherPage | null; returnFocus: HTMLElement | null };
}
```

当前连接与当前会话不进入任何 store：它们由 hash 路由决定（`src/routes.ts` 的 `useRoute()`，基于 `useSyncExternalStore` 订阅 `hashchange`），路由是唯一事实源。

## 包结构

```text
client/packages/app/
├── package.json              # @ello/app；scripts 见“构建”
├── components.json           # shadcn 配置
├── index.html                # 首帧主题与字号脚本、CSP（Web 版）
├── vite.config.ts            # React、Tailwind 插件、@ 别名；dev/preview 代理 /ws 到 ELLO_DEV_SERVER
├── vitest.config.ts          # jsdom 环境，setup 引入 jest-dom 与 axe 帮助函数
├── playwright.config.ts      # E2E：启动 ello-server 与 vite preview
├── src/
│   ├── main.tsx              # 挂载、按运行环境选择连接来源
│   ├── app.tsx               # 布局、全局快捷键
│   ├── routes.ts             # hash 路由解析、生成与 useRoute()
│   ├── keymap.ts             # 快捷键定义、平台映射、显示文本与 aria-keyshortcuts 文本
│   ├── errors.ts             # 错误码 -> 中文文案
│   ├── lib/utils.ts          # cn()
│   ├── theme/                # tokens.css、theme-provider.tsx、contrast.test.ts
│   ├── stores/               # connections.ts、prefs.ts、ui.ts
│   ├── connection/
│   │   ├── registry.ts       # ConnectionRegistry
│   │   ├── tauri.ts          # 唯一调用 @tauri-apps/api 的模块
│   │   ├── tauri-transport.ts# 实现 @ello/client 的 transport 接口
│   │   └── web.ts            # Web 版：同源 WSS 地址、token 存取
│   ├── commands/
│   │   ├── host.ts           # AppCommandHost：CommandHost 的 App 实现
│   │   └── registry.ts       # 注册 shared 命令与 App 命令的单例
│   ├── palette/              # launcher.ts、CommandPalette.tsx、sources/（sessions、new、connections、go、appearance）、use-palette-hotkey.ts
│   ├── sidebar/              # Sidebar、ConnectionCard、CwdGroup、SessionRow、SessionMenu、ResizeHandle
│   ├── session/              # SessionView、SessionHeader、ConnectionBanner、DraftView、ConfirmDialogs
│   ├── transcript/           # Transcript、UserMessage、AssistantMessage、Thinking、SystemNotice、RunError、ActivityLine、use-follow-bottom.ts
│   ├── tools/                # ToolRow、ToolGroup、DiffView、按工具名的渲染（read.tsx、bash.tsx…）、generic.tsx
│   ├── composer/             # Composer、Attachments、completion-list.tsx、slash-completion.ts、file-completion.ts、skill-completion.ts、shell-mode.ts、QueueStrip、CwdPicker、ModelPill、EffortPill
│   ├── settings/             # SettingsDialog、AppearanceTab、ConnectionsTab、RemoteForm、WebLogin
│   ├── ui/                   # shadcn 生成的组件（见 §shadcn/ui）
│   └── test/                 # fixtures 驱动工具、axe 帮助函数
├── e2e/                      # Playwright 用例与截图
└── src-tauri/
    ├── Cargo.toml            # workspace：成员 bridge 与 app
    ├── tauri.conf.json
    ├── tauri.macos.conf.json # macOS 叠加标题栏
    ├── capabilities/main.json
    ├── bridge/               # ello-bridge：不依赖 tauri 的纯 tokio crate
    │   ├── src/lib.rs        # 公共入口
    │   ├── src/daemon.rs     # ELLO_HOME 与 socket 路径、启动 daemon
    │   ├── src/socket.rs     # Unix socket 上的 WebSocket 连接
    │   ├── src/remotes.rs    # 远端连接配置读写
    │   └── tests/            # 与真实 ello-server daemon 的集成测试
    └── src/                  # ello-app：tauri 命令、连接表、Channel 转发、导出保存
        ├── main.rs
        ├── commands.rs
        ├── export.rs
        └── connections.rs
```

`ello-bridge` 独立成 crate 的理由：桥接逻辑的集成测试不需要 webkit2gtk 等 GUI 依赖，在任何有 Rust 工具链的机器上都能 `cargo test`；`ello-app` 只做 Tauri 胶水。

## Tauri 桥接

### 转发方式

webview 调用 Tauri 命令发帧，Rust 用 `tauri::ipc::Channel` 把收到的帧推给 webview。

- 采用 `Channel`：Tauri 2 为流式数据提供的原生机制，按 `send` 顺序投递（JS 侧对乱序到达做缓冲），大消息自动走 fetch 通道；每个连接一个 Channel，天然按连接路由。
- 不用全局 event（`emit`）：event 是广播语义，需要自己按连接 ID 过滤，也不保证大负载的性能。
- 不用自定义 URI 协议：它是请求/响应模型，表达不了 Server 主动推送的通知与 server request。

Rust 不解析 JSON-RPC：帧以 UTF-8 文本原样进出，握手、请求关联与重连都由 webview 中的 `@ello/client` 完成。协议演进因此不需要改 Rust。

### 命令契约

webview 侧由 `src/connection/tauri.ts` 封装，Rust 侧在 `src-tauri/src/commands.rs` 与 `export.rs`：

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

/// 弹出系统保存对话框（缺省文件名取请求头 `x-ello-filename`，百分号编码），把请求体原样写入所选路径。
/// 请求体是导出内容的 UTF-8 字节（`invoke` 的原始 body，最大 64 MiB），不经 JSON 序列化。
/// 返回写入的路径；用户取消时返回 None。
#[tauri::command]
async fn export_save(app: AppHandle, request: tauri::ipc::Request<'_>) -> Result<Option<String>, BridgeError>;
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

`BridgeError` 是 App 进程内的错误，不进入协议，也不分配错误码；`tauri-transport.ts` 把它转换为 `@ello/client` 的连接失败原因，界面按 `kind` 显示文案（`DaemonNotRunning` → “本机服务未运行”横幅）。

`export_save` 由 Rust 打开保存对话框并写文件，webview 不能指定写入路径：即使 webview 中的内容被注入脚本，也只能触发一次需要用户确认的保存。这是 App 唯一的写文件入口，不授予 fs 插件。

### 桥接行为规则

- **一连接一 Client**：每个 `daemon_connect` 建立一条独立的 socket 连接，连接表 `HashMap<String, Connection>` 由 `connections.rs` 持有，记录写队列发送端、所属 webview label 与读任务句柄。
- **读**：一个 tokio 任务读 WebSocket 消息。Text 帧转为 `BridgeEvent::Frame`；Ping/Pong 由 tungstenite 处理；Binary 帧不属于协议，读任务以 1003 关闭连接并发出 `Closed`。连接结束（daemon 关闭、读错误、EOF）时发出唯一一次 `Closed`，再从连接表移除。`Closed` 是连接结束的唯一信号。
- **写**：每连接一个写任务，从容量 256 的 `mpsc` 队列取帧，逐帧 `send`。所有写入都经过这一个任务，帧不会交错。队列满时 `daemon_send` 等待，形成背压。
- **Channel 投递失败**：`Channel::send` 返回错误说明 webview 已不在（关闭或重载），读任务关闭这条 socket 连接并退出，不重试、不缓冲。webview 重新加载后由 `@ello/client` 重新连接并从快照恢复。
- **webview 重载**：监听 webview 的页面加载开始事件，关闭该 webview label 下的全部连接，避免旧页面的连接成为孤儿。
- **帧大小**：tungstenite 的 `max_message_size` 与 `max_frame_size` 设为 80 MiB，不截断任何帧（截断会破坏 JSON-RPC）。上限覆盖 `session.export` 的 64 MiB 内容加 envelope（[会话操作](session-ops.md#协议需求)），以及 base64 后约 5 MB 的图片输入。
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
- `ello` 从 `PATH` 查找。找不到时返回 `DaemonUnavailable`，文案提示安装方式。TODO：从 macOS Dock 启动时 `PATH` 不含用户 shell 的路径，打包发布时再定 `ello` 的定位方式。
- **何时 `start = true`**：`tauri-transport.ts` 在首次连接与用户点击“重试”“启动”时传 true；TS Client 的自动重连传 false（用户可能刚执行了 `ello daemon stop`，自动重连不应把它拉起）。这需要 Client 的 transport 接口在连接时告诉 transport 本次连接的原因（见[对 TS Client 的需求](#对-ts-client-的需求)）。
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

`src/connection/registry.ts` 持有全部连接，负责它们的创建、替换与关闭，并对每个连接调用 `bindClient()`。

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

### 远端连接与 token

桌面版与 TUI 共用同一份远端连接配置文件（格式由远端 WSS 与认证设计定稿，App 按它读写）。App 的需求：

- 文件位于 `ELLO_HOME` 下、与 Server 的 `config.toml` 分开，因为 App 会写入它，而 Server 配置只读；
- 每个远端至少有 `name`、`url`、token；
- App 写入时用 `toml_edit` 保留用户的注释与未知键，文件权限保持 0600；
- token 只在 Rust 侧读写磁盘；webview 在建立该远端连接时调用 `remote_token` 取得，只保存在该连接的内存中，不写入 `localStorage`、日志或错误详情。

Web 版：

- token 来自登录页。勾选“在此设备上记住”时存 `localStorage`，否则存 `sessionStorage`（同一标签页刷新后仍能恢复会话，关闭标签页即失效）。
- 认证失败时清除已保存的 token 并回到登录页。
- token 随协议握手请求发送（握手参数，见[对远端认证的需求](#对远端认证的需求)）。

## 会话命令注册表

作用于当前会话的命令（composer 的 `/` 命令）定义在 `@ello/client`（`client/packages/client/src/commands/`），TUI 与 App 共用同一份清单、参数与执行规则；两端只实现界面回调 `CommandHost`（确认、保存文件、打开会话、写入输入框、提示），并按 `ParamSpec` 渲染各自的选择列表。下面的类型是 App 对 `@ello/client` 的需求，TUI 按同一契约接入；Client 实现时可以调整命名，但不改变语义。命令面板不使用这个注册表（见[命令面板启动器](#命令面板启动器)）。

### 契约（`@ello/client` 导出）

```ts
/** 一条会话命令。H 是界面回调，由前端实现。 */
export interface CommandSpec<H extends CommandHost = CommandHost> {
  id: string;                    // 稳定 ID，例如 "session.fork"；标题、说明、菜单与测试都按它索引
  slash: string;                 // `/` 命令名（不含 "/"，小写连字符）
  aliases?: readonly string[];   // 例如 /new 的 "clear"
  keywords?: readonly string[];  // 额外匹配词（英文），参与排序的前 3 档
  param?: ParamSpec<H>;          // 至多一个参数
  enabled?(host: H): true | Message;                             // true 可用；Message 为不可用原因
  run(host: H, arg: string | undefined): Promise<void>;          // choice 为选项 value；text 为输入文本
}

/** 共享代码不产出任何语言的文案，只产出 key 与参数；各端用自己的文案表渲染（TUI 英文、App 中文）。 */
export interface Message { key: MessageKey; params?: Readonly<Record<string, string | number>> }
export type MessageKey = (typeof messageKeys)[number];
export const messageKeys: readonly string[];      // 全部 key；两端的文案表测试据此检查完整性
export const commandIds: readonly string[];       // 全部共享命令 id；两端的标题表测试据此检查完整性

export type ParamSpec<H extends CommandHost = CommandHost> =
  | { kind: "choice"; optional?: boolean; options(host: H, signal: AbortSignal): Promise<readonly ParamOption[]> | readonly ParamOption[] }
  | { kind: "text"; optional?: boolean; initial?(host: H): string; validate?(value: string): true | Message };

export interface ParamOption {
  value: string;                 // `/export jsonl` 中的 "jsonl"；会话为 ID，回退目标为 seq
  title: string | Message;       // 数据（会话标题、模型名、输入预览）为字符串；固定选项（effort 档位、导出格式）为 Message
  detail?: string | Message;     // 副信息：目录、时间
  keywords?: readonly string[];
  current?: boolean;             // 当前值：打勾并作为初始高亮
  disabled?: Message;            // 不可用原因
}

/** 界面回调；App：src/commands/host.ts；TUI：extensions/host.ts。 */
export interface CommandHost {
  readonly client: ElloClient;                  // 当前连接
  readonly sessionId: string | null;            // 当前会话；草稿为 null
  newSession(): Promise<void>;                  // 在当前执行目录新建，沿用当前模型与 effort（前端决定“新建”的界面形态）
  openSession(sessionId: string): Promise<void>;
  pickSession(): void;                          // /resume 无参数：TUI 打开 resume picker，App 打开命令面板的会话搜索
  setComposer(content: UserInput): void;        // 回退后回填原输入
  confirm(request: ConfirmRequest): Promise<boolean>;
  saveExport(file: { name: string; content: string; format: ExportFormat }): Promise<string | null>;  // 保存位置；取消为 null
  showDocument(doc: { title: string; markdown: string }): void;   // /memory 选中的条目：TUI 为 output 条目，App 为记忆页或只读文档对话框
  notify(message: Message, level?: "info" | "error"): void;       // App：Toast；TUI：local 条目
}

export interface ConfirmRequest { title: Message; body: Message; confirmLabel: Message; destructive?: boolean }

export class CommandRegistry<H extends CommandHost = CommandHost> {
  register(spec: CommandSpec<H>): () => void;   // id、slash 或别名重复时抛错；返回注销函数
  list(): readonly CommandSpec<H>[];            // 注册顺序，即 `/` 补全空查询时的顺序
  get(id: string): CommandSpec<H> | undefined;
  bySlash(name: string): CommandSpec<H> | undefined;   // 名称或别名，不区分大小写
}

export const sharedCommands: readonly CommandSpec[];      // 下表，按表中顺序
export function parseSlash(text: string): { name: string; rawArgs: string } | null;   // 行首 "/" 到第一个空白为名称，其余 trim 后为 rawArgs
```

共享命令（行为由 `@ello/client` 实现，只经 `CommandHost` 与 `ElloClient` 产生效果；表中顺序即注册顺序，按日常频率排列，两端相同）：

| id | slash | 参数 | 可用条件 | run |
| --- | --- | --- | --- | --- |
| `session.new` | `new`（别名 `clear`） | — | 已连接 | `host.newSession()` |
| `session.resume` | `resume` | 可选：会话 ID | 已连接 | 有 ID 时 `host.openSession(id)`；无参数时 `host.pickSession()` |
| `session.model` | `model` | choice：`model.list` 的档案，当前模型 `current` | 已打开会话 | `session.update(model=)` |
| `session.effort` | `effort` | choice：`default`、`off`、`minimal`、`low`、`medium`、`high`、`xhigh` | 已打开会话 | `session.update(model_settings={thinking})`；`default` 传空的 `model_settings` |
| `session.compact` | `compact` | — | 已打开且空闲 | `session.compact()` |
| `session.rewind` | `rewind` | choice：`rewindTargets`，最新的在前 | 至少一个目标 | `host.confirm` → `session.fork(before=seq)` → `host.openSession(new)` → `host.setComposer(原输入)` |
| `session.fork` | `fork` | — | 已打开且空闲 | `session.fork(before=None)` → `host.openSession(new)` → `host.notify` |
| `session.export` | `export` | choice：`markdown`、`jsonl` | 已打开会话 | `session.export(format)` → `host.saveExport({name, content, format})` → `host.notify` |
| `session.rename` | `rename` | text：预填当前标题；1–80 字符 | 已打开会话 | `session.update(title=)` |
| `memory.open` | `memory` | choice：`memory.list` 的条目 | 握手的 `memory` 能力为真 | `memory.read(name)` → `host.showDocument({title, markdown})` |
| `session.delete` | `delete` | — | 已打开会话 | `host.confirm` → 运行中时先以 `run_id` 中断并等待运行结束（最长 10 s）→ `session.delete` → `host.newSession()` |

- **文案**：共享代码只产出 `Message`（key 加参数）。命令标题与一行说明按 `id` 由各端提供：App 在 `src/commands/labels.ts`（中文），TUI 在 `labels.ts`（英文）。两端各有一个测试断言 `commandIds` 与 `messageKeys` 全部有文案，缺一条即失败。
- **回退目标**（`rewindTargets(state, loadEarlier)`）：只含 `UserPromptPart` 的请求；排除 `!` 命令的记录（`metadata.shell`）与全部 `input_ids` 都是系统投递（`task:`、`schedule:`）的记录，混合批次只取用户自己的部分；覆盖整个会话：选项打开时经 `session.read` 向前补齐（最多 5000 条），补齐期间前端显示加载行。
- **草稿中的 `/model`、`/effort`**：`sessionId` 为 null 时 App 的 composer 不调用共享命令，只改草稿参数（app-ui §4.7）。这条分支属于 App，共享命令只处理已打开的会话。
- 回退的确认、导出文件名（`<标题或 id>.<md|jsonl>`，去掉 `/\:*?"<>|` 与控制字符，最长 80 字符）、先中断再删除，都在共享命令中，两端一致。
- TUI 的 `/export [format] [path]` 的路径由 TUI 的 `saveExport` 从 `rawArgs` 取得；共享命令只认第一个词。
- choice 参数的 `rawArgs` 按选项 `value` 不区分大小写精确匹配；不匹配时前端显示选项并以 `rawArgs` 为过滤词（App 是补全浮层，TUI 是选择面板）。
- `!cmd`、`@file`、`$skill` 不是注册表命令：它们是输入的一部分，由 composer 直接处理（`!` 调 `shell.run`，`@` 调 `fs.search`，`$` 调 `skill.list`）。
- 每个前端可以在同一个 `CommandRegistry` 中追加只作用于自身外壳的命令（TUI 的 `/help`、`/theme`、`/quit`）；App 不追加：外壳操作在命令面板与快捷键中。

排序与引用文本（纯函数，App 的补全浮层与命令面板、TUI 的补全与 picker 共用）：

```ts
export interface Rankable { key: string; title: string; keywords?: readonly string[]; detail?: string; order: number; recency?: number }
export interface Ranked<T extends Rankable> { item: T; tier: 1 | 2 | 3 | 4 | 5; matches: readonly number[] }   // matches：title 中命中字符的下标（UTF-16）

/** 按设计规范 §5.3 过滤并排序：所有词都命中才保留；tier 升序，同档 recency 降序（没有时视为 0），再按 order 升序。query 为空时按 order 返回全部、tier 为 1、matches 为空。 */
export function rankItems<T extends Rankable>(items: readonly T[], query: string): Ranked<T>[];

/** `$skill` 补全插入的文本：`$<name>`。与 TUI 相同。 */
export function skillReference(name: string): string;

/** 回退目标，规则见上；loadEarlier 为向前补齐记录的函数。 */
export function rewindTargets(state: SessionState, loadEarlier: (signal: AbortSignal) => Promise<void>, signal: AbortSignal): Promise<readonly { seq: number; content: UserInput; preview: string; at: string }[]>;
```

不提供使用频度记录与打分：补全与面板都按固定顺序加匹配档位排序（app-ui §5.3）。


### App 侧

- `src/commands/host.ts`：`AppCommandHost implements CommandHost`。`client`、`sessionId` 取自路由与 ConnectionRegistry；`newSession` 改路由到草稿并预设参数；`confirm` 打开设计规范 §3.2 的 AlertDialog，以 Promise 返回结果；`saveExport` 在桌面版调 `export_save`，Web 版用 `Blob` 加 `<a download>`；`pickSession` 打开命令面板并直接进入会话搜索；`showDocument` 在记忆页面实现前打开只读的 Markdown 文档对话框（`dialog` 加 streamdown），之后改为跳转到记忆页；`notify` 调 Sonner。`Message` 经 `src/commands/labels.ts` 的中文文案表渲染，命令标题与说明也按 id 在这里提供。
- `src/commands/registry.ts`：一个 `CommandRegistry<AppCommandHost>` 单例，按 `sharedCommands` 的顺序注册全部 11 条，不追加 App 自己的命令。菜单项（SessionHeader、会话行、用户消息的“从这里重新编辑”）通过 `registry.get(id).run(host, arg)` 调用同一批命令。
- `src/composer/slash-completion.ts`：`parseSlash` → `rankItems(registry.list())` → 浮层；参数阶段按 `ParamSpec` 渲染选项或预填文本（app-ui §3.12）。
- `src/composer/`：`@` 文件补全（`file-completion.ts`，调 `fs.search`，不重排结果）、`$` skill 补全（`skill-completion.ts`）、`!` 命令模式（`shell-mode.ts`，调 `shell.run`）。

## 命令面板启动器

命令面板（⌘J）是 App 独有的全局启动器，只负责“去哪”。它有自己的注册表，与会话命令注册表分开：两者的执行环境、可用范围和扩展者都不同。

```ts
// src/palette/launcher.ts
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

内置来源（`src/palette/sources/`）：`sessions.ts`（最近 5 个与跨连接搜索，`recency` = max(最近访问, 最近活动)）、`new.ts`（新会话与“在其他位置新建会话…”子页）、`connections.ts`（切换连接、启动本机服务）、`go.ts`（设置、快捷键）、`appearance.ts`（三个主题）。`src/palette/CommandPalette.tsx` 汇总所有来源，调用 `rankItems` 后按 app-ui §5.3 分组与截断。

- **不变量**：`run` 只能拿到 `Navigator`。面板模块不导入 `@ello/client` 的会话方法；一个类型测试与一个 import 规则测试守住（见测试要点）。
- `src/keymap.ts`：全局快捷键 id → 键位（`app.new-session` → ⌘⇧O、`app.palette` → ⌘J、`app.shortcuts` → ⌘/ 等），处理器调用 `Navigator` 或布局 action；面板条目按 `shortcutId` 显示键位。快捷键不放在任何注册表的条目中：TUI 与 App 的键位不同，面板与菜单只需要显示文本。
- 后台预读：`sessions.ts` 在连接建立后的空闲时间（`requestIdleCallback`）把每个连接的会话补读到 200 条，面板打开时不等网络。

## 渲染与性能

- **按帧合并**：在连接投影 store 的同步桥中完成（见“状态管理”），每帧最多一次 React 更新。
- **结构共享**：reducer 更新时未变化的 transcript 条目保持引用不变（对 `@ello/client` 的需求），App 的条目组件用 `React.memo` 按引用比较，流式期间只有最后一条重渲染。
- **selector**：组件用窄 selector 读取（例如会话行只取 `[title, status, updatedAt]`，配合 zustand 的 `useShallow`），侧栏不因 transcript 的流式更新而重渲染。
- **streamdown**：按块 memo，只重新解析最后一块；`components` 映射与插件对象定义在模块顶层，保持引用稳定。
- **分页**：打开会话只读取最近一页记录，向上滚动时按 `seq` 读取更早的一页（对协议的需求）。
- **工具组折叠**：折叠时不渲染子行内容。
- **命令面板与补全**：`rankItems` 每次输入在全部条目上同步执行（面板约 15 个固定条目加每个连接最多 200 个会话；`/` 约 10 条命令；`$` 为 skill 列表），条目数在千以内，不做去抖。面板的会话数据来自后台预读，打开时不发请求。面板关闭时卸载列表。

## 对上下游的需求

协议 v1 与 TS Client 与本文件同期设计。下面列出 App 依赖的能力，具体方法名、字段名与形状以协议设计和 TS Client 设计为准；App 实现时按它们的定稿对接，不自行定义协议。

### 对 TS Client 的需求

1. **可注入 transport**：一个双向的文本帧通道接口，包含连接、发送、接收帧、关闭和关闭原因。`connect` 接收本次连接的原因（首次 / 自动重连 / 用户重试），`tauri-transport.ts` 据此决定 `daemon_connect` 的 `start`。浏览器 WSS transport 由 TS Client 提供，桌面版远端与 Web 版直接使用。
2. **store**：`subscribe(listener)` 与 `getSnapshot()`；状态更新时未变的部分保持引用（结构共享）。App 的 `bindClient` 只依赖这两个方法。
3. **连接状态**：连接中 / 已连接 / 重连中（第几次、下次重试时间）/ 不可用（原因区分认证失败、版本不兼容、transport 失败、本机 daemon 未运行），以及“立即重试”（以“用户重试”原因连接）。
4. **daemon ID 变化**：重连握手发现 daemon ID 变化时重新订阅当前会话，并在会话投影中标记“已重新同步”（App 据此插入系统提示、丢弃流式临时内容）。
5. **会话列表投影**：按连接给出会话条目（ID、标题、首条输入预览、状态、最近活动时间、执行目录、是否有待交付输入），按游标分页，支持 `limit` 最大 200；提供“重新读取第一页”。已订阅会话的状态与标题以订阅投影为准覆盖列表条目。
6. **会话投影**：transcript 条目有稳定 ID；用户输入区分用户提交与系统投递；流式中的助手文本与思考（含思考耗时）；工具调用的生命周期状态与所属 ToolRound；待交付输入队列；当前运行的状态与 `run_id`；compaction、模型重试（丢弃已显示的增量）、断线恢复的标记；会话参数（模型、effort、标题）以及每次 `session.updated` 的变化项（App 的切换提示）。
7. **工具视图模型**：一个纯函数，从 `ToolCallPart`、结果 part 和 `display`/`summary` 算出卡片数据：状态、标题、参数摘要、结果摘要，以及通过 Ajv 校验后的内置工具 `input`/`output`（校验失败时为空，界面走通用渲染）。TUI 与 App 共用它。
8. **操作**：新建、删除、订阅/退订、提交输入（类型 steer/follow_up、文本与图片 part，自动生成并在重发时复用输入 ID）、中断（带 `run_id`，返回被撤回的未交付输入）、按 `seq` 读取更早的记录、`fs.search`（可取消）、`shell.run`、`session.update`、`session.fork`、`session.export`、`session.compact`、`skill.list`、模型列表。
9. **会话命令注册表**：上节的 `CommandSpec`、`ParamSpec`、`Message`、`messageKeys`、`commandIds`、`CommandHost`、`CommandRegistry`、`sharedCommands`、`parseSlash`、`rankItems`、`skillReference`、`rewindTargets`。
10. **错误**：请求失败统一为带 `code`、`message`、`data` 的错误对象。

### 对协议的需求

1. **会话列表**：`session.list` 不带 `cwd`、`agent` 返回全部会话（[会话操作 §列表](session-ops.md#列表)）；`limit` 可到 200。没有“列表已变化”通知，App 按设计规范 §3.1.1 的时机刷新。
2. **新建**：远端入口可以不传执行目录，由 Server 使用 profile 的 workspace；本机入口必须传。
3. **删除**：Server 拒绝删除有活动运行的会话（B2002），App 先中断再删除（设计规范 §4.4）；订阅该会话的 Client 收到关闭通知。
4. **订阅快照**：包含最近一页 transcript、队列、运行状态（含 `run_id`）、会话参数，以及最早已加载记录的 `seq`，供向上分页。
5. **读取记录**：按 `seq` 向前分页读取（`before_seq` 与 `limit`）。
6. **输入**：文本与图片 part（图片为 base64 的 `BinaryContent`），类型 steer/follow_up，输入 ID 幂等。
7. **中断**：可以携带 `run_id`；`run_id` 不是当前运行时不产生效果；响应中返回被撤回的未交付输入（与 TUI 的需求相同）。
8. **文件补全**：`fs.search(cwd, query)`，浏览与搜索两种模式、范围与顺序由 Server 决定（与 TUI 相同，见[协议 v1](../protocol/README.md)），可取消，结果带截断标记。
8a. **`!` 命令**：`shell.run` 在会话执行目录中执行命令；空闲时结果写入会话历史、不开始运行；运行中立即执行，结果像 steer 一样在下一次模型请求前交付（与 TUI 相同）。结果以可回放的记录出现在 transcript 中。
9. **模型列表**：返回当前连接可用的模型（模型档案名、是否接受图片），供模型药丸与 `/model`；会话快照给出当前模型是否接受图片，供 composer 禁用附件入口。
10. **skill 列表**：`skill.list` 以会话或执行目录为范围，返回名称与描述（[Skill](skills.md)）。
11. **会话操作**：`session.update`（模型、effort、标题）、`session.fork`、`session.export`、`session.compact`（[会话操作](session-ops.md#协议需求)、[Engine §切换](engine.md#切换)）。
12. **帧大小**：传输层单条消息上限大于 `EXPORT_MAX_BYTES` 加 envelope；Server 接受至少 8 MiB 的单帧输入。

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
| `dev` | Vite 开发服务器（Web 版），`/ws` 代理到 `ELLO_DEV_SERVER` |
| `build` | `tsc --noEmit && vite build`，输出 `client/packages/app/dist/` |
| `preview` | 用 `dist/` 启动 vite preview，同样代理 `/ws`（E2E 使用） |
| `typecheck`、`test` | `tsc --noEmit`、`vitest run` |
| `e2e` | `playwright test` |
| `tauri:dev`、`tauri:build` | `tauri dev`、`tauri build --bundles deb,rpm` |
| `bridge:test` | `cargo test --manifest-path src-tauri/Cargo.toml -p ello-bridge` |

- **Web 构建产物**：`client/packages/app/dist/`（`index.html`、`theme-boot.js` 加带内容哈希的静态资源）。claw 镜像把这个目录作为静态站点，与 WSS 端点同源提供。产物不含任何连接地址或 token，运行时从 `location` 推导。
- **桌面构建**：`tauri.conf.json` 的 `frontendDist` 指向 `../dist`，`beforeBuildCommand` 为 `pnpm build`。同一份前端产物，运行时用 `@tauri-apps/api/core` 的 `isTauri()` 选择连接来源。Linux 包输出到 `src-tauri/target/release/bundle/deb/` 与 `bundle/rpm/`。
- **Linux 包格式**：deb 与 rpm，均由 Tauri bundler 直接生成（rpm 需要 `rpmbuild`，本机已有）。不打 AppImage：它在构建时联网下载 linuxdeploy，运行时依赖 FUSE。
- **Linux 系统依赖**：`webkit2gtk-4.1`、`libsoup-3.0`、`javascriptcoregtk-4.1`、`gtk+-3.0` 的开发包。本机已安装（pkg-config 查得 2.52.1、3.4.2、2.52.1、3.24.38）；`ello-bridge` 不需要它们。App 不使用托盘图标，不需要 appindicator。
- **根目录编排**：
  - `client/package.json` 的 `typecheck`、`test` 改为 `pnpm -r` 覆盖所有包；
  - `make check` 增加 `pnpm --dir client --filter @ello/app build` 与 `bridge:test`（离线、无 GUI 依赖）；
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
- **token 对比度**：`theme/contrast.test.ts` 解析 `tokens.css`，对 [App 设计规范 §1.1](../design/app-ui.md#11-颜色) 列出的每个组合计算对比度，文字 ≥ 4.5、控件边界与焦点环 ≥ 3。
- **颜色字面量**：扫描 `src/**/*.tsx`（除 `src/ui/` 与测试），不出现 `#[0-9a-f]{3,8}`、`rgb(`、`oklch(` 字面量。

### 状态管理测试（`make check`）

- **单向一致**：对一个 fake transport 驱动的真实 `ElloClient` 推送 50 条通知，运行一次 rAF 后 `views[id] === client.getSnapshot()`；50 条通知只触发一次 store 写入。
- **结构共享传递**：流式更新最后一条助手消息时，其余 transcript 条目组件不重渲染（渲染计数）；侧栏会话行不重渲染。
- **解绑**：`reloadRemotes` 删除一个远端后，`views` 中没有该连接的键，旧 client 的通知不再写入。
- **写入边界**：`src/stores/connections.ts` 不导出 store 实例（类型测试：`import { store }` 编译失败）。
- **偏好持久化**：修改主题、侧栏宽度后重新创建 store，从 `localStorage` 恢复相同值；`recentSessions` 超过 20 条时丢弃最旧的。

### 会话命令注册表与排序（`@ello/client` 的 Vitest，`make check`）

- **正常**：`rankItems` 对标题“分叉当前会话”与查询 `分叉`（前缀，tier 2）、关键词 `fork`（tier 2）、`fc`（子序列，tier 5，matches 正确）都命中；`当前 分叉` 两个词都命中，`当前 xyz` 不命中；同档内 `recency` 大的在前，再按 `order`。
- **边界**：空查询按 order 返回全部；全角 `ｆｏｒｋ` 与 `FORK` 经 NFKC 与小写后命中；词边界在中文与 ASCII 交界处成立（`ello修复` 中 `修` 为词首）；关键词不参与子序列；`detail` 只参与子串档。
- **解析**：`parseSlash("/export jsonl ~/a.md")` 得到 `{name: "export", rawArgs: "jsonl ~/a.md"}`；`parseSlash("/fork")` 的 `rawArgs` 为空串；不以 `/` 开头返回 null；`bySlash("CLEAR")` 返回 `session.new`。
- **注册表**：重复 id、slash 或别名时 `register` 抛错；注销后 `get`、`bySlash` 返回 undefined；`list()` 保持注册顺序。
- **文案完整性**：`src/commands/labels.ts` 覆盖 `commandIds` 与 `messageKeys` 的每一项，缺一条测试失败；共享代码中不出现中文或英文的用户可见字符串（源码扫描）。
- **共享命令**（fake `CommandHost` 与 fake `ElloClient`）：`session.fork` 在运行中 `enabled` 返回 `Message`；`session.rewind` 在 `confirm` 返回 false 时不发 fork 请求，返回 true 时依次 fork、`openSession`、`setComposer(原输入)`；`session.new` 调用 `host.newSession()`；`session.resume` 无参数时调用 `host.pickSession()`、带 ID 时调用 `openSession`；`session.effort` 的 `default` 发送空的 `model_settings`；`session.export` 的文件名去掉非法字符并截到 80 字符；`session.delete` 在运行中先中断再删除；`memory.open` 在握手的 `memory` 能力为假时 `enabled` 返回原因且不发请求，选中后依次 `memory.read`、`showDocument`；`rewindTargets` 排除 shell 记录与纯系统投递、混合批次只取用户部分、目标不足时调用 `loadEarlier`；`skillReference("x")` 为 `$x`。
- **下游失败**：`session.fork` 返回 B2002 时命令抛出带错误码的错误，`host.openSession` 未被调用。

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
- **只负责“去哪”**：类型测试——`LauncherItem.run` 的参数类型上不存在 `client`；import 规则测试——`src/palette/**` 不导入 `@ello/client` 中除类型与 `rankItems` 以外的符号。面板中的会话条目没有删除、重命名入口。
- **子页**：“在其他位置新建会话…”进入子页，输入框清空并出现页名标签；esc 与空输入框的 ⌫ 返回根页并恢复原查询与高亮项。
- **执行**：选中会话后路由改变、面板关闭、焦点在 composer；选中当前会话只关闭面板；“键盘快捷键”关闭面板并打开快捷键对话框，焦点在对话框内；主题条目切换后焦点回到打开前的元素。
- **快捷键提示**：条目的 `kbd` 文本与 `aria-keyshortcuts` 在 macOS 平台为 `⌘⇧O` / `Meta+Shift+O`，在 Linux 平台为 `Ctrl+Shift+O` / `Control+Shift+O`（模拟 `navigator.platform`）。


### 快捷键（`make check`）

- `keymap.ts` 的每个快捷键在两个平台上都生成显示文本；全局处理器在 macOS 平台对 `ctrlKey+metaKey` 的组合不触发，对 `repeat` 与 `defaultPrevented` 的事件不触发。
- 冲突表守护：一个测试断言 `keymap.ts` 中不出现 §6.2 列出的系统保留组合（⌘Q、⌘W、⌘H、⌘M、⌘C、⌘V、⌘X、⌘A、⌘Z、⌘⇧Z、⌘`、⌘K、⌘F）与任何 ⌥、⌃ 修饰的组合，且 cmdk 的 `vimBindings` 为 false。

### Rust 测试（`make check`）

- `ello-bridge` 单元测试：测试代码内起一个 `UnixListener` 加 tungstenite 服务端，验证文本帧往返、Binary 帧导致 1003 关闭、80 MiB 以内的大帧完整通过、对端关闭只产生一次 `Closed`、写队列满时 `send` 等待、socket 不存在时 `connect(start=false)` 返回 `DaemonNotRunning`、socket 不存在且找不到 `ello` 时 `connect(start=true)` 返回 `DaemonUnavailable`；用一个睡眠 60 s 的假 `ello` 脚本验证 30 s 超时返回 `DaemonUnavailable` 且该进程已被结束（以可配置的超时参数缩短到 1 s 测试）；远端配置读写保留注释与未知键、写入后权限为 0600。

### 需要真实 Server 的验收

- **桥接集成测试**（`ello-bridge/tests/`）：用临时 `ELLO_HOME` 经 `connect(start=true)` 启动真实 daemon，发送握手请求，收到合法的握手响应；`ello daemon stop` 后收到 `Closed`，随后 `connect(start=false)` 返回 `DaemonNotRunning`；再次 `connect(start=true)` 后握手中的 daemon ID 与第一次不同。
- **Playwright E2E（`make test-live`）**：启动 Server 的 WS 入口（loopback、测试 token）和 `vite preview`，在 Chromium 中：
  1. 登录 → 新会话 → 发送一个会触发工具调用的任务 → 看到流式回答与工具行 → 再发送一个长任务，运行中输入一条消息按 ⌘↩（Linux 为 Ctrl+Enter），QueueStrip 出现“排队” → 按 esc 中断，界面回到可输入状态且那条消息回到输入框 → 刷新页面，会话与 transcript 恢复；
  2. 输入 `@` 选择一个文件后提问，回答引用了该文件内容；输入 `!ls` ↩，transcript 出现“你运行的命令”条目；
  3. `/effort` ↩ 选“高”，transcript 出现“思考强度：高”，再发一条消息成功完成；
  4. `/fork` ↩，路由切到新会话，标题带 `(fork)`；`/rewind` ↩ 选第一条用户输入并确认，composer 中出现该输入的文本；
  5. `/export markdown` ↩，Playwright 捕获下载，文件内容以 `# ` 开头并含第一条用户输入；
  6. Ctrl+J 打开命令面板，断言页面收到按键且浏览器没有打开下载页；输入另一个会话标题的一部分并 ↩，切换到该会话；
  7. 会话行菜单“删除”一个会话并确认，侧栏中消失；
  8. 真实浏览器中跑 axe（启用 `color-contrast`），亮暗两种主题各一次，命令面板与 `/` 补全浮层打开状态各一次。
- **截图**：空状态、流式回答中、工具行与 diff、命令面板根页与子页、`/` 补全的命令与参数阶段、`@` 补全的目录列表、删除确认、设置、亮色与暗色、375px 窄屏，由 Playwright 保存到报告目录，供人工复核。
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
