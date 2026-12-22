# 全局设置 12 分区与用量统计中心规范

## 1. 业务背景与概念边界

作为同时驱动本机 Electron 桌面窗口、多端 Web/移动配对客户端以及四套底层 AI 引擎（内置 `ello-agent`、Claude Code、Codex、Antigravity `agy`）的工作台，Ello 必须清晰划分哪些偏好只影响当前设备的视觉渲染、哪些策略需要存储在服务端跨设备同步生效，并提供基于真实运行记录的算力消耗、模型费用估算、长期活跃度与并发/配额监控。

在配置存储与统计口径上，遵循两项硬边界：
- **本机偏好 vs 服务端跨端配置**：纯客户端展示与交互习惯（主题、语言、字号缩放、终端渲染器与排版、发送快捷键）持久化在本机 `localStorage('ello.prefs')` 并在首帧同步注入 Electron 主进程；关乎控制面运行时行为与多端一致性的配置（重启自动续跑、全局默认权限、Git 剥离 AI 署名、防休眠与长按退出、通知免打扰与单 Bot 静音、设备配对与引擎认证）统一持久化在服务端 SQLite（`app_settings(key="global")` 等表）并经 Global Delta SSE 同步。
- **零假开关原则**：界面只展示前后端已真实打通的设置项；对尚未接入后台调度器或底层不支持的装饰性控件（如每晚自动整理、定时巡检、`proactive` 通知、终端自定义 Shell 启动参数、`ultracode` 等）一律从现网界面移除或隐藏，绝不留点击无实际效果的假开关。

**功能范围**：
- **本次覆盖**：`SettingsPage` 左侧 12 个分区的精确真值行为与存储分工、暗色/浅色首帧零闪白启动链路、对齐 Orca 的全局快捷键注册表与作用域隔离、四引擎探活与 AGY 登录/配额熔断、`UsageDialog` 真实 Token 聚合 + `by_model` 内置参考单价估算费用 + 44 周（308 天）活跃热力图、以及实时并发槽位与 AGY 外部配额监控（`Limits` 页）。
- **明确不做**：任何无运行时消费方的装饰性开关、任意按键自定义重映射编辑器（当前仅开放 `Enter` / `⌘Enter` 发送键切换）、以及面向订阅制 CLI 用户的强制 USD 扣费阻断墙。

---

## 2. 界面布局与交互主链路

### 2.1 全局设置页（`SettingsPage`）12 分区导航与精确控制面板

![全局设置页：左侧为 WORKSPACE 与 SERVICES 共 12 个分区导航，右侧为通用控制面行为与权限配置](./assets/p13-settings-twelve-sections.png)

1. **全页双栏架构与 12 分区划分**：
   - 通过左下角账号菜单、`⌘,` 快捷键或各模块快捷入口进入 `/#/settings/:tab?`（支持顶部搜索框按关键词秒筛任意设置项，按 `Esc` 或「返回应用」一键回到原工作台位置）。
   - **WORKSPACE（7 分区）**：`通用（general）`、`外观与语言（appearance）`、`终端（terminal）`、`工作目录（workspaces）`、`快捷键（shortcuts）`、`联网搜索（search）`、`引擎管理（engines）`。
   - **SERVICES（5 分区）**：`模型配置（models）`、`Bots 与技能（agents）`、`通知（notifications）`、`连接（connections）`、`服务状态（status）`。
2. **关键分区交互主线**：
   - **通用分区**：配置消息发送键、默认外部打开编辑器、全局默认权限模式（默认 `accept_edits`，作为 `会话 > Bot > 全局` 三层继承兜底）、系统通知与窗口聚焦静默、Git 提交自动剥离 `Co-Authored-By` 署名、重启后自动续跑中断会话，以及桌面端专属的 **防系统休眠（`keep_awake`）** 与 **长按 `⌘Q` 退出（`quit_hold`）** 开关。
   - **外观与首帧零闪白**：切换浅色/深色/跟随系统、中英双语、`12–18px` 基准字号与紧凑/标准密度时，`theme-boot.js` 与 Electron 主进程 `BrowserWindow` 初始 `backgroundColor` 及 `nativeTheme.themeSource` 实时联动，消除深色模式冷启动白屏闪烁。
   - **引擎管理与左下角 AGY 额度浮层**：实时探测四套引擎可用状态；AGY 支持在设置页内联发起 Google OAuth 登录（支持浏览器自动回调或手动粘贴授权码）、登出及计费保护熔断重置，同时在窗口底部状态栏常驻 `AgyQuotaChip`（点击展开已用/剩余百分比切换与重置时间）。

### 2.2 用量统计中心（`UsageDialog`）：模型估算费用、Token 分布与 44 周热力图

![用量统计中心：展示按引擎/模型参考估算费用、每日趋势图、44 周活跃热力图与缓存节省明细](./assets/p13-usage-finops-and-heatmap.png)

1. **多维筛选与三视角切换（`费用 | Tokens | 限额`）**：
   - 点击底部状态栏用量芯片或按 `⌘U` 呼出 `UsageDialog`：顶栏支持按 **Bot**（全部或单个 Bot）、**引擎**（全部或单引擎）与 **时间窗**（`近 24 小时 | 7 天 | 30 天 | 90 天`）组合过滤。
2. **真实模型聚合与参考单价估算**：
   - **费用与 Tokens 视角**：汇总当前时间窗真实完成的会话与运行次数、总输入/缓存读取/缓存写入/输出 Token 数、按日趋势折线/柱状图，以及**按模型（`by_model`）与按引擎/Bot（`by_harness` / `by_bot`）的真实分类排行**（所有金额由后端依据模型真实 Token 明细与内置参考价目表计算，并明确标注 **`API 估算`** 提示图标，缓存命中节省金额单独高亮展示）。
   - **44 周活跃热力图**：固定展示跨越最近 `44 周`（`308 天`）的自然日活跃网格（`0..4` 五档色阶），同步计算累计活跃天数（`active_days`）与当前连续活跃天数（`current_streak`）。
   - **限额视角（并发槽位与外部配额监控）**：实时展示 `ConcurrencyGate` 三组并发槽位水位（全局活跃运行槽、单 Bot 并发上限、后台工作流运行槽）以及 AGY 等外部订阅引擎的只读配额窗口与下次重置时间。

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

### 3.2 四引擎用量采集、参考单价折算与 `UsageDialog` 查询时序

```mermaid
sequenceDiagram
    participant Harness as 4 Engine Adapters (Native / Claude / Codex / AGY)
    participant Scheduler as RunScheduler & PricingCatalog
    participant DB as SQLite (runs & app_settings)
    participant UI as Electron UI (SettingsPage & UsageDialog)

    Harness->>Scheduler: Run 结束上报 RunOutcome (model_id, input/output/cache_read/cache_write tokens)
    Scheduler->>Scheduler: 查内置 PricingCatalog(model_id) 计算真实 cost_usd_est 与 cache_savings_usd_est
    Scheduler->>DB: 写入 runs 表 (usage_json 含精确 model_id 与四类 Token, cost_usd_est, cache_savings_usd_est)

    UI->>Scheduler: GET /v1/usage?window=30d&bot_id=...&harness=...
    Scheduler->>DB: ReaderDB 只读聚合：时间窗 Token/Cost 总计 + by_model + by_bot + by_harness + daily_series
    Scheduler->>DB: 聚合最近 308 天 (44 周) 自然日活跃度生成 heatmap_days + active_days + current_streak
    Scheduler->>Scheduler: 读取 ConcurrencyGate 实时并发占用 + 缓存态 AGY 配额快照 (不阻塞冷探活)
    Scheduler-->>UI: 返回完整 UsageReportResponse，前端直接按真实字段渲染图表与明细表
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

### 4.2 全局设置 12 分区存储归属与真实消费矩阵

| # | 分区 ID 与名称 | 持久化位置 | 核心配置项与真实运行时消费方 | 已清理/隐藏的无效项 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | `general` 通用 | 本机 `ello.prefs` + 服务端 `app_settings("global")` | 发送键（`SessionComposer`）、默认打开方式（`openIn`）；`default_permission_mode`（`Run` 权限兜底）、`continue_threads_after_restart`（调度器启动恢复统一读 `"global"`）、`strip_agent_coauthors`（Git `commit`/`merge` 缺省读取）、`keep_awake` & `quit_hold`（Electron 主进程电源与退出拦截） | — |
| 2 | `appearance` 外观与语言 | 本机 `ello.prefs` + Electron 主进程 | 主题、语言、字号（`12–18px`）、界面密度 → `theme-boot.js`、`nativeTheme.themeSource`、建窗初始 `backgroundColor`、`setZoomFactor` | — |
| 3 | `terminal` 终端 | 本机 `ello.prefs` | 字体、字号、行高、光标、滚动缓冲（`500–50,000`）、选中复制、渲染器（`xterm` / `ghostty-web`，明确标注 `ghostty` 不适用项） | 隐藏未接后端的自定义 Shell 路径与启动参数 4 项控件 |
| 4 | `workspaces` 工作目录 | 服务端 `projects` / `worktrees` | 添加本地仓库、异步克隆轮询、隔离 Worktree 创建与带确认弹窗的安全删除 | 移除无消费方的本地 `defaultWorkspaceId` |
| 5 | `shortcuts` 快捷键 | 只读快捷键数据源（`useShortcutGroups`） | 与 `⌘/` 弹窗共用数据源，按当前可见路由作用域严格隔离（`⌘L` 右侧栏、`⌘⇧M` 右侧栏最大化、`⌘\` 双栏分屏、`⌘T` 新建子会话、`⌘J` 终端对称开关、`⌘W` 关标签、`⌘1–9` 切 Bot、`⌃1–9` / `Alt+1–9` 切标签、`⌘[` / `⌘]` / `Alt+←` / `Alt+→` 历史导航，详见 `02` 规范） | — |
| 6 | `search` 联网搜索 | 服务端只读探测 | 诚实只读展示宿主 `GEMINI_API_KEY` / `DEEPSEEK_API_KEY` 环境变量就绪状态 | 无假输入框或假测试按钮 |
| 7 | `engines` 引擎管理 | 服务端 `/v1/harnesses*` | 四引擎安装与健康探活、AGY Google OAuth 登录/取消/登出与计费熔断重置 | — |
| 8 | `models` 模型配置 | 服务端 `/v1/harnesses` | 展示各引擎本机真实探测到的可用模型与思考强度支持矩阵（`fast` 仅在真实支持的模型上展示） | 移除空壳 `ultracode` 与不生效的全局 `fallback_model` |
| 9 | `agents` Bots 与技能 | 服务端 `bots` + `/v1/skills` | Bot 启停（单一 `paused` 态）与新建；`GET /v1/skills` 统一按 `bot_id`/`project_id` 解析三级技能并真实执行 `bot.allowed_skills` 过滤 | 隐藏 Bot 内未接定时器的每晚整理与定时巡检开关 |
| 10 | `notifications` 通知 | 服务端 `app_settings("global")` + `bots.muted` | 通知总开关、P0/P1 级别、手动/倒计时/跨午夜定时免打扰（`dnd.enabled` + `dnd.schedule` + `allowP0Bypass`）、窗口聚焦静默与单 Bot 静音 → 跨端同步并真实接入 Electron `Notifier` 与 macOS Dock 角标 | 删除 `bots.notify_prefs_json` 死列；移除无后台调度的 `proactive` 开关 |
| 11 | `connections` 连接 | 本机 `safeStorage` + 服务端 `paired_devices` | 主机书签切换（展开时真实轻探 `/healthz` 显示在线/离线，移除假绿点）、`ello://pair` Ed25519 扫码配对、设备重命名与即时 `4401` 吊销踢线 | — |
| 12 | `status` 服务状态 | 服务端 `/v1/health` + `/v1/observability/status` | 守护进程版本、运行时长、注入真实 `OnlineHosts` 后的 `desktop_host_online` 与设备 `capabilities`、OTel/Langfuse 导出健康度 | — |

### 4.3 核心领域不变量

1. **单一全局设置存储键不变量**：所有服务端全局偏好统一序列化在 `app_settings` 表 `key = "global"` 单行 JSON 中，并由同一个 `SettingsStore` 提供强类型读写与乐观锁校验，禁止任何模块私自查询散落的独立行 Key。
2. **暗色首帧零闪白不变量**：Electron 主进程创建 `BrowserWindow` 前必须先读取持久化的主题偏好同步设置 `backgroundColor` 与 `nativeTheme.themeSource`，Web 渲染层在 `<head>` 同步执行 `theme-boot.js` 后再挂载首屏，确保冷启动从第 1 帧起无白光闪烁。
3. **快捷键作用域隔离不变量**：全局快捷键统一按当前活跃路由与焦点上下文分发——非 `Bot Space` 路由（如总控台、工作流、连接器、设置页）下严禁触发隐藏在后台保活的 `Bot Space` 分屏或标签关闭命令；右侧栏（`⌘L`）与双栏分屏（`⌘\`）物理分离、互不抢占。
4. **用量真实口径不变量**：`GET /v1/usage` 的所有 Token 与估算费用必须 100% 源自 `runs` 表持久化记录（包含中途取消或失败前已上报消耗的运行），前端严禁按客户端写死权重伪造输入/缓存/输出费用拆分，也严禁将 `by_bot` 数据填入 `Model` 列。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane（供桌面端 / Web / 人类 CLI 调用）

- **全局设置与状态自省**：
  - `GET /v1/settings`、`PATCH /v1/settings`（携带 `expected_revision`，支持更新 `default_permission_mode`、`continue_threads_after_restart`、`strip_agent_coauthors`、`suppress_notifications_while_focused`、`keep_awake`、`quit_hold`、通知与免打扰配置以及并发上限 `max_global_runs` / `max_runs_per_bot` / `max_background_runs`）。
  - `GET /v1/bootstrap`、`GET /v1/health`、`GET /v1/observability/status`。
- **引擎、认证、配额与技能**：
  - `GET /v1/harnesses`、`POST /v1/harnesses/probe`
  - `POST /v1/harnesses/agy/auth/login`、`GET /v1/harnesses/agy/auth/status`、`POST /v1/harnesses/agy/auth/complete`、`POST /v1/harnesses/agy/auth/cancel`、`POST /v1/harnesses/agy/auth/logout`、`POST /v1/harnesses/agy/circuit-breaker/reset`
  - `GET /v1/harnesses/agy/quota`、`POST /v1/harnesses/agy/quota/refresh`
  - `GET /v1/skills?bot_id=<id>&project_id=<pid>`（前后端统一参数名，合并全局、项目与 Bot 三级技能目录）
- **设备配对与用量统计**：
  - `GET /v1/devices`、`PATCH /v1/devices/:device_id`（重命名）、`DELETE /v1/devices/:device_id`（在线即时 `4401` 吊销）
  - `POST /v1/pairing/codes`、`DELETE /v1/pairing/codes/:pair_id`、`POST /v1/pairing/exchange`
  - `GET /v1/usage?window=24h|7d|30d|90d[&bot_id=...][&harness=...]`：返回总计指标、`by_model`、`by_bot`、`by_harness`、`daily_series`、308 天 `heatmap_days`、`active_days`、`current_streak` 与 `limits`。

### 5.2 实时同步事件与 Electron IPC

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - `settings`、`device`、`harness`、`run` 变更实时广播至所有在线客户端；当 `keep_awake` 或 `quit_hold` 变更时，桌面端同步调用 `window.elloDesktop.setKeepAwake` / `setQuitHold` 生效。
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

1. **宁可诚实只读或果断隐藏，也绝不在设置页保留“假开关”**：像 `联网搜索` 那样诚实展示宿主环境变量是否就绪，用户一眼就能看懂如何配置；相反，保留十几个能切换滑块却没有后台逻辑消费的假开关只会严重透支信任。将高价值的重启续跑、默认权限、防休眠、长按退出与免打扰彻底接通，同时把尚未排期后台调度的定时开关先行下架，让界面上的每一个控件都言出必行。
2. **内置参考价目表标注“估算值” + `Limits` 页聚焦并发槽位而非强制美元限额**：Ello 同时混用 API Key 计费模型与 Claude / Codex / AGY 个人或团队订阅制 CLI。订阅制本身按周期窗口限流而非按单次美元扣费，因此在 `UsageDialog` 按模型参考单价提供统一可比的算力估算参考，而在 `Limits` 页如实监控并发槽位与官方配额百分比，避免用硬性美元预算墙误拦正常可用的订阅额度。
3. **跨端行为策略存服务端 `app_settings("global")`，视觉与终端手感留本机**：同一用户的 MacBook 桌面端与外接大屏或配对平板需要各自独立的字号缩放与终端字体，但默认权限档位、免打扰状态与某 Bot 是否静音必须在所有设备间保持一致，双层切分兼顾了多端一致性与本机显示适配。
