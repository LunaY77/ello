# 演变计划与重构方案

设计见 [README.md](README.md)，现有代码的问题见 [frontend-review.md](frontend-review.md)。基线是 `origin/dev`（`9e2be6f6`），它与 `master`（`72307254`）的文件内容相同，只是提交历史不同。

## 1. 演变计划

| 阶段 | 用户能感到什么 | 包含 |
| :-- | :-- | :-- |
| **一、换骨架** | 侧栏会展开收起；一次只看一个会话 | 第 0–2 批 |
| **二、看得全** | 几十个会话找得到；一眼看完所有 Bot | 第 3 批 |
| **三、定得快** | 连着处理等你的事；随时回到原话 | 第 4 批 |
| **四、收尾** | 旁问和对照顺手；窄窗口好用；旧界面清干净 | 第 5–6 批 |

**以后再考虑，这次不做**
- 任务页改版。这次只把右侧详情换成一叠，列表不动。
- 安卓端同步「等你处理」和一叠。PR #164 正在做安卓端，先告诉对方名词和接口变了。
- 把一格拖成独立窗口。
- 会话很多时，自动给安静的会话归档。
- 补头像。现在只有 9 张，Bot 多了会重复。

**已拍板**：底板带 Bot 自己的颜色；打开应用先到「所有 Bot」。

## 2. 契约改动

顺序按仓库规定：IDL → 服务端 → CLI → 界面。改 IDL 时，一并更新 `docs/openapi.json`、`schema.d.ts`、`cli/internal/api/`、两份 `fake-backend.ts` 和双份 `skills/ello`。

### C1 任务记录能定位到原话

**现状**：`work_items.session_id` 只到会话。但任务创建、状态变化和提问时，服务端已经调用 `emitWorkItemActivity`（`server/biz/service/bot/workitem/service.go`），在会话里写一条 `session.activity`。`PublishActivity` 返回这条记录的 `SessionNode`，现在返回值被丢掉了。

**数据库**（新增一个迁移，写法参照 `00007`）
```sql
ALTER TABLE work_items ADD COLUMN source_node_id TEXT;
ALTER TABLE work_item_comments ADD COLUMN source_session_id TEXT;
ALTER TABLE work_item_comments ADD COLUMN source_node_id TEXT;
ALTER TABLE work_item_comments ADD COLUMN source_run_id TEXT;
```
全部可空，不回填旧数据。

**对外结构**
```proto
message WorkItemSourceView {
  string session_id = 1;
  string node_id = 2;
  int64 seq = 3;               // 从 session_nodes 取，不另存
  optional string run_id = 4;
  bool reachable = 5;          // 节点仍在当前分支上
}
```
`WorkItemView`、`WorkItemCommentView` 和 `agent_bridge.proto` 里对应的内部结构各加一个可选的 `source`。

**每种情况的位置怎么来**

| 发生了什么 | 位置 |
| :-- | :-- |
| 创建任务 | 创建时写入的活动记录，存到 `work_items.source_node_id` |
| Bot 提问 | 提问时写入的活动记录，存到那条提问评论 |
| 状态变化 | 同上，存到那条状态评论；没有评论行的，不补 |
| Bot 写普通评论（`InternalAddComment`） | 现在不留记录。增加动作 `commented`，写入活动后存位置 |
| 用户回答 | 回答进入会话后的那条输入记录 |
| 用户在界面上写评论 | 没有原话，留空 |

**实现要点**
1. `emitWorkItemActivity` 改为返回节点。它在主事务之后执行，所以位置要用一个小事务补写，并发出变更事件，让界面刷新。
2. 补写失败只记日志，任务操作照样成功。
3. 读者没有权限看那个会话时，不返回 `source`。
4. `commented` 会让会话里多出活动行。它要并进现有的「N updates」折叠，不能单独刷屏。

**界面怎么用**：拿 `seq` 调现有的 `GET /v1/sessions/{sid}/records`，`before_seq` 和 `after_seq` 各取一段，不需要新接口。标出这条记录之前、同一个 `run_id` 里最近的一段 Bot 回复；用户说的话就标那句本身。

### C2 会话列表够用

| 位置 | 新增 | 用途 |
| :-- | :-- | :-- |
| `SessionView` | `last_message_preview`：最后一条正文，去格式，最长 120 字 | 列表第二行、缩略图 |
| `SessionView` | `origin_bot_id`、`origin_bot_name` | 谁交代的 |
| `ListSessionsRequest` | `origin_bot_id` | 按来源筛选 |
| `ListSessionsRequest` | `live`：`true` 只要活跃，`false` 只要安静，不传为全部 | 两段分开取 |
| `BotRuntimeSummary` | `session_count` | 「后端的会话 34」 |

「活跃」由服务端统一定义：正在运行、有待处理或有未读。`last_message_preview` 要先经过现有的敏感信息脱敏。

### C3 CLI

- `ello items show` 的 JSON 带上 `source`。
- 会话列表命令支持 `--from <bot>`、`--live`，JSON 带上 C2 的字段。

## 3. 分批

每批一个 PR（第 0 批除外），目标分支 `dev`，合并后应用都能正常使用。不加新旧界面开关。

```
0a 契约 ───────────────┬──────────────→ 3 ─→ 4 ─→ 6
0b 整理 ─→ 1 侧栏 ─→ 2 会话 ─┴─→ 5 旁问 ────────┘
0c 文案（随时，先于 6 完成）
```
第 1–4 批都会改 `Root.tsx` 和 `workbench.ts`，要按顺序做。

### 第 0a 批：契约

做 C1、C2、C3。
**测试**：每种情况各一例；旧数据为空；时光倒流后 `reachable` 为假；没有权限时不返回；补写失败时任务仍成功；`live` 两段合起来等于全部，不重不漏。

### 第 0b 批：前端整理，不改界面

分成几个小 PR：
1. **修假终端**（审视第 1 条），最先提。
2. **「等你处理」统一**：在 `features/approvals` 新建 `useAttention()`，返回 `{ entries, total }`。每条含来源 Bot、标题、等待起点、任务 id 或审批 id、会话 id。`Root`、`Sidebar`、`CommandPaletteDialog` 改用它。排序按等待起点，不按 `updated_at`，否则有人评论后就会跳到后面。
3. **删旧标签页模型**：`mainTabs`、`activeMainTabId`、`rpTabs`、`rpMax`、`split`、`activeTab`。
4. **拆出共用部件**：从 `ItemDetailView` 拆出经过、问题、回复框；从 `Transcript` 拆出只读版本，接受 `{ sessionId, aroundSeq, marks }`。

**验收**：界面没有变化，现有测试通过。

### 第 0c 批：补齐双语

见审视第 5 条。按目录分几个小 PR：先 `features/approvals` 和 `lib/errors.ts`，再 `features/session`，最后其余。同时加检查，防止新增。
**验收**：切到 English 后，把审批、报错、工具过程、设置、快捷键表各看一遍，没有中文。用户自己写的内容除外。

### 第 1 批：侧栏与外壳

**做什么**
1. 新侧栏替代 `AppRail`、底部 `ShellStatus` 和现在的左栏。`Sidebar.tsx` 先抽出拖拽和缓存更新，再换样子；分组拖拽的行为不变。
2. `store/prefs.ts`：增加 `sidebar.pinned`，默认 `false`；原来的 `collapsed` 和宽度不再使用。升级偏好版本时同步 `public/theme-boot.js`。
3. 展开状态是临时的，不存储。打开菜单、正在拖拽、侧栏里有输入框聚焦时保持展开。
4. 顶栏换成去处按钮加会话名。此时「所有 Bot」先指向现在的首页，第 3 批再换。
5. 设置目录放进侧栏；`/settings/:tab?` 路由不变。
6. 变量：`--bot-hue`、`--bot-chroma`、`--floor`、`--paper`，以及四个层级变量。色相从头像预设取；上传的头像取主色，取不到就用中性。

**动到**：`components/layouts/AppShell.tsx`、`layout-math.ts`、`use-mac-traffic-lights.ts`，`features/sessions/components/Sidebar.tsx`、`BotRow.tsx`、`BotFolderRow.tsx`，`features/connection` 的主机与状态，`features/settings`，`app/routes/Root.tsx`、`Settings.tsx`，`lib/keymap.ts`，`store/prefs.ts`，`src/index.css`。删 `AppRail.tsx`。

**验收**
- 原图标列、底栏的每个入口都能找到，列成对照表贴进 PR。
- 悬停展开、固定、键盘进入、触屏都正常；快速划过侧栏不会展开。
- macOS 红绿灯不被挡；网页打开时展开侧栏，画面不闪不盖。
- 12 种底色在明暗两套下，文字对比度都达标（加进 `contrast.test.ts`）。
- 量一次展开动画的帧时间，把数字写进 PR。

### 第 2 批：一个会话

**新的布局数据**（`store/workbench.ts`，存到 `ello.workbench.spaces.v3`）
```ts
type LayoutNode =
  | { type: 'group'; id: string; tabs: string[]; active: string }
  | { type: 'split'; id: string; dir: 'row' | 'col'; ratio: number; a: LayoutNode; b: LayoutNode };

interface BotSpaceV3 {
  currentSessionId: string;
  /** 每个会话一棵树；会话本身永远在树里，关不掉。 */
  layouts: Record<string, LayoutNode>;
  tabs: Record<string, SpaceTab>;
}
```
树的增删移合写成纯函数，单独成文件。设计稿 `source/base/store.ts` 里有可参考的写法，但没有处理上限和边界。

**做什么**
1. 主区只渲染 `layouts[currentSessionId]`。只有一格时不显示标签头。
2. 工具打开的规则：已经开着就切过去；没有工具格就在会话右边分出一格；有就放进去。
3. 终端和网页按标签 id 挂在稳定的容器里，换位置只移动容器，不重新挂载。
4. 切换会话时，不在当前布局里的网页走现有的 6 个上限的休眠机制；终端留在连接池。
5. 最多 4 格，每格不小于 320×200；放不下时，拖放显示不可放。
6. `features/connection/model/workbench-command-dispatcher.ts` 的映射见下表。
7. 去掉 `SpaceTabBar`、`NewTabLauncher`。后台进程入口移到顶栏。
8. 右侧检查器暂时保留，等第 3、4 批接手后删除。

| `workbench.command` | 新布局里的动作 |
| :-- | :-- |
| `open_tab`，带 `session_id` | 放进该会话的布局；不是当前会话时，只显示就绪提示，不抢焦点 |
| `open_tab`，不带 `session_id` | 放进该 Bot 主对话的布局 |
| `pane: primary / secondary` | 都放工具格，不再区分 |
| `focus_tab` | 切到那个会话并聚焦 |
| `toggle_split` | 收起或恢复工具格 |
| `close_tab`、`cleanup_lease` | 在所有会话的布局里查找并关闭 |

回执 `layout_applied` 的时机不变。CLI 参数保持兼容，不改服务端。

**v2 → v3 迁移**（纯函数）
1. `primary.activeTabId` 是会话就作为当前会话，否则用主对话。
2. 工具标签有 `sessionId` 的归那个会话，没有的归当前会话。
3. 右栏原来有内容的，迁移后右边仍是那一格，保留 `splitRatio`。
4. 旁问标签放到来源会话旁边。`home`、`launcher`、`draft` 不迁移；草稿文字在 `composer-drafts` 里，不会丢。
5. 解析失败就用默认布局，并保留 v2 数据。v2 保留一个版本后再删。

**快捷键**

| 键 | 现在 | 改为 |
| :-- | :-- | :-- |
| `⌘B` | 收起左栏 | 固定或取消固定侧栏 |
| `⌘\` | 双栏分屏 | 收起或恢复旁边一栏 |
| `⌘J` | 终端 | 不变 |
| `⌘T` | 新建子会话标签 | 新建会话 |
| `⌘W` | 关闭标签 | 关闭当前聚焦的工具页；聚焦在会话上时不响应 |
| `⌃1–9` | 切标签 | 切当前那一格里的标签 |
| `⌘L`、`⌘⇧M` | 右侧栏 | 第 4 批删除检查器时一起去掉 |
| `⌘↑`、`⌘↓` | 无 | 拉远、拉近（第 3 批） |

**动到**：`store/workbench.ts`，`app/routes/BotSpaceWorkspace.tsx`、`Root.tsx`、`terminal-reconciliation.ts`、`space-route-helpers.ts`，`features/workspace-panel` 的终端和网页容器，`workbench-command-dispatcher.ts`，`use-global-shortcuts.ts`，`lib/keymap.ts`。

**验收**
- 迁移：至少 6 份真实形状的 v2 数据，包括空的、损坏的、25 个标签的、带旁问的、带租约的、只有主对话的。
- 升级前开着的终端，升级后还能输入，历史输出还在。
- 来回切 3 个会话，布局、滚动位置、网页内容都不变，网页不重新加载。
- `ello space stage` 在当前会话、别的会话、别的 Bot 三种情况下都正确；租约到期能清掉。
- 拖拽、调宽、放大在真实 Electron 窗口里试过。

### 第 3 批：一个 Bot、所有 Bot

**路由**

| 路由 | 现在 | 改为 |
| :-- | :-- | :-- |
| `/` | 首页或恢复上次 | 所有 Bot |
| `/b/:botId` | 主对话 | Bot 页；`?tab=chats / items / about` |
| `/s/:sessionId` | 某个会话 | 不变，主对话也走这里 |

`paths.bot.getHref` 现在的调用处大多是想去主对话，要逐个改成会话地址：`navigation.ts`、`open-target.ts`、`InboxCard`、`DelegationCard`、`SessionActivityRow`、`ItemDetailView`、`MissionControl*`、`Root`。主对话的会话 id 用 `BotView.home_session_id`，为空时先确保创建。

**做什么**
1. Bot 页三个切页。会话页发两个查询：`live=true` 全取，`live=false` 分页取。
2. 资料页接手检查器的「记忆」「设置」，直接复用 `BotSettingsView`、`BotInfoDrillsMemory`。
3. 所有 Bot：每个 Bot 最多 3 个缩略图。只渲染看得见的 Bot。
4. 缩略图是静态的：标题、最近几条消息的纯文字、有没有待答问题。数据用已缓存的记录，没有就只用 `last_message_preview`。不为缩略图单独拉记录。
5. 转场用 View Transitions，不支持时直接切换。

**验收**
- 20 个 Bot、其中一个有 100 个会话的假数据，首屏和滚动不卡；把请求数和渲染时间写进 PR。
- 搜索能搜到没加载的会话；按来源筛选正确。
- 系统通知、旧书签、`⌘K` 都跳对地方。
- 0 个 Bot、只有 1 个 Bot、Bot 已暂停、断线时，画面正常。

### 第 4 批：一叠

**放在哪**：卡片放 `features/approvals`，原会话窗口从 `features/session` 导出，在 `app/routes` 里组合。打开状态放 `store/overlays.ts`：`{ itemId } | null`。地址不变，返回键先关卡片。

**做什么**
1. 接上所有入口。写一个 `openItem(id)`，所有地方只调它。
2. 回答走现有的 `POST /v1/items/:id/comments`，带 `reply_to_ask_id`。返回 409 时重新取数据，显示对方的答案。
3. 顺序在打开时定下来，处理过程中不重排；新来的排到最后。
4. 草稿存 `composer-drafts`，键为 `item:<id>`，关掉再打开还在。
5. 「回到原话」：关卡片 → 切到会话 → 按 `seq` 取附近的记录 → 滚过去并亮一下。原话不在已加载范围内时，先显示那一段，上下都能继续加载。
6. 会话顶部的任务行；会话里的任务动态、`NeedsYouInlinePrompt` 点开也是一叠。
7. 任务页右侧抽屉换成一叠，`j / k / Enter / Esc / B` 保留。
8. 删检查器剩余部分、`ItemsPanel`、旧的 `ItemDetailView` 外壳和 `⌘L`、`⌘⇧M`。

**键盘**：打开后聚焦在卡片上；`1–9` 选择，`⇧` 加数字填入输入框再补充；`Enter` 去下一件；`Esc` 关闭；`Tab` 不会跑到卡片外面。

**验收**
- 设计文档「各种情况」表逐行过一遍，附截图。
- 连续处理 3 件不同 Bot 的事；中途来了新的，顺序不乱。
- 断网提交不丢草稿；两个窗口同时回答同一题，后到的显示对方的答案。
- 原话在几千条之前也能直接跳到。
- 卡片打开时，原生网页不会盖住它；关闭后网页恢复。

### 第 5 批：旁问与对照

1. `ForkThreadTab` 接到新布局，去掉假数据分支。
2. 三种去处用现有接口：`merge`、`promote`、直接关闭。`merge` 在旁问还在回答时会返回 409，此时按钮不可用。
3. 原会话里留一行，数据来自 `SessionView.side_chats`；带回后接上结论。
4. 会话列表的「放到旁边」。同一个会话不能同时出现两次。

**验收**：主会话运行中也能旁问；刷新后旁问还在；带回的结论确实进入主会话下一轮的输入，用真实模型验证一次；转成会话后出现在列表里。

### 第 6 批：收尾

1. 三档窗口宽度，最小到 720×480。
2. 去掉不再使用的组件、文案、快捷键、偏好项；全仓搜一遍旧名字。
3. 更新剩下的文档，重做 `docs/product/assets` 截图。
4. 更新 Storybook 和端到端测试：`bot-spaces`、`workbench`、`workbench-panels`、`mission-control`、`browser-tab`。

**验收**：1600、1280、1024、800、720 五档宽度，明暗、中英，逐屏对照 `assets/`。

## 4. 要改的文档

跟着对应的 PR 改，不要攒到最后。

| 文档 | 改什么 | 批次 |
| :-- | :-- | :-: |
| `DESIGN.md` §1、§3.1、§3.5 | 去掉 40px 图标列、24px 底栏、36px 单层顶栏的规定；加 Bot 底色、纸面圆角、层级变量；启动后先到「所有 Bot」 | 1 |
| `DESIGN.md` §2 第 5 条 | 任务页点击行改为打开一叠，仍不直接改状态 | 4 |
| `docs/product/02` | 整篇重写：侧栏、变焦、顶栏、快捷键、窗口宽度 | 1、3 |
| `docs/product/03` | 等你处理与未读的显示位置，通知落点 | 1、4 |
| `docs/product/04` | 右侧四切页检查器改为 Bot 页的资料与任务 | 3 |
| `docs/product/05` | 旁问的入口和去处；会话操作的位置 | 2、5 |
| `docs/product/06` | `ItemDetailView` 相关段落改为一叠；补原话定位；任务页 | 0a、4 |
| `docs/product/07` | 说明命令授权不进一叠 | 4 |
| `docs/product/08` | 整篇重写：每个会话一套布局、最多 4 格、`ello space stage` 的映射 | 2 |
| `docs/product/09` | 网页的位置，新的遮挡场景 | 2 |
| `docs/product/10` | 委派会话的展示位置，来源字段 | 0a、3 |
| `docs/product/01`、`11`、`13` | 主机、记忆、设置的入口位置 | 1、3 |
| `docs/frontend/client-architecture.md` | 目录、状态仓库、路由 | 2、3 |
| `docs/frontend/data-flow-and-realtime-sync.md` | `workbench.command` 的映射，`source` 的刷新 | 2、4 |
| `docs/frontend/desktop-electron.md` | 侧栏动画和卡片的避让 | 1、4 |
| `docs/backend/database-schema-and-migrations.md`、`internal-agent-bridge.md`、`control-plane.md`、`realtime-streaming-protocols.md` | 新字段、新动作 | 0a |
| `client/AGENTS.md` | 文案写法、层级变量、布局数据 | 0c、1、2 |
| 根 `AGENTS.md`、`docs/sop/*` | 组件名、测试入口 | 6 |

## 5. 风险

| 风险 | 怎么办 |
| :-- | :-- |
| 布局迁移丢标签或杀终端 | 迁移写成纯函数，用真实形状的旧数据测；旧数据留一个版本 |
| 侧栏展开掉帧 | 第 1 批就量；超过 16ms 一帧时，动画期间固定会话宽度 |
| 缩略图太多拖慢首屏 | 静态内容，只画看得见的，不额外拉数据 |
| 原生网页盖住卡片 | 沿用现有避让计数，每个新浮层都要接 |
| 改版期间 `dev` 上还有别的 PR | 每批合并前先同步；#147 会改浏览器接管，第 2 批前先对齐 |
| 位置记错，跳到不相关的话 | 只用服务端返回的记录，不按文字匹配；没有就显示「打开会话」 |
| `/b/:botId` 含义变了，旧链接跳错 | 第 3 批把调用处逐个列出并测试 |
