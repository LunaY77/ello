# App 工程

本文件定义 `client/packages/app` 的职责、技术栈、数据层、连接与 Token、状态、包结构、Tauri 命令、构建与测试。界面规范见 [App 设计规范](../design/app-ui.md)。

## 职责与边界

App 是常驻 Agent 的一个渠道加一个控制台：用户在这里看主助手 Agent 的会话、读任务的步骤、发消息、开新会话。它只经 Ello 服务的 HTTP API 读写，本机和远端是同一套接口、同一种 Bearer 鉴权。

`@ello/app` 拥有：

- 一套 React 前端，打包为 Web 版和 Tauri 桌面版；
- 基于 `docs/openapi.json` 生成的 HTTP API 类型与 `openapi-fetch` 客户端（`src/lib/api`，`pnpm gen:api`），配合 `zod` 边界校验；
- 长轮询 `GET /v1/changes` 与按连接隔离的 `@tanstack/react-query` `QueryClient`（`ConnectionSession` + `ChangeSyncBridge` + `SessionStreamService` + `OutgoingDeliveryService`）；
- 连接设置：地址加 Token，桌面版能直接读本机服务的 Token；
- 会话列表、对话视图、发消息与新建会话的界面；
- Tauri 主进程：读本机 Token、保存远端 Token、打开外链。

不负责：

- 会话、任务、事件、记录的语义与存储（Ello 服务）；
- 认证、TLS、CORS 的服务端配置（服务的 `[api]` 配置）；
- 模型输出的生成与实时响应的保存（Ello 服务）：App 只经 `GET /v1/sessions/{id}/stream`（SSE）读实时响应，记录写入后以整步替换；
- 定时器的创建（由 Ello 在对话里创建，App 只暂停、恢复、删除）。

依赖方向：

```text
React 组件
  -> TanStack Query（每连接独立 QueryClient：会话、记录、审批、任务、定时、记忆）
  -> store/shell（connection / drafts / outgoing）、store/prefs（偏好）、store/ui（界面状态与有界 LRU）
  -> features/connection/model/connection-session.ts（ConnectionSession：协调同步、流式输出、发送与写操作）
       -> lib/api（openapi-fetch ApiClient、watchChanges、eventsource-parser）--fetch--> Ello 服务 HTTP API
  -> lib/tauri.ts --invoke--> src-tauri（Token 文件、日志桥接）
```

组件读服务端状态通过 TanStack Query hooks，写操作调用 `ConnectionSession`（`useShell()`）的方法；Tauri 调用集中在 `src/lib/tauri.ts`，Web 构建中不会执行到。

## 技术栈

全部依赖写精确版本，由 `client/pnpm-lock.yaml` 与 `src-tauri/Cargo.lock` 锁定，以 `client/packages/app/package.json` 为准。

| 用途 | 选型 | 版本 |
| --- | --- | --- |
| UI 框架 | React、react-dom | 19.3.0 |
| 类型 | TypeScript | 5.9.3 |
| 构建 | Vite、`@vitejs/plugin-react` | 8.3.5 / 6.1.2 |
| 路由 | `react-router`（`createHashRouter`） | 8.5.0 |
| 样式 | Tailwind CSS、`@tailwindcss/vite`、`tw-animate-css` | 4.3.3 / 4.3.3 / 1.4.0 |
| 组件 | shadcn/ui（源码引入）、`radix-ui`、`class-variance-authority` | — / 1.8.1 / 0.7.1 |
| Toast | `sonner` | 2.0.8 |
| 状态 | `zustand` | 5.0.16 |
| Markdown | `streamdown`、`@streamdown/code`、`@streamdown/cjk` | 2.7.1 / 2.0.0 / 1.0.4 |
| 词级 diff | `diff` | 9.0.0 |
| 图标 | `lucide-react` | 1.61.0 |
| class 合并 | `clsx`、`tailwind-merge` | 2.1.1 / 3.7.0 |
| 桌面壳 | `@tauri-apps/api`、`@tauri-apps/cli`、`@tauri-apps/plugin-notification`、`@tauri-apps/plugin-opener` | 2.12.4 / 2.12.4 / 2.8.1 / 2.7.2 |
| 单元与组件测试 | Vitest、jsdom、Testing Library、`axe-core` | 5.0.5 / 30.1.3 / 16.3.3 / 4.14.0 |
| 组件文档 | Storybook（`react-vite`、`addon-a11y`、`addon-docs`） | 10.6.3 |
| 冒烟测试 | `@playwright/test`（Chromium rev 1234） | 1.62.1 |
| 代码规范 | ESLint、`typescript-eslint`、`import-x`、`check-file`、`react-hooks`、`react-refresh`、`eslint-plugin-playwright`、Prettier、`prettier-plugin-tailwindcss` | 见 `package.json` |

不引入 React Query、SWR 或额外的双向长连接库：服务的状态变更经长轮询到达，实时响应经 SSE 读取，读到的数据直接写进 zustand。

Rust 侧（`src-tauri/Cargo.toml` 写 `=x.y.z`）只有 `tauri`、`tauri-build`、`tauri-plugin-notification`、`tauri-plugin-opener`、`serde` 和 `getrandom`（用于临时文件名）。

## 数据层（`src/lib/api`）

### ApiClient

`ApiClient` 对应[服务与控制面](shell.md#http-api-v1-契约)的端点，类型手写在 `types.ts`，不经代码生成。

- 每个请求都带 `Authorization: Bearer <token>`，路径前缀 `/v1`。地址经 `normalizeBaseUrl` 去掉尾部 `/`。
- 非 2xx 响应解析为 `ApiError { status, code, message, details }`，`forbidden`（403）与 `unauthorized`（401）是派生属性。fetch 本身失败（连不上、CORS 拒绝）是 `NetworkError`。取消的请求用 `isAbort` 识别，不当作错误显示。
- 分页：会话列表用 `cursor` 与 `next_cursor`；记录用 `before`、`after` 与 `limit`，响应带 `first_seq`、`last_seq`、`has_more_before`、`has_more_after`。
- 用到的端点：`GET /health`、`GET /models`、`GET /changes`、`GET /events/{id}`、`GET /sessions`、`GET /sessions/{id}`、`PATCH /sessions/{id}`（改名）、`GET /sessions/{id}/records`、`GET /sessions/{id}/raw`（外部 Harness 子会话的原始记录）、`GET /sessions/{id}/stream`（SSE 流式输出）、`POST /sessions/{id}/cancel`（停止子会话）、`GET /sessions/{id}/images/{seq}/{index}`、`POST /sessions/{id}/messages`、`POST /sessions/new-message`、`GET /runs`、`POST /runs/{id}/cancel`、`GET /timers`、`PATCH`/`DELETE /timers/{id}`、`GET /outbox`、`GET /sessions/{id}/outbox`、`POST /outbox/{id}/resolve`、`GET /agents`、`GET /approvals`、`POST /approvals/{id}`、`GET /memory`、`GET`/`PUT`/`DELETE /memory/{name}`、`GET /instructions`、`PUT /instructions/{name}`。

### 长轮询：`watchChanges`

Ello 服务的每次变化都会推进一个全局 seq，`GET /v1/changes?after=<seq>&wait=<秒>` 在有变化或等满 `wait` 时返回。`watchChanges` 是这一个循环，由 `Shell` 启动：

- 第一次请求 `after=0&wait=0`，只取当前 seq，不等。之后每次用上次返回的 seq，`wait=25`。
- 请求超时：`wait` 秒加 10 秒还没返回时自己取消，按失败处理（`PollTimeoutError`）。
- 失败：指数退避，从 1 秒起每次翻倍，最多 30 秒。失败之后的第一次请求用 `wait=0`，服务一恢复就立即知道。401 停止循环，等用户改连接。
- `reset: true`，或返回的 seq 比上次小（服务换了数据目录），或 seq 从 0 变成大于 0：调用 `onReset`，App 把在看的资源全部重读一遍。
- 服务 seq 为 0（全新的服务）时，`after=0` 不会挂起，App 每 5 秒问一次，直到 seq 大于 0。
- 窗口在后台时（`document.visibilityState === 'hidden'`）两次请求之间停 60 秒，回到前台立即续上。
- `stop()` 取消进行中的请求和等待。时钟与可见性都可注入，测试不用真实时钟。

### Shell（`features/connection/model/shell.ts`）

`Shell` 是一个连接上的全部读写，组件经 `useShell()` 拿到它：

- **在看什么就同步什么**：`watchList(query)` 与 `openSession(id)` 登记界面正在显示的列表与会话，返回释放函数；组件卸载时释放，进行中的读取随之取消。
- **变化到达时重读**：`session` 变化重读会话对象，会话正在显示时再用 `after=lastSeq` 追新记录，直到 `has_more_after` 为 false。`run` 变化只给 run ID：认得是哪个会话在跑时重读这个会话，认不出时重读列表第一页，同时刷新健康信息。一次超过 30 个会话变化时直接全部重读。同一批变化里指向同一个会话的 `session` 与 `run` 变化只重读这个会话（和它的记录）一次。
- **重读不乱序**：同一资源的读取经 `Serial` 串行；上一次还在进行时再请求，只记下“再读一次”。
- **重读失败会重试**：changes 的游标已经过了那次变化，不重试就要等下一次变化。会话、记录、列表的重读失败（404 除外）时登记到待重试集合，按 1、2、4…30 秒的间隔把到期的全部重读一遍，又失败的重新登记，直到成功、资源不再显示（同时移出集合）或 `stop()`。集合里最多 50 个；已满时再失败的会话改为重读在看的列表。每次读取最多等 20 秒（经注入的 sleep 计时），超时按失败处理。任何一次读取拿到 401 时清空集合、停止重试和长轮询，连接进入 `unauthorized`。
- **翻页被取消时复位**：翻更早的记录或下一页会话的请求在切走时被取消，`loadingOlder`、`loadingMore` 随之清掉，回来之后还能翻。
- **第一次连通、断线恢复、`reset`**：重读健康信息、全部在看的列表和会话。
- **记录分页**：打开会话读最近 200 条；`loadOlder` 用 `before=firstSeq` 往前翻。
- **健康信息与配置来源刷新**：服务在配置来源变坏、恢复或配置变更时写入 `changes` 的 `models` 实体；`Shell` 收到后立即刷新健康信息，并在模型配置页被订阅时立即重读 `GET /v1/models`。长轮询之外保留每 15 秒（`HEALTH_REFRESH`，测试里为 0 关闭）的定时重读作为飞书连接等其余健康项的兜底。
- **模型配置**：`watchModels()` 登记界面在看 `GET /v1/models`，读一次，之后随 `models` 变更与健康信息更新重读；失败按重试集合处理，`reloadModels()` 给“重试”按钮。Agent 目录沿用分派用的 `agents` slice（`watchAgents()`、`reloadAgents()`），设置页不另存一份。
- **给系统通知用的读法**：`onChanges(listener)` 在每批 `changes`（或全部重读的 `'reset'`）到达时调用；`latestOutboxId()`、`outboxAfter(afterId)`（最多往回翻 3 页、每页 50 行，升序）和 `titleOf(id)` 让通知逻辑只看新出现的待发送队列行。
- **发送**：`send(sessionId, text, attachments)` 与 `sendNew(text, attachments)`，见下节。
- `stop()` 取消全部请求；切换连接或退出时调用。

### 活动与定时器（`features/activity`）

路由 `#/activity/runs|timers|messages`（`config/paths.ts`），侧栏“新会话”下方的入口经 `Sidebar` 的 `nav` 插槽由 `app/routes/Root.tsx` 组合。三页：

- **进行中**：`GET /v1/runs`，每行是会话、触发原因（`trigger_kinds`）、状态、开始时间与时长、失败时的错误；运行中的可经确认对话框取消（`POST /v1/runs/{id}/cancel`），点击跳到会话。
- **定时器**：定时提醒与周期日程分开列出，显示名称或提示摘要、`next_fire_local`、自然语言的 Cron（解析不了就显示原文，`utils/cron.ts`）、状态、上次触发与跳过次数；暂停与恢复（`PATCH`）、删除（`DELETE`，确认后）。`created_by=system` 的没有删除按钮并带标记；已完成与已取消默认折叠；展开一个定时器可看它产生的会话（`GET /v1/sessions?timer=`）。空状态是“对 Ello 说一句就行”加例子。
- **主动消息**：`GET /v1/outbox?kind=proactive`，每行带渠道与投递状态，链接到会话。`uncertain` 的行给出“确认已送达”与“重新发送”（`POST /v1/outbox/{id}/resolve`，`mark_sent`/`resend`），并提示请先在飞书中确认。

子会话的任务在这一页显示 Agent 和“Ello 在「<父会话>」里分派”，点击进子会话。

同一个视图（例如定时器）被侧栏、会话头部、定时器页同时订阅时只读一次，后来的订阅者复用已有的数据；上一次读取失败时才重读。数据在 `store/shell` 的 `activity` slice：三个分页列表、需要处理的投递（`needsAttention`）与各会话的待发送队列，只由 `Shell` 写入（`watchPanel`、`loadMorePanel`、`cancelRun`、`setTimerStatus`、`deleteTimer`、`resolveOutbox`）。`changes` 的 `run`、`timer`、`outbox` 变化触发重读，页面不轮询；失败重试、401、`reset` 与会话列表走同一套机制。变化触发的重读读回已经加载的范围：任务与主动消息从第一页读到原来的页数，原来的最后一行被新行挤过页界时再多读一页；定时器历史的已完成与已取消各有自己的游标，各自读回原来的页数，这一种原来加载到的最老一行没出现时这一种接着读，直到它出现或读完（只看合并后的最后一行会让另一种的末尾掉出去）。会话的待发送队列行按时间穿插在对话里（`features/session/model/outbox-placement.ts`），不依赖会话记录。

### 记忆（`features/memory`）

路由 `#/memory/topics|instructions|dream`、`#/memory/topic/<name>`、`#/memory/new`；侧栏入口紧跟“活动”，同样经 `nav` 插槽组合。

- **记忆**：`GET /v1/memory`，按服务返回的 `type` 分组（`user` / `feedback` / `project` / `reference` 对应“用户信息 / 偏好与纠正 / 项目进展 / 参考资料”，别的类型显示原名），显示名字、描述、更新时间；在名字和描述里按字面过滤（前端做）；`problems` 单独列出文件名与错误；空状态说明记忆的来源。
- **一条记忆**：正文按 Markdown 渲染；编辑描述、类型、正文（等宽文本框，不引入富文本）；保存带 `expected_revision`（新建为 `null`）。编辑时记着起点版本（`base`），服务里的最新版本（`latest`，随变化通知更新）与它不同而用户已经改过时，显示“这条记忆已被修改”：并排给出最新版本，用户的修改留在编辑框里，用户选“用我的覆盖”（以最新版本的 revision 再保存）或“放弃我的修改”；没改过就直接换成最新版本。保存时的 409 `B2302` 走同一个界面（服务已重读）。记忆已被删除时编辑器保留，提示重新创建或放弃。400 `B2303`、`B2304` 用直观文案说明。有未保存的修改时离开（站内跳转用 `useBlocker`，关闭页面用 `beforeunload`）要确认，所以路由必须是数据路由，测试渲染也用 `createMemoryRouter`。新建时 `memory` 是保留名，前端先拦并说明；名字、描述、正文的长度上限取自服务的校验（64、120、8000），以服务为准。删除先确认，带 `expected_revision`（204）。
- **指令**：`GET /v1/instructions`、`PUT /v1/instructions/{agents_md|ello_md}`，两个手写文件，冲突处理同上；页首说明它们是用户手写、每次执行都加载、Ello 不改，与记忆的区别。
- **整理记录**：dream 是 `created_by=system`、`name=dream` 的系统日程（从定时器列表里找）；显示它的状态与下次整理时间，暂停和恢复复用 `Shell.setTimerStatus`；最近几次整理取自 `GET /v1/sessions?timer=<id>`，每次从会话记录（最近 1000 条）里成功的 `memory_write`、`memory_delete` 调用读出写了、删了哪些（`features/connection/model/dream-records.ts`），先写后删算删、先删后写算写；已结束的会话只读一次，链接到会话。

数据在 `store/shell` 的 `memory` slice（`list`、`topics`、`instructions`、`dream`），只由 `Shell` 写入（`watchMemory`、`watchTopic`、`watchInstructions`、`watchDream`、`saveMemory`、`deleteMemory`、`saveInstruction`）。`changes` 的 `memory` 实体（`entity_id` 是记忆名或 `agents_md`/`ello_md`）触发重读，页面不轮询；没人看的页面不读。记忆功能在服务关闭时 `GET /v1/memory` 返回 409 `B2306`，页面显示原因，不重试。

### 审批（`features/approvals`）

路由 `#/approvals`，侧栏入口（`ApprovalNavEntry`）与“活动”并列，经 `Root.tsx` 的 `nav` 插槽组合，数量来自 `health.counts.approvals_pending`。页面：待审批的条目（编号、工具、要做的事、所属会话链接、提出时间，允许与拒绝）、已处理的历史（分页，状态、`decided_via`、`result`），以及一段说明规则来自 `config.toml` 的 `[permissions]`、改文件后重启 Ello（App 不编辑规则）。

- “要做的事”按工具渲染（`model/action.ts` 的 `actionView`）：`bash` 是等宽命令，带超时（没写时显示默认的 120 秒）；要求后台运行的写明“批准后会改为等它跑完”，因为服务对批准的后台命令按前台执行（见[权限门禁与审批流](permissions.md)）；`edit` 是改动前后的对比；`write` 是路径加折叠的内容；`send_message`、`delegate`、`timer`（动作 `once`、`recurring`、`list`、`cancel`，同时兼容历史 `schedule` 工具记录的 `followup`、`schedule`、`list`、`cancel`）是直观描述；未知工具是格式化的参数。以完整的 `arguments`（JSON 文本）为准，不用只有 200 字符的 `summary`；`delegate` 显示 `cwd` 与 `continue_session`（可跳转）。卡片不猜服务怎么转换参数：值是标准写法（严格按 JSON 类型：字符串、范围内的安全整数——`timeout` 是 1 到 600、`timer_id` 是正整数——和 `true`/`false`）才专门显示，显式写出的 `false` 也会显示；其它写法（`"1"`、`"true"`、`1.5`、`null`……）原样列在卡片底部的“其他参数”，并写明“这个值的写法不标准，服务可能按自己的规则理解，也可能拒绝”；超出安全整数的数写“数太大，无法精确显示”。JSON 的 `1.0` 解析后与 `1` 无法区分，按整数显示。参数里的每个键要么被专门显示，要么出现在“其他参数”。`ActionDetail.test.tsx` 对每种工具的每个键断言这条规则。
- 处理：`POST /v1/approvals/{id}`。按钮用 ref 锁防止重复发送，处理中不可再点；409 `B2013` 提示“这条审批已处理”并重读，不当错误；其它失败在卡片内说明，按钮保持可用。
- 状态：`pending`、`allowed`（已同意，等待执行）、`denied`、`executing`、`executed`、`failed`（执行失败，以错误语义展示并列出 `result` 失败原因）、`uncertain`（“执行到一半时 Ello 服务重启了，不确定做完没有，请自己检查”）。`executed` 的 `result` 原样显示，不画成功标记；非 `pending` 的各态均归入已处理历史列表。
- 数据在 `store/shell` 的 `approvals` slice（待审批与历史两个列表），只由 `Shell` 写入（`watchApprovals`、`reloadApprovals`、`loadMoreApprovalHistory`、`answerApproval`）。`changes` 的 `approval` 变化触发重读，不轮询。服务的状态过滤只支持单个值（含 `status=failed`），历史读全部后在客户端排除 `pending`。
- 对话里：结果的 `metadata.approval_id` 标出被询问的调用，显示成“待审批”卡片（`ApprovalCallCard`，可直接允许、拒绝，状态随审批变化）；被询问的调用不参与工具分组。读不到审批（请求失败）时卡片写“没读到这条审批的状态”并给“重试”，只有确认比已读历史更老时才写“已处理”。`approval.answered` 事件头（payload 带 `status`）显示成回执（`session/components/transcript/ApprovalReceipt.tsx`）：“你同意了 #3”加结果开头、“你同意了 #3，但执行失败”加原因，或“你拒绝了 #3”，可展开。

假后端（`testing/fake-approvals.ts`）实现 `/v1/approvals` 与 `/v1/approvals/{id}` 两个接口、状态机（含 `failed` 态、`/v1/approvals?status=failed` 与 409 `B2013`）、健康计数、`changes` 的 `approval` 实体、带 `approval_id` 的工具结果和带 `status` 的 `approval.answered` 事件头；开发脚本 `scripts/fake-backend.ts` 带示例数据（待审批的与各终态的）和一个假执行器。

### 父子会话（分派）

主助手用 `delegate` 把任务分派给另一个 Agent，它在自己的子会话里跑。App 只查看、只停止，不发起分派、不对子会话发消息。

- **数据**：`store/shell` 的 `delegation` slice 存子会话列表（按父会话）、Agent 目录、Claude Code 子会话的原始记录，只由 `Shell` 写入。`watchChildren(parentId)` 读 `GET /v1/sessions?parent=<id>`；`watchAgents()` 读一次 `GET /v1/agents`，失败不报错，只显示名字；`watchRaw(id)` 读 `/raw`，按 `seq` 用 `after=last_seq` 续取到 `has_more_after` 为 false，之后随这个会话的 `session` 变化续取，不重复、不漏，释放时清掉。`cancelSession(id)` 调 `POST /v1/sessions/{id}/cancel`，返回 `cancelled`。排队中被撤销的未运行子会话直接由服务返回 `last_run_status: 'cancelled'` 并产生子会话的 `session` 变更通知；`watchReceipt(childId)` 保留用于 `running_run_id` 与 `last_run_status` 皆为 null 的历史数据兜底（从父会话记录尾部最多往前翻 5 页找 `delegation.done`，找到即停）。都随 `changes` 的 `session`、`run` 变化更新，不轮询。
- **侧栏**：`SessionTree` 把子会话缩进挂在父会话下，每行是 Agent、任务摘要（子会话标题）、状态文字。有子会话在跑或当前页是其中一个时默认展开，否则折起；用户点过展开或收起后按用户的。排队中被撤销的子会话直接消费 `last_run_status === 'cancelled'` 显示“已取消”，无需翻父会话记录；仍未拿到终态时再看 `receipts` 兜底。父会话自己没在跑、但有子会话在跑时，状态点前有一个分叉小图标（`title` 与读屏是“N 个分派的任务在运行”）。
- **父会话的对话**：`delegate` 调用不显示成普通工具行，而是“分派给 <Agent>：<任务摘要>”的卡片（`model/delegation.ts` 的 `cardStatus` 决定状态：子会话在跑是运行中；否则看最后一轮被服务接下的任务，有回执用回执的状态，单轮分派且子会话已有终态时直接用子会话状态，`queued_behind` 大于 0 是排队中，都没有是等待开始），卡片整体是到子会话的链接，下面一行是 Agent 的说明。对同一个子会话的续接列在同一张卡片里。`delegate` 的结果是错误（`outcome` 不是 `success`，服务写 `Error (B2101): <原因>`：不是本会话的子会话、Agent 不可分派、续接的 Agent 不符、执行目录不存在或不在授权目录内、续接不能更改执行目录）时分派失败：第一次分派的卡片写“分派失败：<原因>”、不是链接；续接的那一轮在卡片上是“执行失败”加原因，之前各轮的结果不变，续接自己那一行也写原因、不链到子会话。排队时的人数是 `queued_behind`，即提交那一刻排在前面的数，服务之后不更新，所以写“提交时前面有 N 个任务”。Ello 调用 `delegate(action="cancel")` 优先按结果里的 `was` 字段判定结局：`running` 显示“Ello 停止了分派的任务”、`queued` 显示“Ello 撤销了还在排队的任务”、`already_ended` 显示“Ello 要停止的任务已经结束了”；历史记录缺少 `was` 时保留原有回退判定。`delegation.done` 是“<Agent> 已完成 / 执行失败 / 已停止 / 被打断”的回执，带结果开头，超过 3 行可展开，带“查看详情”。
- **被拦下的分派**（配了 `[permissions] ask_tools = ["delegate"]`）：服务不执行，`delegate` 的结果是 `outcome: success`、带 `metadata.approval_id` 的“已提交用户审批（#id）……”，这时还没有子会话。`buildSteps` 把这一轮记成 `approval: {id, state: 'waiting'}`，不是错误。审批终结时父会话收到 `approval.answered`（payload 含 `call_id` 与 `status`），正文是执行器的结果：`status: 'executed'` 时按工具结果 JSON（`child_session_id` 等）处理，卡片拿到子会话；`status: 'failed'` 时直接按执行失败记下原因（历史 `executed` 记录正文非 JSON 时保留前缀回退）；拒绝是 `denied`；`uncertain` 是执行时服务重启。执行器用原来的 call_id 分派，子会话的 `parent_call_id`、`delegation.task` 与 `delegation.done` 的 `call_id` 都是它，所以回执照常对上。记录里还没有 `approval.answered` 时，卡片看审批记录（只在有等结果的分派时 `watchApprovals`）：审批已经终结就按它的 `status` 和 `result` 显示，读不到照记录。显示：待审批、已同意还没执行完、结果不确定时，第一次分派整个用审批卡片（`ApprovalCallCard`，处理、409、读取失败都在那里）；允许并分派后是普通的分派卡片，审批回执“你同意了 #id”不再显示结果的 JSON；拒绝后卡片写“你没有批准，未分派”，不是链接，也不是失败；执行时被拒绝是“执行失败”加“批准后服务未执行：<原因>”。被拦下的续接在它自己那一行用审批卡片，卡片里那一轮写“待审批”，之前各轮不变；被拦下的停止同样用审批卡片，拒绝时写“你没有批准，Ello 未停止任务”。停止执行后的说法由 `cancelOutcome` 决定：审批 `status: 'failed'` 或结果解析不了时显示“Ello 停止失败：<原因>”，任务可能还在跑，卡片照子会话的实际状态显示；否则优先按结果里的 `was` 字段区分 `running`（已停止）、`queued`（已撤销排队）和 `already_ended`（任务已结束），避免待批期间任务已在别处取消时误判为撤销排队；历史记录缺少 `was` 时保留回退判定。记录里还没有 `approval.answered` 时按审批记录的 `status` 与 `result` 判断。
- **子会话页**：`ChildHeader` 是面包屑（父会话标题 › 子会话标题）、Agent（悬停看说明）、Harness（原生 / Claude Code）、执行边界（只在工作目录内 / 不限目录）、状态与用时，在跑时有“停止”（确认对话框，`cancelled: false` 时提示“它已经完成了，无需停止。”）。没有输入框，底部是“这是 Ello 分派的任务，要调整请对 Ello 说。”。原生子会话用同一个 Transcript，`delegation.task` 显示成“Ello 分派的任务”。`raw_format` 或 `harness` 是 Claude Code 的子会话用 `RawTranscript` 渲染原始记录（`model/claude-code.ts`）：`system/init`、assistant 的 text、thinking、tool_use，user 的 tool_result（按 `tool_use_id` 配对到调用），`result`；其余类型折成“其他记录”，可展开看原文。

### 发送与待发确认

用户发出的每条消息先成为一条“待发”（`store/shell` 的 `outgoing`，key 是 client_id），显示在对话末尾：

1. 生成 UUID 作为 `client_id`，状态 `sending`，请求 `POST /messages` 或 `POST /sessions/new-message`。
2. 202：记下 `event_id`，状态 `queued`（“已送达，等 Ello 读到”）。新会话还会写入返回的会话，并把待发挂到它上面。
3. 记录里出现 `meta.input_id === "event:<event_id>"` 的输入时，这条待发被移除，消息以记录的形式出现在原位置之后。
4. 网络失败、500、503：状态 `failed`，可以“重发”。重发用同一个 `client_id`，服务按它去重，重发多少次都只有一条。
5. 403（子会话不收消息）、400、413：状态 `rejected`（“发送被拒绝”），不提供重发，只能放弃。

任务运行中照样可以发：服务把消息并入当前任务。

### 设置里的只读页面（`features/settings`）

设置对话框的分区由 `store/ui` 的 `SETTINGS_TABS` 定（外观、连接、服务状态、Agent、模型配置、通知），当前页是 ui store 的 `settingsTab`，`openSettings(tab)` 打开并切到某一页，状态区、通知和各处的“去看看”都用它。每个只读页面末尾有一句话说明去哪里改（`WhereToChange`），页面里没有任何编辑控件，也没有 key 的输入。

- **服务状态**（`StatusSection`）：版本、已运行多久、时区、飞书（没启用、已连上、启用了但没连上加原因）、进行中的任务、待处理的事件、三个投递计数、待审批（`approvals_pending` 为 `null` 时写“服务尚未启用此能力”，不写 0）、免打扰时段。`degraded` 时列出原因，每条有“哪里不对”“你可以做什么”和一个到对应页面的按钮。
- **原因的一份来源**：`lib/health.ts` 的 `healthReasons(health)`，按 `/v1/health` 状态推出配置来源出错、飞书未连接、N 条不确定、N 条发送失败；侧栏状态区、状态页和系统通知用同一份文字。`openReason` 打开设置的某一页，或关掉对话框去“活动”的主动消息。
- **Agent**（`AgentsSection`）：主助手 `ello` 排第一并有标记；每个 Agent 写名字、说明、运行环境（原生或 Claude Code）、执行边界能碰什么（工作区或完全访问，工作区的 bash 不受限制）、额外授权、模型（Claude Code 上的 Agent 写“由 Claude Code 配置决定”；定义里写的和解析出的不同时两个都写）、工具（超过 6 个折叠）、能不能被分派、来源（用户自己写的显示文件路径）。文案在 `model/agent-text.ts`。
- **模型配置**（`ModelsSection`）：配置来源、路径、主模型、辅助模型、可用模型（名字、上下文长度、是否支持图片、推理档位）。`ok=false` 时顶部说明出错原因，并按[配置](config.md)说明 Ello 此时怎么办（照常运行，每个需要模型的任务以 `A0004` 失败，改好后下一次任务就用上）。文案在 `model/model-text.ts`。
- 读取状态由 `ReadGate` 统一：没读到是骨架，失败是一句话加“重试”。

### 系统通知（`features/notifications`）

窗口不在前台时，用系统通知提醒用户，点通知回到对应的会话或页面。`NotificationHost` 挂在 `app/routes/Root.tsx`，不画东西，连上服务后启动一个 `Notifier`（`model/notifier.ts`）。

| 种类 | 触发 | 点击去哪里 |
| --- | --- | --- |
| `proactive` | 待发送队列里新出现的、`channel=app`、`kind=proactive` 的行 | 所属会话，没有会话时去主动消息页 |
| `answer` | 新出现的 `channel=app`、`kind=reply` 的行（在 App 里问的事有了最终回答） | 所属会话 |
| `degraded` | 健康状态从 `ok` 变成 `degraded`，变的那一刻一次 | 设置的服务状态页 |
| `approval` | `counts.approvals_pending` 增加；`null`（服务没有这项能力）不通知，之后第一个数字只算起点 | 审批页 |

- **去重**：待发送队列按行号只往前走一次。第一次读到的最大行号是起点，之前的消息不通知，之后每行只会被看到一次，所以重连、重读都不重复；另有一个最多 500 条的已通知集合兜底。`dead` 的行不通知。窗口在前台时错过的不补发。
- **不发的情况**：窗口在前台（页面可见且有焦点）、总开关或这一类的开关关着、系统不允许。状态变化类的通知在发之前再查一次前台。
- **标题与正文**：标题是会话名，没有会话名是“Ello”；正文是消息的前 40 个字（空白折成一个空格）。
- **权限**：第一次要发时向系统请求；用户也可以在设置的通知页点“申请通知权限”。浏览器里系统不允许时通知页写“系统没有允许通知”和怎么在浏览器站点设置里打开（桌面版见下，读不到系统状态），回到 App 时自动重读。
- **偏好**：`store/prefs` 的 `notifications { enabled, proactive, answer, degraded, approval }`，缺省全开，存在本机，读回时逐字段校验，不改偏好的版本号。
- **出口可替换**：`lib/notify.ts` 的 `NotificationSink`（`permission`、`request`、`show`）。浏览器版用 Web Notification，点击时 `window.focus()` 再回调；桌面版经 `lib/tauri.ts` 的 `tauri-plugin-notification`。测试通过 `NotificationSinkContext` 换成假出口，`Notifier` 的服务、健康、前台判断、偏好也都注入。桌面版点通知靠插件自己的 `onAction` 事件（`tap`），每条通知发出时带一个递增 id，点击事件带回这个 id，按 id 找回那条通知登记的回调，所以点哪条跳哪条；事件里没有通知 id 时什么都不做，不用窗口焦点去猜。插件要求先有监听再发通知，所以第一次发之前先注册。点击前 App 先调 `store/ui` 的 `closeOverlays()`，收起设置、快捷键对话框和窄屏的会话抽屉（`drawer`，状态在 ui store，`AppShell` 读它），四种目标都一样，之后再跳，去的地方不会被盖住。桌面版插件的 `isPermissionGranted`、`requestPermission` 恒返回“允许”、不问系统，读不到系统里通知开关的真实状态，所以桌面版的权限是 `unknown`，通知页写“无法确认系统是否允许通知，请到系统设置里查看”并说明原因，发通知照常尝试。真机上弹出与点击都没有自动化验证。

## 连接与 Token

### 连接设置

偏好里只存地址和 Token 的来源（`SavedConnection { source: 'local' | 'manual', baseUrl }`），缺省地址 `http://127.0.0.1:8765`。Token 本身按平台存放（`features/connection/model/credentials.ts`）：

| 平台与来源 | Token 从哪来 | 存在哪 |
| --- | --- | --- |
| 桌面版，“使用这台 Mac 上的 Ello” | 每次启动由 Tauri 命令读 `$ELLO_HOME/run/api.token`（`ELLO_HOME` 未设置时是 `~/.ello`） | 不保存 |
| 桌面版，手工填写 | 用户粘贴（服务上 `ello token` 打印） | App 数据目录的 `remote-token`，权限 0600 |
| Web 版 | 用户粘贴 | `sessionStorage`，关掉标签页就没了 |

Token 从不进 `localStorage`，也不进偏好 store。

本机 Token 只发往本机服务：所有取 Token 的路径都经过 `loadToken`，`source` 为 `local` 而地址不是 `http://127.0.0.1` 或 `http://localhost`（端口任意）时抛 `LocalAddressError`，不读 Token、不发请求，回到连接页；桌面版的 `desktopCredentials.load` 自己也做同样的检查。“使用这台 Mac 上的 Ello”固定连回环地址，与地址栏里填的远端地址无关。

连接页先用 `GET /v1/health` 试一次，成功后才保存。本机 Token 读不到时，连接页说明原因并回到手工填写。

### 连接状态

`store/shell` 的 `connection.phase`：

- `connecting`：正在第一次请求；
- `live`：长轮询正常往返；
- `offline`：请求失败，正在退避重试；`reason` 区分连不上（`network`）和服务端返回 503（`unavailable`）；
- `unauthorized`：401，停止重试。

`ConnectionGate` 保证每种情况都有一个页面：没有连接是连接页；第一次连上之前，连不上和 503 各有一个带“立即重试”和“更改连接”的说明页；401 是“Token 被拒绝”页。连通过一次之后再断线，主界面保留，顶部出现横幅（`ConnectionBanner`）。

### CSP

`index.html` 与 `tauri.conf.json` 的 `connect-src` 是 `'self' ipc: http://ipc.localhost http://127.0.0.1:* http://localhost:* https:`：本机服务任意端口，远端只允许 HTTPS。

## 状态

三个 zustand store，都按 slice 组织（`slices/<name>/initial-state.ts`、`action.ts`、`selectors.ts`、`store.ts` 用 `flattenActions` 合并、`index.ts`）：

| store | slice | 内容 | 写入方 | 持久化 |
| --- | --- | --- | --- | --- |
| `store/shell` | `connection` | 连接状态、健康信息 | `Shell` | 否 |
| | `sessions` | 会话对象（按 ID 一份）与各个列表的 ID、`next_cursor` | `Shell` | 否 |
| | `transcripts` | 每个打开的会话已加载的记录（seq 连续）、分页状态 | `Shell` | 否 |
| | `outgoing` | 待发消息 | `Shell`；“放弃”由组件调用 `discardOutgoing` | 否 |
| | `drafts` | SSE 实时响应与终结基线（记录落盘后整步替换） | `Shell` | 否 |
| | `activity` | 任务、定时器、主动消息三个分页列表，需要处理的投递，各会话的待发送队列 | `Shell` | 否 |
| | `memory` | 记忆列表与 `problems`、打开的记忆、两个指令文件、最近几次整理 | `Shell` | 否 |
| | `approvals` | 待审批与已处理历史两个列表 | `Shell` | 否 |
| | `delegation` | 子会话列表、Agent 目录、Claude Code 原始记录与回执兜底 | `Shell` | 否 |
| | `models` | 配置来源与模型列表视图 | `Shell` | 否 |
| `store/prefs` | `appearance`、`layout`、`connection`、`notifications` | 主题、字号、侧栏宽度与收起、连接设置、通知开关 | 自己的 action | `localStorage` 的 `ello.prefs`，version 2 |
| `store/ui` | `drafts`、`view`、`overlays` | 每个会话的输入草稿、展开状态与滚动位置、打开的对话框与抽屉 | 自己的 action | 否 |

- `store/shell` 是服务事实的镜像：只有 `Shell` 写入读到的数据，组件只读。会话对象只存一份，几个列表都引用同一个 ID。
- 列表的 key 由查询生成（`listKey({ parent: 'root' })` 是 `parent=root`），`belongsTo` 判断一个新出现、变了的会话该不该进某个已加载的列表，`compareSessions` 是服务端的排序（`updated_at` 倒序，相同时 ID 倒序）。按日程或 Agent 的列表只需加查询条件。
- 当前会话由 hash 路由决定（`#/` 是新会话，`#/s/<id>` 是会话），不进 store。路径在 `config/paths.ts`，React 之外用 `lib/navigation.ts` 的 `navigate()`。
- `public/theme-boot.js` 在首帧前读 `ello.prefs` 设置暗色 class 与根字号，它判断的版本号与 `store/prefs/store.ts` 的 `VERSION` 一致。

## 包结构

```text
client/packages/app/
├── index.html                 CSP
├── public/theme-boot.js       首帧主题与字号
├── scripts/fake-backend.ts    开发用的假后端（node 直接运行）
├── e2e/                       Playwright 冒烟测试
├── src/
│   ├── Main.tsx
│   ├── app/                   入口、Provider、路由（Root、Index、Session）、全局快捷键
│   ├── features/
│   │   ├── connection/        Shell、连接页与状态页、横幅、侧栏底部的服务状态、Token 存取
│   │   ├── sessions/          侧栏：会话列表、分段、日程分组、会话行
│   │   ├── activity/          活动：任务、定时器、主动消息
│   │   ├── memory/            记忆：列表、一条记忆的查看与编辑、指令、整理记录
│   │   ├── approvals/         审批：页面、侧栏入口、对话里的审批卡片
│   │   ├── session/           对话视图：记录 -> 步骤、Transcript、工具行、Composer、待发
│   │   ├── notifications/     系统通知：Notifier、NotificationHost、权限的读取
│   │   └── settings/          设置对话框（外观、连接、服务状态、Agent、模型配置、通知）、快捷键对话框
│   ├── components/            跨 feature 的 UI：layouts、status、errors、inline-edit、announcer、ui（shadcn）
│   ├── lib/                   api、tauri、platform、keymap、navigation、links、clipboard、errors、theme
│   ├── store/                 shell、prefs、ui
│   ├── hooks/  utils/  config/
│   └── testing/               内存假后端、记录构造器、测试 Provider、手动时钟
└── src-tauri/                 Rust 主进程
```

- 依赖单向：`app -> features -> components / hooks / lib / store / utils / config`；feature 之间只经对方的 `index.ts`。由 ESLint 的 `import-x/no-restricted-paths` 守住。
- `features/session/model` 是纯函数：`steps.ts` 把记录折成步骤，`event-input.ts` 解析事件头，`tool-view.ts` 配对工具调用与结果，`diff.ts`、`thinking.ts`、`history.ts`、`images.ts`。
- shadcn 组件在 `src/components/ui/<name>/<Name>.tsx` 加 `index.ts`：button、context-menu、dialog、dropdown-menu、input、kbd、label、radio-group、sheet、skeleton、sonner、tabs、tooltip。新增组件用 `pnpm dlx shadcn@4.22.1 add <组件>` 生成后移入这个目录。
- 颜色 token 只在 `src/index.css`；组件中出现颜色字面量会被 `components/no-color-literals.test.ts` 拒绝。

## Tauri 命令（`src-tauri/src/token.rs`）

webview 不能传任何路径。读、写、删都不跟随符号链接：读先 `lstat` 再用打开后的 `fstat` 确认是同一个普通文件，写的目标是链接时拒绝，删只删链接本身。

| 命令 | 参数 | 行为 |
| --- | --- | --- |
| `local_token` | 无 | 读 `$ELLO_HOME/run/api.token`（`ELLO_HOME` 为空时 `~/.ello/run/api.token`），去掉首尾空白。路径是符号链接、不是普通文件、不存在、为空、超过 4 KB 或不是 UTF-8 时报错，错误只带路径 |
| `remote_token_load` | 无 | 读 App 数据目录的 `remote-token`。不存在，或是符号链接、不是普通文件、权限宽于 0600、有别的硬链接、内容无效时都返回 `null`（当作没有保存），界面回到手工填写 |
| `remote_token_save` | `token` | 在同目录用 `create_new` 独占新建名字随机的临时文件（16 字节系统随机数，随机源不可用时保存失败并把错误报给界面；创建时就是 0600），写完 fsync 再改名覆盖；目标是符号链接时拒绝，失败时删掉临时文件。token 为空、含换行或超过 4 KB 时拒绝 |
| `remote_token_clear` | 无 | 删除 `remote-token`；本来没有也算成功；是符号链接时只删链接本身 |

外链用 `tauri-plugin-opener` 交给系统浏览器。系统通知用 `tauri-plugin-notification`（Rust crate 与 JS 包同为 2.8.1），`capabilities/main.json` 只授予 `notification:allow-request-permission`、`allow-notify`、`allow-register-listener`、`allow-remove-listener` 四项（后两项给点击事件），不授予其余的通知能力。窗口：1200×800，最小 720×480，`zoomHotkeysEnabled: false`（⌘= 等由 App 改根字号）。

## 构建与运行

```bash
cd client
pnpm install
pnpm --filter @ello/app dev            # Web 版，127.0.0.1:5173
pnpm --filter @ello/app fake-backend   # 假后端，127.0.0.1:8765，token dev-token
pnpm --filter @ello/app build          # Web 版产物 dist/
pnpm --filter @ello/app tauri:dev      # 桌面版开发
make app-desktop                       # 桌面包（仓库根目录）
```

Vite dev server 只绑定 loopback，不转发请求：App 直接请求服务的地址，跨源由服务的 CORS 放行。

假后端（`scripts/fake-backend.ts`）用 `src/testing/fake-backend.ts` 的同一套实现，带一组样例会话：一个跑过工具的普通会话、失败的任务、服务重启后继续上次任务、日程、分派的父子会话、飞书当前会话，以及 55 个旧会话（列表分页）。发消息后它逐步推进一次假任务：交付、思考、`bash` 调用与输出、回答，每步间隔 `FAKE_BACKEND_STEP_MS`（缺省 1200 毫秒）。环境变量 `FAKE_BACKEND_PORT`、`FAKE_BACKEND_TOKEN` 改端口与 Token（自定义的 Token 不打印）。CORS 与服务缺省的 `[api] cors_origins` 相同（Tauri 的两个来源与 5173），`FAKE_BACKEND_CORS_ORIGINS`（逗号分隔）显式追加来源。请求体超过 25 MB 返回 413 `A0004`。

## 测试

在 `client/` 下 `pnpm typecheck && pnpm lint && pnpm test`，加 `pnpm --filter @ello/app build` 与 `src-tauri` 里的 `cargo test`，是 `make client-check`。

**Vitest**（jsdom，不碰真实网络、真实时钟）：

- `src/testing/fake-backend.ts` 是一个内存里的后端：会话、记录、事件、`changes` 的 seq 与长轮询挂起都按契约实现，`handle()` 接收 `fetch` 形状的请求。它能注入一次失败（`failNext`）、挂住某个请求（`hold`）、修剪 changes 让 cursor 过期（`pruneChanges`）。它在 `src/testing` 下，不进产物。
- `createTestShell(backend)` 把假后端接成 `fetch`，配上手动时钟（`manual-time.ts`）与可控的可见性；`renderWithProviders` 用它渲染组件。`record-builder.ts` 按记录 v3 的格式构造记录。
- `shell.test.ts` 覆盖：正常路径、空列表、seq 为 0 时的慢速轮询、列表与记录分页、断线退避与恢复、长轮询超时、cursor 过期后重读、401、503、子会话 403、同一 client_id 重发不重复、网络失败后重发、新会话的第一句、后台降频、`stop()` 取消进行中的请求。
- `ConnectionGate.test.tsx`：本机连接、本机 Token 读不到时回到手工填写、401、连不上、503、连通过之后断线只出横幅。
- `SessionView.test.tsx`：发送到交付、工具步骤与回答、重发、子会话没有输入框、向前分页、会话不存在、新会话、断线恢复、卸载时取消请求。
- `shell-delegation.test.ts`、`SessionTree.test.tsx`、`Delegation.test.tsx`、`claude-code.test.ts`：子会话列表、Agent 目录、原始记录分页与增量、停止、还没执行过的子会话从父会话找回执（找到即停、翻过分派调用即停）；排队中被撤销显示已取消（侧栏、子会话页、卡片），续接被拒绝显示失败与原因；侧栏的展开与标记；卡片、续接、排队、回执、子会话页、停止、已经结束、Claude Code 渲染（工具配对、未知类型、续取不重复）。原始记录样例 `testing/claude-code-sample.ts` 是一次真实的 Claude Code 2.1.312 运行的 stdout，只删减了 `system/init` 里与渲染无关的字段，工作目录是临时目录，不含密钥、Token 或邮箱。
- 组件测试（Transcript、Composer、Sidebar 等）、纯函数测试（步骤、事件头、分段、格式化、快捷键、偏好清洗）、token 对比度测试与 axe。

**Storybook**：`pnpm --filter @ello/app storybook`。stories 用同一个内存假后端（`.storybook/preview.tsx`）。

**Playwright 冒烟**（`make app-smoke`，不进 `make check`）：Vite dev server 缺省开在 4199（`ELLO_SMOKE_APP_PORT` 可改，假后端的 8799 用 `ELLO_SMOKE_SHELL_PORT` 改），每个测试自己启动 `scripts/fake-backend.ts`（8799，`FAKE_BACKEND_STEP_MS=300`，`FAKE_BACKEND_CORS_ORIGINS` 追加 4199）并在结束时停掉。两条用例：

1. 手工连接、看列表、打开会话、发消息、看到 `bash` 步骤和回答、确认贴底跟随，再看失败的任务与分派卡片；
2. 停掉假后端看到横幅、重启后“立即重试”恢复、再发一条，最后在暗色主题下开新会话。

另有活动、分派（侧栏子会话、排队、子会话页、停止与父会话的回执）等用例。`e2e/settings.spec.ts` 覆盖设置里的 Agent、模型配置、服务状态、通知页和系统通知：假后端的场景由 `FAKE_BACKEND_SCENARIO`（`seeded`、`normal`、`model-error`、`feishu-down`、`dead-outbox`、`degraded`）选，运行中用带 Token 的 `POST /__fake/scenario {"name": …}` 切换；页面里的 `Notification` 和 `document.hasFocus` 换成记录用的假实现来看通知。假后端每次任务结束写一行 App 渠道的 `reply`，和真服务一致。

**对真服务**（`make app-live`，需要 `ELLO_LIVE_API_KEY`）：`e2e/live/` 在临时 `ELLO_HOME` 里起 `ello serve`，用真实模型跑主路径、定时器与分派（coder 新建 note.txt、停止 `sleep 60`、并发数为 1 时撤销排队中的一件后侧栏与子会话页刷新后仍是已取消、配了 `ask_tools = ["delegate"]` 时在对话里允许被拦下的分派后变成正常卡片且刷新后能进子会话、`claude-coder` 读文件）。端口缺省 4198/18798，可用 `ELLO_LIVE_APP_PORT`、`ELLO_LIVE_SHELL_PORT` 换开。服务进程的 `HOME` 也指向同一个临时目录（`UV_CACHE_DIR` 与 Python 安装目录显式保留原位置），起来之后断言进程的 `HOME` 不是真实主目录，这样模型用 `bash` 列 `~` 也看不到真实的文件。`claude-coder` 读文件的用例先在服务这边的环境里查 `claude auth status`，没登录就跳过并写明原因，Claude Code 记录的渲染由假后端的样例覆盖。`settings.spec.ts` 对着真服务逐项比对 Agent 列表、配置来源和健康信息，弄坏再恢复临时目录里的 `models.json`（`source = "file"`，key 只写占位）看状态变成服务异常再恢复，并检查后台回答只触发一次通知。

截图写在 `e2e/.artifacts/`（不提交）。

**Rust**：`token.rs` 的路径选择、读取校验、0600 写入与覆盖、目标或临时路径是符号链接时不跟随、并发保存后是其中一次的完整内容。

## 不做

- 额外双向长连接协议：状态变更只经长轮询；实时响应只读 SSE，不作为事实来源，记录写入后整步替换。
- 新建或编辑定时器：由对话完成（“对 Ello 说一句就行”）。
- 记忆的全文搜索、版本历史、对比视图：列表只在名字和描述里按字面过滤；整理只列出写了、删了哪些。
- 不带轮询的兜底：任务、定时器、待发送队列的视图只在 `GET /v1/changes` 报告变化时重读。
- 本地缓存会话数据（IndexedDB 等）：每次启动从服务读，服务是唯一事实源。
- 在 App 里发起分派、对子会话发消息、改 Agent 定义：Agent 列表是只读的，分派由 Ello 决定，要调整对 Ello 说。
- 在 App 里改配置来源、切换模型、重启服务：设置里的服务状态、Agent、模型配置页都只读。
- 多个连接同时在线：一个 App 连一个服务，切换连接就是换一个 `Shell`。
- 在 webview 里保存明文 Token（`localStorage`）。

