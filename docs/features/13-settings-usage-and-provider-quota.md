# 全页 8 分区设置中心、内嵌用量分析与多供应商额度

本文档说明 Ello 全页 8 分区设置中心（`SettingsPage`）、本机偏好与控制面全局配置的双端存储切分、桌面防休眠与长按退出保护、基于 `runs` 的内嵌 Token 用量与成本热力图（`LiveUsageSection`），以及主界面左下角可扩展多供应商实时额度组件（`LiveProviderQuota`）的技术设计。关联壳层导航与视觉规范见 [应用外壳、导航与全局快捷键](./02-app-shell-navigation-and-shortcuts.md)、[视觉设计系统](../../DESIGN.md) 与 [Electron 桌面端架构](../frontend/desktop-electron.md)。

---

## 1. 设计背景与边界

随着多引擎（Native、Claude Code、Codex、Antigravity）、多主机配对、真 PTY 终端与自动化能力的汇集，配置管理与额度监控很容易走向两个极端：一是把设置拆成十几个细碎零散的标签页，甚至塞入一堆后端根本没接线的「装饰性假开关」和冗长的灰色解释废话；二是把 Token 账单做成脱离日常工作流的孤立后台报表，等开发者发现某个外部引擎配额耗尽或触发熔断时，正在跑的关键任务已经半途报错中断。

针对这些工程与体验问题，设置与用量体系确立了以下边界：

- **全页 8 个活跃分区 + 5 个兼容路由别名**：进入 `/settings/:tab?` 时彻底隐藏主工作区侧栏、顶栏与后台通知条，切换为独立全页布局（左侧 `272px` 单轨 `SettingsNav` + 跨分区实时全文搜索，右侧圆角 `--paper` 纸面）；目录精炼为**工作台 5 项**（`general`、`appearance`、`terminal`、`workspaces`、`engines`）与**服务与用量 3 项**（`notifications`、`usage`、`connections`），同时通过纯函数路由解析器无感兼容 `shortcuts`、`search`、`models`、`agents`、`status` 5 个历史/快捷子路径别名。
- **双端配置严格按物理作用域切分，零假开关**：仅影响当前屏幕与输入手感的本机界面偏好存于 `localStorage['ello.prefs']`（`VERSION = 6`，由 `public/theme-boot.js` 在首帧绘制前同步注入，彻底消除暗色闪白）；影响调度器并发、权限默认值、提示词建议与宿主电源保护的跨端策略存于服务端 SQLite `app_settings`（带 `expected_revision` 乐观锁与 `$ELLO_HOME/RULES.md` 强 ETag），每一个开关均有真实后端或 Electron 主进程行为对应。
- **零锁只读库聚合的内嵌宽幅用量面板**：`/settings/usage` 直接在设置纸面内铺开 `max-w-[960px]` 的 `LiveUsageSection`（其余 7 个分区保持 `max-w-[720px]` 舒适阅读宽度），由后端 `UsageService` 通过只读连接池 `ReaderDB` 聚合 Token 消耗、预估成本、缓存节省金额、按 Bot/引擎/模型拆解明细及 `44×7`（308 天）活跃热力图。
- **主界面左下角常驻多供应商实时额度（`LiveProviderQuota`）**：在主侧栏底部实时融合 Antigravity 分池配额桶与各已安装引擎的 24 小时真实用量，自适应 `72px` 收起态与 `272px` 展开态，支持 `remaining / used` 双读数视角一键切换。
- **明确不做的事**：不在客户端本地存储任何明文 `api.token` 或远端主机 Bearer Token；不在任何开关与下拉框下方堆砌灰色解释副行；不在数据库新建冗余的预聚合账单流水表（直接基于不可变 `runs` 记录实时聚合）。

---

## 2. 端到端业务与技术主链路

### 2.1 全页 8 分区目录映射与双端配置归属矩阵

`SettingsPage`（`features/settings/components/SettingsPage.tsx`）在宽屏（`>= 960px`）采用左 `272px` `SettingsNav` 立于 `--floor` 底板、右 `--paper` 圆角纸面的双栏结构；窄屏（`< 960px`）自动折叠为顶部 `44px` 紧凑返回按钮 + 分区下拉选择器 + 搜索栏，并在挂载期间调用 `useNativeBrowserOcclusion(true)` 自动避让后台保活的原生网页预览视口：

| 分组 | 活跃分区 ID (`ActiveSettingsTab`) | 兼容路由别名 (`resolveCanonicalSettingsTab`) | 纸面内容最大读宽 | 核心配置项与真实后端/桌面接线 |
| :--- | :--- | :--- | :-: | :--- |
| **工作台 (5)** | `general`（通用） | `shortcuts`、`search` | `720px` | 发送键模式（本机）、全局默认权限模式、剥离 AI `Co-Authored-By`、重启后恢复活跃线程、幽灵输入建议、桌面防休眠 `keep_awake`、长按 `⌘Q` 退出保护 `quit_hold`、快捷键总表与全局 `$ELLO_HOME/RULES.md` |
| | `appearance`（外观与语言） | — | `720px` | 主题（`dark` 默认 / `light` / `system`）、界面语言（`zh-CN` / `en`）、基准字号缩放（`12–18px` → `setZoomFactor`）、Bot 底色微光 `botFloor`（OKLCH `hue`/`chroma`） |
| | `terminal`（终端） | — | `720px` | 默认 Shell、字体与字号、行高、光标形态与闪烁、选区复制与右键粘贴、Option 作为 Meta 键、`xterm` WebGL 与 `ghostty-web` 渲染引擎切换 |
| | `workspaces`（工作目录） | — | `720px` | 已注册 `projects` 列表、默认分支、默认归属 Bot、GitHub 账号绑定与嵌套子仓重扫 |
| | `engines`（引擎与技能） | `models`、`agents` | `720px` | 四大执行引擎健康探测（`/v1/harnesses/probe`）、Antigravity OAuth 登录/切号与熔断器重置、可用模型目录及 5 级 `SKILL.md` 扫描诊断（`/v1/skills`） |
| **服务与用量 (3)** | `notifications`（通知） | — | `720px` | 前台聚焦时抑制通知、消息静默折叠模式（`noise_reduction_mode`）、全局免打扰（DND）与系统通知权限状态 |
| | `usage`（用量） | — | **`960px`** | 内嵌 `LiveUsageSection`：时间窗筛选、总成本与缓存节省额、按 Bot / 引擎 / 模型拆解表、每日趋势图、`44×7` 活跃热力图与并发/配额水位条 |
| | `connections`（连接） | `status` | `720px` | 当前主机 `/v1/health`（SQLite WAL、活跃运行数、连接器状态）、OTel/Langfuse 导出健康计数（`/v1/observability/status`）、多主机书签切换与已配对设备吊销（`/v1/devices`） |

### 2.2 双端配置同步、桌面系统桥接与多供应商额度拉取时序

```mermaid
sequenceDiagram
    participant Boot as "theme-boot.js / Renderer"
    participant Main as "Electron Main (IPC & OS)"
    participant Server as "ello-server (/v1/*)"
    participant DB as "SQLite (WriterDB & ReaderDB)"

    Note over Boot,Main: 阶段 1：应用冷启动首帧零闪白恢复
    Boot->>Boot: 首帧绘制前同步解析 localStorage["ello.prefs"] (v6) 注入 .dark / lang / --bot-hue
    Boot->>Main: IPC setZoomFactor(fontSize / 14) + setThemeSource + setLocale

    Note over Boot,DB: 阶段 2：修改服务端全局设置并联动桌面系统保护
    Boot->>Server: PATCH /v1/settings (expected_revision=4, keep_awake=true, quit_hold=true)
    Server->>DB: WriteTx CAS 更新 app_settings (revision=5) + 写 change_events
    Server-->>Boot: 200 OK + Global SSE entity.changed (entity="settings")
    Boot->>Main: IPC setKeepAwake(true) -> 启动 Electron powerSaveBlocker("prevent-app-suspension")
    Boot->>Main: IPC setQuitHold(true) -> 拦截短按 Cmd+Q 并推送 quit-hold-prompt 提示条

    Note over Boot,DB: 阶段 3：左下角 LiveProviderQuota 与 /settings/usage 无锁聚合
    par 多供应商额度聚合
        Boot->>Server: GET /v1/harnesses + GET /v1/harnesses/agy/quota + GET /v1/harnesses/agy/auth/status
        Boot->>Server: GET /v1/usage?window=24h
    end
    Server->>DB: ReaderDB (query_only=1, 4 并发读连接) 扫描 idx_runs_usage_agg 实时汇总
    Server-->>Boot: 返回各模型池剩余比例、重置倒计时、24h Token/USD 明细与 308 天热力图
```

---

## 3. 核心状态机与并发控制

### 3.1 供应商额度卡片状态与全局配置乐观锁状态机

`LiveProviderQuota` 需要将不同鉴权方式（本地 CLI 登录、API Key、Google OAuth 订阅池）的引擎统一映射为清晰的健康与异常交互态，配合 `app_settings` 与 `RULES.md` 的乐观锁控制：

```mermaid
stateDiagram-v2
    state "单供应商额度与健康态势 (LiveProviderQuota)" as QuotaSM {
        [*] --> Probing : 初次挂载拉取 /v1/harnesses 与配额端点
        Probing --> Healthy : 已安装且鉴权正常 (展示剩余额度桶或 24h Token/成本)
        Probing --> AuthRequired : authenticated == false (展示去登录动作 -> /v1/harnesses/agy/auth/login)
        Probing --> CircuitTripped : circuit_breaker.state == "open" (展示原因与一键重置探测入口)
        Probing --> StaleDegraded : 上游刷新超时但命中本地缓存 (标记 stale=true + 重试按钮)
        Healthy --> Refreshing : 点击刷新 (/v1/harnesses/agy/quota/refresh + /v1/usage)
        Refreshing --> Healthy : 更新最新配额桶与重置时间
        AuthRequired --> Healthy : OAuth 授权完成 (/v1/harnesses/agy/auth/complete)
        CircuitTripped --> Probing : POST /v1/harnesses/agy/circuit-breaker/reset
    }

    state "全局设置乐观锁更新 (app_settings)" as SettingsSM {
        [*] --> Synced : GET /v1/bootstrap 或 GET /v1/settings (持有 revision=N)
        Synced --> Patching : PATCH /v1/settings (提交 expected_revision=N)
        Patching --> Synced : CAS 匹配成功 -> revision=N+1 并广播 SSE
        Patching --> Conflict409 : 另一客户端已抢先修改 -> 返 409 common.revision_conflict 重拉对齐
    }
```

### 3.2 并发安全、零锁读分流与桌面电源/退出守卫

1. **`ReaderDB` 读写物理分离（重度报表绝不阻塞核心写事务）**：
   `GET /v1/usage` 需要扫描最多 308 天窗口内的历史 `runs` 记录做多维聚合。`UsageService` 显式绑定 `ReaderDB`（`MaxOpenConns = 4`、`query_only = 1`），利用复合索引 `idx_runs_usage_agg (created_at DESC, harness_id, bot_id)` 在 SQLite WAL 快照上无锁并发读取，即使人类在 `/settings/usage` 连续切换时间窗口，也绝不会阻塞后台正在高频落库的会话 `WriterDB` 单写通道。
2. **双乐观锁防多端配置互相覆盖**：
   - `PATCH /v1/settings` 强制校验整数 `expected_revision`；并发打开的桌面端与移动 Web 端同时修改并发上限或默认权限模式时，后提交的一方收到 `409 common.revision_conflict`（`retryable: true`）后自动重拉最新快照，不会静默冲掉另一端的修改。
   - 宿主机全局规则文件 `$ELLO_HOME/RULES.md`（通过 `/v1/settings/global-rules` 读写）采用内容 SHA-256 强 `expected_etag` 校验，并通过 `safefs` 原子写替换落盘。
3. **桌面防休眠（`setKeepAwake`）与防误触长按退出（`setQuitHold`）联动**：
   - 当 `keep_awake = true` 时，Electron 主进程调用 `powerSaveBlocker.start('prevent-app-suspension')` 阻止笔记本在长任务执行期间休眠断网，关闭开关或退出应用时对称释放句柄，杜绝系统电源锁泄漏。
   - 当 `quit_hold = true` 时，主进程拦截单次短按 `⌘Q`（或窗口退出快捷键），向渲染层发送 `DesktopEventMap['quit-hold-prompt']` 弹出轻提示，仅在规定时间窗内持续按住或二次确认才真正触发 `app.quit()`，防止多 Bot 正在后台跑长任务时手滑误关客户端。

---

## 4. 数据库结构与存储不变量

### 4.1 全局设置与用量数据源 ER 图（对齐 `00001_init.sql`）

```mermaid
erDiagram
    bots ||--o{ runs : "bot_id RESTRICT"
    sessions ||--o{ runs : "session_id CASCADE"

    app_settings {
        TEXT key PK "global 或 connector_secret:*"
        TEXT value_json "序列化配置或加密密文信封"
        INTEGER revision "单调递增乐观锁 >= 1"
        TEXT updated_at
    }

    runs {
        TEXT id PK "run_*"
        TEXT session_id FK
        TEXT bot_id FK
        TEXT harness_id "native | claude | codex | agy"
        TEXT status "queued|running|...|completed|failed"
        TEXT usage_json "input/output/cache_read/cache_write/model"
        REAL cost_usd_est "预估美元花费 (保留 6 位小数)"
        REAL cache_savings_usd_est "Prompt Cache 节省美元估算"
        TEXT created_at "idx_runs_usage_agg 首列"
        TEXT ended_at
    }
```

### 4.2 本机与服务端存储边界不变量

1. **`app_settings` 公开键与内部密文键严格隔离**：`app_settings` 表通过主键命名空间区分存储两类记录——全局应用配置键仅通过 `AppSettingsView` 强类型白名单字段对外暴露，而以 `connector_secret:` 为前缀的 `AES-256-GCM` 密文信封仅由 `connector/core` 内部读取，**绝不在 `GET /v1/settings`、`GET /v1/bootstrap` 或 `change_events` 中透出**。

`AppSettingsView`（`GET / PATCH /v1/settings`）全部 13 项真实生效配置字段与消费方对照如下：

| 字段名 | 类型 | 真实后端 / 桌面端消费模块 |
| :--- | :--- | :--- |
| `max_global_runs` / `max_runs_per_bot` / `max_background_runs` | `int32` | `session/scheduler.ConcurrencyGate` 动态更新全局、单 Bot 与后台自动化并发槽上限 |
| `default_permission_mode` | `string` | `permission.Engine` 当 Bot 与会话均为 `inherit` 时的全局兜底权限等级（`ask \| accept_edits \| smart_auto \| full_access`） |
| `default_delivery_mode` | `string` | 会话运行期间新消息默认入队策略（`auto \| steer \| queue`） |
| `continue_threads_after_restart` | `bool` | `ello-server` 启动恢复时是否自动续跑上次停机中断的会话运行 |
| `ghost_suggestions_enabled` | `bool` | 回合结束后是否调用 `utilityllm` 生成下一轮输入框候选建议（`suggestion.generated`） |
| `strip_agent_coauthors` | `bool` | `workspace/git` 提交与合并时默认剥离 AI 自动附加的 `Co-Authored-By` 署名行 |
| `fallback_model` | `string?` | 主模型不可用或限流时的全局后备模型标识 |
| `suppress_notifications_while_focused` / `noise_reduction_mode` | `bool` / `string` | 桌面通知派发器在前台聚焦与高频后台消息下的静默抑制策略 |
| `keep_awake` / `quit_hold` | `bool` | Electron 主进程 `powerSaveBlocker` 防系统休眠锁与 `⌘Q` 长按防误退拦截器 |
2. **本机 `localStorage` 与系统钥匙串凭据零混存**：
   - `localStorage['ello.prefs']`（`VERSION = 6`，升级结构时必须同步维护 `public/theme-boot.js` 首帧解析器）仅保存主题、语言、缩放、终端外观与非敏感主机地址书签 `hostProfiles`：

| `ello.prefs` (v6) 域 | 核心持久化键 | 首帧 `theme-boot.js` / 运行时消费行为 |
| :--- | :--- | :--- |
| 主题与底板微光 | `theme` (`dark\|light\|system`)、`botFloor` (`{enabled, hue, chroma}`) | 首帧同步写入 `<html class="dark">`、`colorScheme`、`[data-bot-floor]` 与 `--bot-hue`/`--bot-chroma`，桌面端同步 `setThemeSource` |
| 语言与字号缩放 | `locale` (`zh-CN\|en`)、`fontSize` (`12..18`) | 首帧写入 `document.documentElement.lang`，桌面端调 `window.elloDesktop.setZoomFactor(fontSize / 14)`，Web 端回退 `root.style.fontSize` |
| 交互、侧栏与免打扰 | `sendKeyMode` (`enter\|cmd-enter`)、侧栏宽度/折叠/排序、本机免打扰开关 | `SessionComposer` 按键绑定与 `LiveAppSidebar` 几何状态即时恢复 |
| 终端与多主机书签 | `terminal`（字体/光标/回滚行数/`xterm` vs `ghostty`）、`hostProfiles`（不含 Token） | `pty-pool.ts` 终端渲染初始化；配对主机非敏感地址列表展示 |

   - `localStorage['ello.provider-quota.display-mode']` 仅保存左下角额度组件读数视角（`'remaining' | 'used'`）；
   - 本机 `api.token` 仅存在于 `$ELLO_HOME/api.token`（`0600` / Windows 用户 SID DACL），远端主机 Token 经系统钥匙串 `safeStorage` 加密后存于 `<userData>/profile-tokens/<profileId>.enc`，渲染层 `localStorage` 与内存 Store 中严禁出现任何明文 Bearer Token。
3. **用量指标零脱敏误伤与 6 位小数确定性舍入**：`pkg/logger` 与 `pkg/eventbus` 的 `SecretRedactor` 在擦除 `*_token` 后缀敏感字段时，显式豁免 `input_tokens`、`output_tokens`、`cache_read_tokens`、`cache_write_tokens`、`total_tokens` 与 `max_tokens`；`UsageService` 对所有美元金额统一按 `1e-6`（6 位小数）确定性舍入，对百分比按 `1e-2` 舍入，消除跨平台浮点尾数抖动。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 `/v1/` HTTP 路由契约

| 路由端点 | 允许角色 | 所需 Scope | 说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/settings`<br>`PATCH /v1/settings` | `local_admin`, `ui_client` | `api:read` / `api:write` | 读取或在 `expected_revision` 保护下部分更新全局控制面设置（并发槽上限、默认权限、防休眠等 13 项配置） |
| `GET /v1/settings/global-rules`<br>`PUT /v1/settings/global-rules` | `local_admin`, `ui_client` | `api:read` / `api:write` | 读取或通过强 `expected_etag` 原子更新宿主机级全局指令文件 `$ELLO_HOME/RULES.md` |
| `GET /v1/usage` | `local_admin`, `ui_client` | `api:read` | 支持 `?window=24h\|7d\|30d\|90d`、`?bot_id=`、`?harness=` 过滤，返回 Token 明细、成本、缓存节省、按 Bot/引擎/模型聚合、日序列、`44×7` 热力图、连续活跃天数 `current_streak` 与并发/配额水位 `limits` |
| `GET /v1/harnesses`<br>`POST /v1/harnesses/probe` | `local_admin`, `ui_client` | `api:read` / `api:write` | 查询或强制探测四大执行引擎安装状态、CLI 版本、可用模型能力包与熔断器快照 |
| `GET /v1/harnesses/agy/quota`<br>`POST /v1/harnesses/agy/quota/refresh` | `local_admin`, `ui_client` | `api:read` / `api:write` | 读取缓存或触发受保护的 Antigravity 模型池实时配额桶刷新（返回 `buckets[]`、`used_percent`、`remaining_fraction`、`resets_at` 与 `most_constrained_percent`） |
| `GET /v1/harnesses/agy/auth/status`<br>`POST /v1/harnesses/agy/auth/{login,complete,cancel}`<br>`POST /v1/harnesses/agy/circuit-breaker/reset` | `local_admin`, `ui_client` | `api:read` / `api:write` | 管理 Antigravity OAuth 登录/切号授权流与 ToS/健康熔断器手动复位 |
| `GET /v1/skills`<br>`GET /v1/observability/status` | `local_admin`, `ui_client` | `api:read` | 扫描 5 级技能目录并返回非致命格式问题 `problems[]`；查询 OTel/Langfuse Span 导出健康计数器 |

### 5.2 左下角 `LiveProviderQuota`、桌面 IPC 与 CLI 诊断契约

- **左下角可扩展多供应商额度（`components/provider-quota/`）形态契约**：
  - **多源融合**：`useLiveProviderQuota` 并行订阅 `GET /v1/harnesses`（已安装引擎列表与熔断状态）、`GET /v1/harnesses/agy/quota` + `/auth/status`（Antigravity 分池配额桶 `remaining_fraction` / `used_percent` / `resets_at`）以及 `GET /v1/usage?window=24h`（Claude / Codex / Native 等引擎过去 24 小时真实 Token 与预估成本），自动将当前活跃会话所属供应商置顶。
  - **双态自适应与浮层避让**：侧栏收起（`72px`）时渲染紧凑微瓦片并向右上方弹出 `ProviderQuotaPopover`，侧栏展开（`272px`）时渲染单行摘要条并向正上方弹出；Popover 打开期间自动锁定悬停侧栏不收回，并对称触发 `useNativeBrowserOcclusion` 避让右侧原生网页预览视口。
- **关联 Electron IPC 通道（`@ello/desktop-contract`）**：

| IPC 通道 | 类型 | 触发时机与宿主效果 |
| :--- | :--- | :--- |
| `setKeepAwake` | Invoke | 同步 `app_settings.keep_awake` 至 Electron `powerSaveBlocker`（防止长任务期间系统休眠） |
| `setQuitHold` / `quit-hold-prompt` | Invoke / Event | 启用短按 `⌘Q` 拦截保护，触发短按时向渲染层推送长按确认提示事件 |
| `setThemeSource` / `setLocale` / `setZoomFactor` | Invoke | 同步原生窗口亮暗外观、`window-locale.json` 与 `WebContentsView` DIP 缩放倍率 |
| `remoteTokenSave` / `remoteTokenClear` | Invoke | 经系统钥匙串 `safeStorage` 加密写入或吊销清除远端配对主机凭据（零明文回读通道） |
- **关联快捷键与导航**：`⌘,`（桌面端打开 `/settings/general`）、`⌘U`（直达 `/settings/usage`）、`⌘/`（直达快捷键总表）、`Escape`（设置页内无打开弹层时一键退回进入设置前的工作区路由 `previousWorkspaceRoute`）。
- **CLI 状态、日志与 Schema 查询**：
  - `ello doctor [--ping]`：离线诊断 `$ELLO_HOME`、服务发现文件 `run/server.json`、令牌权限与日志健康度，传 `--ping` 校验控制面连通性；
  - `ello logs [--errors] [--since 15m] [--run <id>]`：宿主机管理员离线检视本地 JSONL 结构化日志；
  - `ello api GET /v1/usage -q window=7d --jq '.by_model'` / `ello api GET /v1/settings`：通过通用类型安全 CLI 网关直接查询与自动化脚本集成。

---

## 6. 关键工程取舍

1. **收敛为 8 个高内聚活跃分区 + 5 个无感兼容别名 vs 拆分为十余个碎片化一级设置页**
   - **取舍**：将快捷键与通用合并进 `general`、将模型目录与引擎技能合并进 `engines`、将服务健康诊断合并进 `connections`，使左侧导航稳定保持在 8 个一眼扫完的分区，同时在路由层把 5 个细分子路径透明映射到对应宿主分区，并配齐跨分区关键词实时过滤。
   - **收益与代价**：单个分区纵向内容略长（由分区内分组标题与顶部实时搜索化解），但彻底消除了用户在十几个近义菜单项之间来回猜位置的选择负担，且旧书签与快捷跳转零失效。
2. **本机 `localStorage`（`theme-boot.js` 首帧同步）+ 服务端 `app_settings` 双轨分治 vs 全部设置一刀切存服务端数据库**
   - **取舍**：字号缩放、亮暗主题、界面语言、侧栏宽度与终端字体严格留在本机 `localStorage`，仅把调度并发度、默认权限和宿主行为策略放进服务端 `app_settings`。
   - **收益与代价**：用户在手机 Web 端和 4K 桌面显示器连接同一台 `ello-server` 时，两边主题和字号不会自动同步（实际上小屏与大屏本来就需要各自独立的字号和布局），却换来了桌面窗口冷启动第一帧 `0ms` 网络等待的纯粹暗色渲染（绝无白屏闪烁），即使尚未连上远端服务器也能正常调整界面语言与外观。
3. **左下角自适应可扩展 `LiveProviderQuota` vs 仅在设置深处藏一张静态账单页**
   - **取舍**：在主侧栏左下角黄金位置常驻挂载 `LiveProviderQuota`（收起态 `72px` 紧凑微瓦片向右上弹出，展开态 `272px` 摘要行向正上弹出），将拥有硬配额桶的订阅引擎（AGY）与按量计费/CLI 引擎（24h Token 与成本）统一在同一浮层中展示，并自动置顶当前会话正在使用的供应商。
   - **收益与代价**：主界面常驻多了一组低频后台轻量查询，但让工程师在发起大规模并发委派前一眼就能看清当前主力引擎还剩多少配额、离重置还有多久，点击浮层底栏即可一键直达 `/settings/usage` 或 `/settings/engines` 切号。
4. **基于 `runs` 只读索引实时聚合 vs 维护多张日/月预聚合统计表**
   - **取舍**：不建额外的每日/每模型冗余统计汇总表，直接由 `ReaderDB` 走 `idx_runs_usage_agg` 对单机数万条 `runs` 记录做内存流式聚合。
   - **收益与代价**：查询耗时随一年内 `runs` 行数线性增长（在单机几万至十几万次运行规模下仅需数毫秒），但彻底省去了每次 Run 结束、取消或删除 Bot 时同步回写多张账单汇总表的写锁争用与对账不一致 Bug。
