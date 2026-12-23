# 全局设置 `12+1` 分区、嵌入式用量中心与多供应商额度监控规范

## 1. 业务背景与概念边界

作为同时驱动本机 Electron 桌面窗口、多端 Web/移动配对客户端以及四套底层 AI 引擎（内置 `ello-agent`、Claude Code、Codex、Antigravity `agy`）的工作台，Ello 必须清晰划分哪些偏好只影响当前设备的视觉渲染、哪些策略需要存储在服务端跨设备同步生效，并在设置内嵌的宽屏分析页与侧栏左下角实时浮层中提供基于真实运行记录的算力消耗、模型参考费用、长期活跃度以及多供应商配额监控。

在配置存储与统计口径上，遵循两项硬边界：
- **本机偏好 vs 服务端跨端配置**：纯客户端展示与交互习惯（主题、Bot 环境底色微光、语言、字号缩放、终端渲染器与排版、发送快捷键）持久化在本机 `localStorage('ello.prefs')` 并在首帧同步注入 Electron 主进程；关乎控制面运行时行为与多端一致性的配置（重启自动续跑、全局默认权限、Git 剥离 AI 署名、防休眠与长按退出、通知免打扰与单 Bot 静音、设备配对与引擎认证）统一持久化在服务端 SQLite（`app_settings(key="global")` 等表）并经 Global Delta SSE 同步。
- **零假开关原则**：界面只展示前后端已真实打通的设置项与统计维度，任何无后台消费方的控件绝不出现在现网界面。

**功能范围**：
- **当前覆盖**：`SettingsPage` 与 `SettingsNav` 左侧 `12+1`（共 13 项）分区的精确真值行为与存储分工、暗色/浅色与 Bot 环境底色微光首帧零闪白启动链路、全局快捷键注册表（含三层变焦与作用域隔离）、四引擎探活与 AGY 登录/配额熔断、内嵌全幅设置路由 `/settings/usage` 的宽屏 **`UsageSection`（`LiveUsageSection`）**（4 卡核心 KPI + 每日趋势与引擎构成 + 按模型/按日/按 Bot 多维明细 + 44 周热力图 + 并发/订阅限额）、以及常驻侧栏左下角的多供应商实时额度组件 **`LiveProviderQuota`（`ProviderQuotaTrigger` / `ProviderQuotaPopover`）**（覆盖 AGY 真实分组配额与各引擎 24h 真实计量聚合）。
- **明确边界**：无独立弹窗式用量对话框，不提供任意按键重映射编辑器（仅开放 `Enter` / `⌘Enter` 发送键切换），不对订阅制 CLI 强制施加美元扣费阻断墙。

---

## 2. 界面布局与交互主链路

### 2.1 全局设置页（`SettingsPage` + `SettingsNav`）`12+1` 分区导航与精确控制面板

![全局设置页：左侧为 272px 单轨 SettingsNav（工作台 7 项 + 服务与用量 6 项共 13 分区），右侧圆角纸面呈现通用控制面行为与权限配置](./assets/p13-settings-twelve-sections.png)

1. **全页单轨双栏架构与 `12+1` 分区划分**：
   - 通过左下角设置入口、`⌘,` 快捷键或各模块快捷入口进入 `/#/settings/:tab?`（宽屏 `>= 960px` 在左侧直接展示与主侧栏等宽的 `272px` `SettingsNav` 立于 `--floor` 底板，右侧承接圆角 `--paper` 纸面；窄屏 `< 960px` 自动收拢为顶部 `44px` 返回按钮 + 分区下拉 + 搜索条；按 `Esc` 优先清空搜索框，静息态一键返回原工作台路由）。
   - **工作台（7 分区）**：`通用（general）`、`外观与语言（appearance）`、`终端（terminal）`、`工作目录（workspaces）`、`快捷键（shortcuts）`、`联网搜索（search）`、`引擎（engines）`。
   - **服务与用量（6 分区）**：**`用量（usage）`**、`模型（models）`、`Bot（agents）`、`通知（notifications）`、`连接（connections）`、`服务状态（status）`。
   - 顶部的跨分区全文搜索框支持多词中英文检索：优先匹配具体分区与设置项，零匹配时提供清晰空态与一键清空。
2. **关键分区交互主线**：
   - **通用分区（`GeneralSection`）**：配置消息发送键（`Enter` / `⌘Enter`，运行中自动映射 Steer ↔ Queue 反转键）、全局默认权限模式（默认 `accept_edits`，作为 `会话 > Bot > 全局` 三层继承兜底）、系统通知总开关与窗口聚焦静默、Git 提交自动剥离 `Co-Authored-By` 署名、重启后自动续跑中断会话，以及桌面端专属的 **防休眠（`keep_awake`）** 与 **长按 `⌘Q` 退出（`quit_hold`）** 开关。
   - **外观与首帧零闪白（`AppearanceSection`）**：支持浅色/深色/跟随系统线框卡片切换、**`Bot 环境底色微光`** 开关（控制单 Bot 上下文下外层 `--floor` 是否透出头像 OKLCH 柔和微光）、中英双语与桌面端 `12–18px` 基准字号调节；`theme-boot.js` 与 Electron 主进程 `BrowserWindow` 初始 `backgroundColor`、`nativeTheme.themeSource` 及持久化底色微光实时联动，消除深色模式冷启动白屏闪烁。
   - **引擎管理（`EnginesSection`）与左下角多供应商实时额度（`LiveProviderQuota`）**：实时探测四套引擎可用状态；AGY 支持在设置页内联发起 Google OAuth 登录（浏览器自动回调或手动粘贴授权码）、切换账号（`change_account`）、取消登录及计费保护熔断重置。同时在 `LiveAppSidebar` 左下角常驻 **`LiveProviderQuota`**（侧栏收起 `72px` 时呈现紧凑胶囊，展开 `272px` 时呈现完整触发条），点击展开 `w-[376px]` 的 **`ProviderQuotaPopover`**：
     - 顶栏支持 **「剩余 | 已用」** 读数口径切换（健康色档位始终按真实已用占比判定，不因切换口径反转颜色）与全部刷新钮；
     - 实时承接 **Antigravity 真实周期模型池配额**（`GET /v1/harnesses/agy/quota` + 登录态/切号/重试处理）以及 **Claude / Codex / Ello 等引擎的 24h 真实计量聚合**（消费 `GET /v1/usage?window=24h`，无月度预算时不画假进度条）；
     - 底栏直通 **「完整用量 `⌘U`」**（跳转 `/settings/usage`）与 **「管理供应商」**（跳转 `/settings/engines`）。

### 2.2 内嵌宽屏用量中心（`/settings/usage`，`UsageSection`）：核心 KPI、趋势、模型明细与 44 周热力图

![设置页内嵌宽屏用量中心（/settings/usage）：展示 4 卡核心 KPI、每日趋势与引擎构成、按模型/按 Bot 分解表、44 周活跃热力图与并发订阅限额](./assets/p13-usage-finops-and-heatmap.png)

1. **全幅内嵌路由与多维筛选（无独立弹窗）**：
   - 在设置左侧栏点击 `用量`、按快捷键 **`⌘U`** 或点击左下角多供应商额度浮层底栏「完整用量」，直接进入 `/settings/usage` 全幅 `--paper` 纸面（`max-w-[960px]` 居中宽屏读宽）。
   - 顶栏集成 **Bot 筛选下拉**（纯名零 `@`）、**引擎筛选下拉**、**四档真实时间窗分段（`近 24 小时 | 7 天 | 30 天 | 90 天`）** 与手动刷新钮；下拉菜单受控接入 `useNativeBrowserOcclusion`，确保 Electron 原生浏览器视口下零遮挡。
2. **四层宽屏数据分析区**：
   - **第 1 层 · 4 卡核心 KPI 行**：并排展示 **`总 Tokens`**（附输入/输出细分）、**`参考估算费用`**（标注 `API 估算` 说明与缓存命中节省美元数）、**`会话与运行`**（会话数与运行次）与 **`缓存命中率`**（附命中/写入 Token 细分）；窄容器下自动折叠为 `2×2` 网格。
   - **第 2 层 · 每日趋势与按引擎分布（`UsageTrendCard` + `UsageProviderMixCard`）**：左侧绘制时间窗内每日走势并支持 `费用 | Tokens` 指标切换，右侧并排呈现各引擎占比与 Token 四类构成（输入 / 缓存命中 / 缓存写入 / 输出）。
   - **第 3 层 · 多维明细表（`UsageBreakdownTable`）**：左侧支持 **`按模型 | 按日`** 切页查看精确消耗与占比，右侧并排呈现 **`按 Bot`** 排行，所有数值严格来自后端真实运行聚合记录。
   - **第 4 层 · 44 周活跃热力图与并发/订阅限额（`UsageHeatmap` + `UsageLimitsCard`）**：左侧固定呈现跨越最近 **`44 周`（`308 天`）** 的自然日活跃网格（`0..4` 五档色阶、累计活跃天数 `active_days` 与当前连续活跃天数 `current_streak`）；右侧实时监控 `ConcurrencyGate` 三组并发槽位（全局活跃运行槽、单 Bot 并发上限、后台工作流运行槽）与 AGY 等外部订阅引擎的只读配额窗口与下次重置时间。

---

## 3. 状态流转与端到端调用时序

### 3.1 跨端设置乐观锁同步与中断会话重启恢复状态机

```mermaid
stateDiagram-v2
    state "全局设置乐观锁更新 (app_settings key=global)" as SettingsSM {
        [*] --> synced: GET /v1/bootstrap 加载 settings 与 revision
        synced --> patching: PATCH /v1/settings (携带 expected_revision)
        patching --> synced: 版本匹配 -> 原子更新 JSON, revision+1, 触发 Electron IPC 与 Global SSE
        patching --> conflict_reload: 版本失配返 409 -> 自动拉取最新 settings 合并重试
    }

    state "守护进程重启会话续跑 (continue_threads_after_restart)" as ResumeSM {
        [*] --> interrupted_on_boot: ello-server 启动扫描上次未完结的 running / waiting Run
        interrupted_on_boot --> auto_resumed: app_settings(global).continue_threads_after_restart == true (自动入队续跑)
        interrupted_on_boot --> manual_banner: 开关为 false (置为 interrupted，前端会话顶栏展示手动一键续跑条)
    }
```

### 3.2 四引擎用量采集、参考单价折算与 `UsageSection` / `LiveProviderQuota` 查询时序

```mermaid
sequenceDiagram
    participant Harness as 4 Engine Adapters (Native / Claude / Codex / AGY)
    participant Scheduler as RunScheduler & PricingCatalog
    participant DB as SQLite (runs & app_settings)
    participant UI as Electron UI (LiveUsageSection & LiveProviderQuota)

    Harness->>Scheduler: Run 结束上报 RunOutcome (model_id, input/output/cache_read/cache_write tokens)
    Scheduler->>Scheduler: 查内置 PricingCatalog(model_id) 计算真实 cost_usd_est 与 cache_savings_usd_est
    Scheduler->>DB: 写入 runs 表 (usage_json 含精确 model_id 与四类 Token, cost_usd_est, cache_savings_usd_est)

    UI->>Scheduler: GET /v1/usage?window=30d&bot_id=...&harness=... (以及左下角 24h 计量聚合 + /v1/harnesses/agy/quota)
    Scheduler->>DB: ReaderDB 只读聚合：时间窗 Token/Cost 总计 + by_model + by_bot + by_harness + daily_series
    Scheduler->>DB: 聚合最近 308 天 (44 周) 自然日活跃度生成 heatmap_days + active_days + current_streak
    Scheduler->>Scheduler: 读取 ConcurrencyGate 实时并发占用 + 缓存态 AGY 配额快照 (不阻塞冷探活)
    Scheduler-->>UI: 返回完整 UsageReportResponse 与 AGY 配额快照，实时渲染内嵌用量页与左下角多供应商额度浮层
```

---

## 4. 核心领域模型与字段关系

### 4.1 实体关联结构

```mermaid
erDiagram
    APP_SETTINGS {
        string key PK "统一使用 global 主键"
        json value_json "AppSettings 全局同步配置"
        int revision "乐观锁版本号"
        string updated_at
    }
    PAIRED_DEVICES {
        string id PK
        string name
        string role "ui_client | execution_node"
        string token_prefix
        string platform "macos | windows | linux | android | web"
        string host_id
        string last_seen_at
        string revoked_at
    }
    BOTS ||--o{ RUNS : "1:N 产生运行消耗"
    SESSIONS ||--o{ RUNS : "1:N 会话内轮次运行"
    RUNS {
        string id PK
        string session_id FK
        string bot_id FK
        string harness_id "native | claude | codex | agy"
        string status "queued | running | waiting_for_user | waiting_for_peer | completed | failed | cancelled | interrupted"
        json usage_json "model_id, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens"
        float cost_usd_est "按内置参考单价折算的估算美元值"
        float cache_savings_usd_est "缓存命中估算节省美元值"
        string created_at
        string ended_at
    }
```

### 4.2 全局设置 `12+1` 分区存储归属与真实消费矩阵

| # | 分区 ID 与名称 | 所属分组 | 持久化位置 | 核心配置项与真实运行时消费方 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | `general` 通用 | 工作台 | 本机 `ello.prefs` + 服务端 `app_settings("global")` | 发送键（`SessionComposer`）；`default_permission_mode`（`Run` 权限兜底）、`continue_threads_after_restart`（调度器启动恢复统一读 `"global"`）、`strip_agent_coauthors`（Git `commit`/`merge` 缺省读取）、`suppress_notifications_while_focused`、`keep_awake` & `quit_hold`（Electron 主进程电源与退出拦截） |
| 2 | `appearance` 外观与语言 | 工作台 | 本机 `ello.prefs` + Electron 主进程 | 主题（浅色/深色/系统）、**Bot 环境底色微光**、中英语言、字号（`12–18px`） → `theme-boot.js`、`nativeTheme.themeSource`、建窗初始 `backgroundColor`、`setZoomFactor` |
| 3 | `terminal` 终端 | 工作台 | 本机 `ello.prefs` | 字体、字号、行高、光标、滚动缓冲（`500–50,000`）、选中复制、渲染器（`xterm` / `ghostty-web`） |
| 4 | `workspaces` 工作目录 | 工作台 | 服务端 `projects` / `worktrees` | 添加本地仓库、异步克隆轮询、隔离 Worktree 创建与带确认弹窗的安全删除 |
| 5 | `shortcuts` 快捷键 | 工作台 | 只读快捷键数据源（`useShortcutGroups`） | 与 `⌘/` 弹窗共用数据源，按当前可见路由作用域严格隔离（三层变焦 `⌘↑`/`⌘↓`、`⌘⇧H` 所有 Bot、`⌘⇧L` 当前 Bot、`⌘B` 侧栏、`⌘K` 命令面板、`⌘\` 分屏、`⌘J` 终端、`⌘U` 设置用量页、`⌘⇧U` 总控台急跳、`⌘[`/`⌘]` 历史导航、`⌘1–9` 切 Bot、`⌃1–9` 切标签、`F6` 焦点循环） |
| 6 | `search` 联网搜索 | 工作台 | 服务端只读探测 | 只读展示宿主 `GEMINI_API_KEY` / `DEEPSEEK_API_KEY` 环境变量就绪状态 |
| 7 | `engines` 引擎 | 工作台 | 服务端 `/v1/harnesses*` | 四引擎安装与健康探活、AGY Google OAuth 登录/切换账号（`change_account`）/完成/取消与计费熔断重置 |
| 8 | `usage` **用量（+1 内嵌分析页）** | 服务与用量 | 服务端 `runs` + `ConcurrencyGate` + AGY 配额快照 | 宽屏 `UsageSection`（`max-w-[960px]`）：4 卡 KPI、每日趋势、引擎分布、按模型/按日/按 Bot 明细、44 周热力图与并发/订阅限额 |
| 9 | `models` 模型 | 服务与用量 | 服务端 `/v1/harnesses` | 展示各引擎本机真实探测到的可用模型、上下文窗口与思考强度支持矩阵（`fast` 仅在真实支持的模型上展示） |
| 10 | `agents` Bot | 服务与用量 | 服务端 `bots` + `/v1/skills` | Bots 概览直达对应 `/b/:botId` 与 `GET /v1/skills` 三级技能目录切换（支持 `?view=skills`） |
| 11 | `notifications` 通知 | 服务与用量 | 服务端 `app_settings("global")` + `bots.muted` | 通知总开关、P0/P1 级别、手动/倒计时/跨午夜定时免打扰（`dnd.enabled` + `dnd.schedule` + `allowP0Bypass`）、窗口聚焦静默与单 Bot 静音 → 跨端同步并真实接入 Electron `Notifier` 与 macOS Dock 角标 |
| 12 | `connections` 连接 | 服务与用量 | 本机 `safeStorage` + 服务端 `paired_devices` | 主机书签切换（展开时真实轻探 `/healthz` 显示在线/离线）、`ello://pair` Ed25519 扫码配对、设备重命名与即时 `4401` 吊销踢线 |
| 13 | `status` 服务状态 | 服务与用量 | 服务端 `/v1/health` + `/v1/observability/status` | 守护进程版本、运行时长、注入真实 `OnlineHosts` 后的 `desktop_host_online` 与设备 `capabilities`、OTel/Langfuse 导出健康度 |

### 4.3 核心领域不变量

1. **单一全局设置存储键不变量**：所有服务端全局偏好统一序列化在 `app_settings` 表 `key = "global"` 单行 JSON 中，并由同一个 `SettingsStore` 提供强类型读写与乐观锁校验，禁止任何模块私自查询散落的独立行 Key。
2. **暗色与 Bot 底色首帧零闪白不变量**：Electron 主进程创建 `BrowserWindow` 前先读取持久化的主题偏好同步设置 `backgroundColor` 与 `nativeTheme.themeSource`，Web 渲染层在 `<head>` 同步执行 `theme-boot.js` 恢复主题与最近活跃 Bot 的 `--bot-hue`/`--bot-chroma` 微光后再挂载首屏，确保冷启动从第 1 帧起无白光闪烁。
3. **快捷键作用域隔离不变量**：全局快捷键统一按当前活跃路由与焦点上下文分发——非会话路由（如 `/`、` /b/:botId`、总控台、工作流、连接器、设置页）下严禁触发隐藏在后台保活的会话分屏或终端关闭命令；浏览态 `⌘↑`/`⌘↓` 严格守卫输入框、终端、弹窗、全局一叠与 IME 组字态。
4. **用量与多供应商额度真实口径不变量**：`GET /v1/usage` 的所有 Token 与估算费用必须 100% 源自 `runs` 表持久化记录（包含中途取消或失败前已上报消耗的运行）；`LiveProviderQuota` 严禁在未获取数据时编造假额度，也严禁在无合法月度预算时为 24h 计量型供应商绘制假进度条。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane（供桌面端 / Web / 人类 CLI 调用）

- **全局设置与状态自省**：
  - `GET /v1/settings`、`PATCH /v1/settings`（携带 `expected_revision`，支持更新 `default_permission_mode`、`continue_threads_after_restart`、`strip_agent_coauthors`、`suppress_notifications_while_focused`、`keep_awake`、`quit_hold`、通知与免打扰配置以及并发上限 `max_global_runs` / `max_runs_per_bot` / `max_background_runs`）。
  - `GET /v1/bootstrap`、`GET /v1/health`、`GET /v1/observability/status`。
- **引擎、认证、配额与技能**：
  - `GET /v1/harnesses`、`POST /v1/harnesses/probe`
  - `POST /v1/harnesses/agy/auth/login`（支持 `intent: "sign_in" | "change_account"`）、`GET /v1/harnesses/agy/auth/status`、`POST /v1/harnesses/agy/auth/complete`、`POST /v1/harnesses/agy/auth/cancel`、`POST /v1/harnesses/agy/circuit-breaker/reset`
  - `GET /v1/harnesses/agy/quota`、`POST /v1/harnesses/agy/quota/refresh`
  - `GET /v1/skills?bot_id=<id>&project_id=<pid>`（合并全局、项目与 Bot 三级技能目录）
- **设备配对与用量统计**：
  - `GET /v1/devices`、`PATCH /v1/devices/:device_id`（重命名）、`DELETE /v1/devices/:device_id`（在线即时 `4401` 吊销）
  - `POST /v1/pairing/codes`、`DELETE /v1/pairing/codes/:pair_id`、`POST /v1/pairing/exchange`
  - `GET /v1/usage?window=24h|7d|30d|90d[&bot_id=...][&harness=...]`：返回总计指标、`by_model`、`by_bot`、`by_harness`、`daily_series`、308 天 `heatmap_days`、`active_days`、`current_streak` 与 `limits`。

### 5.2 实时同步事件与 Electron IPC

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - `settings`、`device`、`harness`、`run` 变更实时广播至所有在线客户端，同步刷新 `SettingsPage`、`LiveUsageSection` 与左下角 `LiveProviderQuota`；当 `keep_awake` 或 `quit_hold` 变更时，桌面端同步调用 `window.elloDesktop.setKeepAwake` / `setQuitHold` 生效。
  - 设备被吊销时，服务端主动以专用关闭码 **`4401`** 断开该设备名下全部 WebSocket 与 SSE 连接，客户端立即清除对应主机的 `safeStorage` 令牌并退回连接页（不影响其他已保存主机书签）。

### 5.3 `ello` / `ello-server` CLI 契约

```bash
# 1. 全链路环境与服务自检（校验 ~/.ello 数据目录、18421 端点、令牌、健康度、Internal Bridge 与 Git）
ello doctor [--json|--text]

# 2. 校验 CLI 控制面/内部桥端点安全性、本地令牌与服务连通性；或导出历史用量运行指标供外部审计
ello config check [--base-url <url>] [--internal-url <url>] [--data-dir <dir>] [--ping] [--json|--text]
ello-server --config ~/.ello/config.yaml telemetry export --format jsonl --since 2026-12-01T00:00:00Z --output ./usage-runs.jsonl

# 3. 在线或停机离线状态下查看与应急吊销已配对设备
ello devices list [--json|--text]
ello devices revoke dev_01JFD... --json
ello-server devices revoke dev_01JFD... --offline --json
```

---

## 6. 关键设计取舍

1. **用量分析内嵌进 `/settings/usage` 宽屏纸面，同时左下角保留多供应商轻量速览浮层**：高频日常工作只需要在侧栏左下角扫一眼 AGY 剩余周期配额与近 24h 消耗（`LiveProviderQuota`）；深度复盘模型费用、缓存命中与 44 周趋势时按 `⌘U` 进入宽屏 `UsageSection` 享有 `960px` 充裕排布空间，避免受限于窄模态弹窗。
2. **内置参考价目表标注“API 估算” + 限额区聚焦并发槽位而非强制美元限额**：Ello 同时混用 API Key 计费模型与 Claude / Codex / AGY 个人或团队订阅制 CLI。订阅制本身按周期窗口限流而非按单次美元扣费，因此在 `UsageSection` 按模型参考单价提供统一可比的算力估算参考，而在限额卡片如实监控并发槽位与官方配额百分比，避免用硬性美元预算墙误拦正常可用的订阅额度。
3. **跨端行为策略存服务端 `app_settings("global")`，视觉与终端手感留本机**：同一用户的 MacBook 桌面端与外接大屏或配对平板需要各自独立的字号缩放、底色微光与终端字体，但默认权限档位、免打扰状态与某 Bot 是否静音必须在所有设备间保持一致，双层切分兼顾了多端一致性与本机显示适配。
