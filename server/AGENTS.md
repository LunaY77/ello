# Ello Go 后端与 CLI 工程规范（`server/` & `cli/` & `idl/`）

本文件定义 Ello 基于 **Go 1.25 + CloudWeGo Hertz + GORM/SQLite** 技术栈的架构边界、分层规范、静态质量门禁与测试卫生要求。所有在 `idl/`、`server/`、`cli/` 下工作的工程师与 AI Agent 均须严格遵守。

---

## 1. 架构北极星与三二进制物理隔离

### 长期架构北极星：无头内核 + CLI 100% 能力对等 + 薄 GUI 投影

- `ello-server` 是唯一有状态控制面内核（全端统一默认数据目录 `~/.ello`、默认监听端口 `18421` 与 `~/.ello/run/server.json` 服务发现），独立 `ello` CLI（零重依赖、默认 `--json`、非 TTY 洁净输出，可由人类与外部 Agent 直接调用）与 Electron / Android GUI 作为平等的一等投影，共同基于 `idl/` 契约与全局 SSE 协同工作。
- 所有新能力严格遵循 **`IDL -> ello-server -> ello CLI (--json) -> Electron/Android GUI`** 顺序交付，零 GUI 专属孤岛；能力访问权限统一通过 Token Scope 管控，前端 React / Zustand 仅做状态投影，绝不放置业务状态机、后台重试循环或跨步编排。

### 多模块边界与三二进制物理隔离

仓库根目录通过 `go.work` 串联 `./server` 与 `./cli`，按职责彻底拆分为三个独立二进制，**严禁跨二进制 `exec` 转发**：

1. **`cli/` → 二进制 `ello`**（纯控制面与 Agent CLI）
   - `cli/go.mod` 严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite 或任何大模型 SDK。
   - 仅依赖 `github.com/spf13/cobra`、纯 Go `github.com/itchyny/gojq`（兼容 `go 1.25.0`、零 CGO）与 Go 标准库 `net/http`（支持回环 HTTP、HTTPS 与 `unix://` UDS）。
   - 提供 **24 个顶层命令组 / 108 条可执行子命令**统一面向控制面 `/v1/*`，不包含 `serve` 与 `db migrate`；默认输出紧凑单行确定性 JSON，非 TTY 洁净输出，错误采用顶层扁平 RFC 9457 `stderr` 信封（35 项 `domain.reason` 码与 7 档语义退出码）。
2. **`server/cmd/ello-server/` → 二进制 `ello-server`**
   - `cmd/ello-server/main.go` 保持 **≤ 120 行薄入口**，Cobra 命令行定义位于 `cmd/ello-server/cli.go`（`serve`、`version`、`db migrate`、`devices list|revoke`、`telemetry export`）；所有运行时依赖注入装配、公开/内部双 Hertz 服务、优雅停机、`run/server.json` 发布与本地 `api.token` 管理集中在 **`server/biz/app/`**（`app.New(...) (*App, error)`，绝不在 `init()` 中 `panic`）。
3. **`server/cmd/ello-node/` → 二进制 `ello-node`**
   - 无状态跨主机执行节点（`join`/`pair`、`start`、`status`、`doctor`、`version`、`probe`）。**严禁 import `server/biz/dal/**`、`gorm.io/**`、SQLite 或 Hertz**，仅依赖 `server/pkg/{pty,proc,watcher,netguard}` 与 HostBridge 客户端。

---

## 2. 严格单向分层、DI 路由与 `biz/pack/` 规范

- **唯一调用方向**：`biz/app`（装配）→ `biz/router`（DI 路由）→ `biz/handler` → `biz/service` → `biz/dal` → `pkg/`。
- **统一 HTTP 绑定与响应包 `server/biz/pack/`**：
  - 提供 `pack.OK`、`pack.Created`、`pack.NoContent`、`pack.JSON`、`pack.Error`、`pack.ClientIP`、`pack.NewStrictBinder()`、`pack.Bind`、`pack.BindPatch`、`pack.BindOptional`（后两者返回 `pack.FieldSet` 以精确区分 PATCH 省略字段与显式 `null`）以及泛型处理器适配器 `pack.RunJSON`、`pack.RunCreated`、`pack.RunJSONPatch`、`pack.RunOptional`、`pack.RunVoid`、`pack.RunNoBody`。
  - 所有 Hertz 实例必须注册 `server.WithCustomBinder(pack.NewStrictBinder())`，通过 Hertz 原生 `c.BindAndValidate(&req)` 完成 path/query/header 绑定、严格 JSON 解码（`DisallowUnknownFields` + 尾随字节校验 + 禁止 path/query 字段经 body 覆盖）以及 IDL `[(api.vd) = "..."]` 声明式字段校验，错误统一返回扁平 RFC 9457 `422 common.validation_error`，完整保留标准 REST 状态码（`200/201/204/400/401/403/404/405/409/413/415/422/429/500/502/503/504`）。
  - 严禁在 `biz/pack/` 外重复定义私有 JSON 编解码、query 解析或响应封装辅助函数。
- **强类型 DI 路由生成与声明式路由鉴权（`server/cmd/idlgen`）**：
  - 顶层 `idl/public/*.proto` 经 `bash server/script/gen_idl.sh` 生成 `biz/model/.../*.pb.go` 以及全部 10 个控制面领域的强类型 DI 路由 `biz/router/<domain>/routes_gen.go`（定义 `ServiceHandler` 接口 + `Register` / `RegisterProtected` 函数）。
  - 全部 10 个控制面域的路由鉴权策略在 `idl/public/*.proto` 中通过 `option (ello.auth.route_auth)`（定义于 `idl/public/auth_options.proto`）唯一声明，覆盖角色、Scope、幂等、流通道、公开写排空与单路由体积上限。`server/cmd/idlgen` 在生成期强制校验每一条公开 RPC 必须显式声明合法的 `roles` 或 `public: true`（缺漏或非法角色/Scope 直接拒绝生成），并统一经 `middleware.BuildRouteMiddleware` 生成 `RegisterProtected`（自动共享单实例 `Idempotency` 存储，且 `Verifier == nil` 时对非 `public` 路由严格 fail-closed 返回 `503`），禁止在各 `biz/router/*` 包内手写重复鉴权表。
  - 严禁在 `biz/handler/**` 中使用全局单例 handler、假模型占位变量、私有请求 body 结构体或 `map[string]any`（强制 HTTP 接口层全部走强类型 Proto DTO）。
- **Service 直连 `biz/dal` 与单源 Outbox**：
  - Service 层直接消费 `*dal.DBPair` 与 `biz/dal/` 仓库及 `gorm/gen` 生成查询，并通过 `DBPair.SetOnCommittedChange(func(*model.ChangeEvent))` 在内部写发布锁保护下按 `change_events.seq` 严格单调有序广播变更事件。
  - 严禁引入多余的 DAL 适配层文件。
  - `biz/service/**` 允许在外部动态 JSON 载荷等合法场景下使用 `map[string]any`（由人工与代码审查把关），但领域配置与核心业务模型仍应保持强类型 struct，避免无谓退化。
- **`server/pkg/agent/` 领域无关**：作为通用 Agent 运行时工具箱，**严禁 import `server/biz/**`**（由 `.golangci.yml` `depguard` 强阻断）。`server/biz/service/harness/` 作为薄业务适配层向 `pkg/agent` 注入 Bot、Session、Permission 与 Inbox 回调。
- **DTO 与实体隔离**：`biz/model/` 仅放从 `idl/` 生成的传输层 DTO，`biz/dal/model/` 仅放 GORM 持久化实体，两者不在层间混用，在 `service` 层显式转换。
- **统一 `/v1/` 鉴权与 `RoleAgentRun` Token Scope 底座（`server/biz/middleware/`）**：
  - 全部 10 个公开路由域均通过各自的 `RegisterProtected` 启用 **`middleware.Auth` → `middleware.RequireRole` → `middleware.RequireScope`** 强制链，统一识别 `RoleLocalAdmin`（本机 `api.token`）、`RoleUIClient`（配对客户端 `ello_dev_*`）、`RoleExecutionNode`（执行节点）与单 Run 作用域角色 **`RoleAgentRun`（`"agent_run"`，`ert_` 令牌）**；`middleware.BuildRouteMiddleware` 对 `!policy.Public && len(policy.Roles) == 0` 显式 fail-closed 返回 **`403 auth.forbidden`**。
  - **非回环监听启动告警与传输层 IP 提取（`client_ip.go`）**：控制面全部受保护路由统一依赖 Bearer Token 鉴权（不逐请求拦截经反向代理转发的合法来源 IP）；当监听器绑定超出 `127.0.0.1` / `::1` / Unix Socket 的非回环地址时，在启动期打印一次不泄 token 的结构化 `non_loopback_listen_warning` 告警。`middleware.ExtractRealClientIP` 严格从传输层 `c.RemoteAddr()` 提取对端 IP（无视 `X-Forwarded-For` / `X-Real-IP`），用于 `RoleAgentRun` 物理回环校验与本地焦点权限判定。
  - **物理回环硬约束**：任何 `ert_` 令牌与 `RoleAgentRun` 请求强制校验对端必须为本机回环地址（`127.0.0.1` / `::1`）或 UDS 连接，非回环请求一律直接返回 **`403 auth.forbidden`**；并经由 `middleware.AssertAgentScopeHeadersMatch` 单点防伪造校验（`X-Ello-Bot-Id`、`X-Ello-Session-Id`、`X-Ello-Run-Id`、`X-Ello-Project-Id`、`X-Ello-Swarm-Id`、`X-Ello-Dispatch-Id`），严禁在各 Handler 包内重复硬编码 `"ello.internal_caller_scope"` 或重复实现 6-Header 校验逻辑。
  - `RoleAgentRun` 仅授予最小权限领域 Scope（`auth:whoami`、`bots:read`、`bots:soul:read`、`bots:soul:propose`、`bots:offer`、`projects:read`、`sessions:read`、`items:{read,write}`、`ask:{read,write}`、`memory:{read,write}`、`automations:{read,write}`、`worktrees:{read,write}`、`workbench:{read,write,focus}`、`browser:{read,write}`、`github:{read,write}`、`collab:{mail,delegate,wait}`），并在 Handler/Service 层叠加归属与可见性守卫（本人 Bot/Session、三层项目可见性、委派子树范围、受管浏览器租约与 8 处敏感上传路径拦截），明确禁止访问配对/设备管理、全局设置、Inbox 决议、Stream Ticket、Global SSE、PTY WS 与浏览器配置档写路由。
- **Handler 瘦身与声明式校验约定**：
  - 新增公开请求 DTO 的数值边界、必填非空、长度与枚举约束优先在 `idl/public/*.proto` 通过 `[(api.vd) = "@:...; msg:'...'"]` 声明，由 `c.BindAndValidate` 统一返回 `422 common.validation_error`。
  - 公开 Handler 优先使用 `pack.RunJSON` / `pack.RunCreated` / `pack.RunJSONPatch` / `pack.RunOptional` / `pack.RunVoid` / `pack.RunNoBody` 消除重复绑定与错误写回样板，保持薄 HTTP 协议翻译层职责。
  - 调用方身份解析、默认作用域推导与资源可见性判定下沉至对应 Service 方法或包内收口守卫函数（Service 保持与 `biz/middleware` 解耦），严禁 import `biz/dal/**` 或在 Handler 中编写业务状态机。

---

## 3. 核心技术红线（CI `depguard` 强阻断）

1. **Hertz 传输层与实时通道**：
   - 全平台统一使用 `standard.NewTransporter`，**严禁在 Windows 引入 `cloudwego/netpoll`**。
   - SSE 使用 Hertz 内置 `pkg/protocol/sse`，必须启用 **15 秒 `: ping\n\n` 心跳断连检测** + 显式 `/cancel` 路由（避免跨平台断连感知差异）。
   - WebSocket 统一采用 Hertz `pkg/common/adaptor.HertzHandler` + `github.com/gorilla/websocket`，优雅停机采用原子关闭标记 + 锁协调一次性踢出并等待 `wg`/`ctx` 完成；**严禁引入 `hertz-contrib/websocket` 或 `hertz-contrib/swagger`**。
2. **IDL 驱动与 OpenAPI 零漂移**：
   - `idl/public/*.proto` 为统一 `/v1/*` 控制面的唯一契约定义，驱动 `cmd/idlgen`（`server/biz/{router,model}`）、`docs/openapi.json`（100% 操作 `summary` 覆盖率，0 条 `/internal/` 路径）与 `cli/internal/api/`（遵循 proto `api.go_tag` 与 `proto3 optional`，响应切片与零计数键不丢失），连续运行两次必须 100% 幂等（零 `git diff`）。
   - 严禁使用 `cloudwego/cwgo`。
3. **透明可控的自研 Agent 工具箱**：
   - **严禁引入 `cloudwego/eino`**。基于官方一等 Go SDK（`openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`）、官方 `modelcontextprotocol/go-sdk` 与离线 `tiktoken-go` 实现 `server/pkg/agent/` 的 Loop、Tool Scheduler、Compaction、MCP 与 Skill 能力。
4. **SQLite WAL 显式双池（零 CGo，44 张控制表）**：
   - 使用 `gorm.io/gorm`（开启 `TranslateError: true`）+ `gorm/gen` + `github.com/ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）+ `pressly/goose/v3`（`//go:embed`）。
   - **严禁使用 `gorm.io/plugin/dbresolver`**。在 `biz/dal/` 显式维护 `WriterDB`（`MaxOpenConns=1` + `_txlock=immediate`）与 `ReaderDB`（`MaxOpenConns=4` + `query_only=1`），并在 `WriteTx` 内原子写入 `change_events` 与记录 `>100ms` 慢事务告警。
5. **并发惯用法与跨平台安全防线**：
   - `bytedance/sonic` 锁定与 Go 1.25 零降级警告版本。
   - **严禁在 Handler 中裸起 `go func()`**，短异步任务统一走 `bytedance/gopkg/util/gopool` 的 `gopool.CtxGo` 并在启动期注册 `gopool.SetPanicHandler`；长驻后台循环使用 `golang.org/x/sync/errgroup`。
   - `ctx context.Context` 永远作为第一参数，不存入 struct；所有 DAL 查询必传 `.WithContext(ctx)`。
   - 结构化错误统一走 `pkg/errno`，包装用 `fmt.Errorf("...: %w", err)`，匹配用 `errors.Is`/`errors.As`，业务逻辑零裸 `panic`。
   - 打包禁用 UPX；路径沙箱结合 Go 1.25 `os.Root` 落实 Windows 扩展前缀（`\\?\` / `\\.\` / `\\?\UNC\`）剥离、驱动器相对路径与根相对路径拒绝、NTFS ADS 与尾部点/空格拒绝、Windows 保留设备名拒绝、`os.Lstat` + Reparse Point Junction 检测、单次 `file://` 解码以及 Job Object 无误杀回收。

---

## 4. Go 工程品质要求与机械质量门禁

### 四条 Go 品质要求

1. **优先成熟开源库**：TOML、Cron、POSIX Shell AST、`.gitignore`、Unified Diff 等通用解析、匹配与调度能力优先选用成熟、维护活跃的 Go 开源库，不手写造轮子。
2. **共享基础库不复制**：跨包通用工具与安全基础组件集中放入 `server/pkg/`，绝不跨包复制粘贴辅助逻辑。
3. **业务子域清晰组织与充实注释**：
   - 取消非生成生产 `.go` 文件的 500 行硬上限，**800–1,000 行仅作为软建议**，按逻辑内聚与业务子域（参照 `server/pkg/agent/`）自然划分子包与文件，不阻塞 CI。
   - 每个业务包必须具备清晰的包头注释（置于主文件顶部，大型多入口包可使用 `doc.go`）；所有导出类型、函数、常量、核心内部函数及非直观并发/安全/协议不变量必须注释准确完整，严禁机械拆出零注释的 `*_helpers.go`。
4. **三层 Live Test 标准**（凡涉及 HTTP/SSE/WS/Harness/Runtime 改动严禁仅凭 Mock 单测放行；全部真实进程测试在隔离 `ELLO_HOME` 下执行，绝不写入宿主机 `~/.claude`/`~/.codex`，并在 PR 中记录真实响应输出与精确 PID 清场证明）：
   - **`L1` 无模型双二进制回归**：编译真实 `ello-server` 与 `ello` CLI，运行零 Mock 的真实 HTTP/SSE/CLI 回归（本地与双平台 CI 常规门禁）。
   - **`L2` 真模型本地按需实测**：按需通过 `ELLO_LIVE_LLM=1` 只读复用宿主机凭证验证真实模型调用链（Harness / Agent / Runtime / Prompt 改动必跑）。
   - **`L3` 真实 Electron 40 桌面端联调与终验**：编译版 `ello-server` 配合 Electron 40 桌面端完成端到端真实同步与交互验证（前端 / 桌面端 / 跨端改动及发版前必跑）。

### 机械质量门禁（`server/script/check_arch.sh` + `golangci-lint v2`）

1. **薄入口上限与零桩洁净度**：
   - `server/cmd/ello-server/main.go` 保持强制 **≤ 120 行**（`max-main-lines`）；其余生产 `.go` 文件不设硬行数上限（800–1,000 行软建议）。
   - 业务代码严禁残留 `TODO`、`FIXME`、`not implemented`、`ErrNotImplemented` 或空 handler 桩。
2. **`server/cmd/archcheck` 全仓零豁免检查**：
   - 由 `bash server/script/check_arch.sh` 统一调用，覆盖全部 10 个控制面 Handler DI 路由校验（`di-handler-missing-bind`、`di-handler-private-body-struct`、`no-duplicate-handler-helper`、`no-fake-model-anchor`）、Handler 层 `handler-map-string-any` 硬拦截（放开 `biz/service/` 合法 `map[string]any`）、`cmd/ello-server/main.go` `<= 120` 行（`max-main-lines`）、`no-dal-adapters`、`no-internal-code-ids`、规范 `docs/openapi.json`（`openapi-public-contract`：合法 JSON、非空路径、0 `/internal/` 路径、校验 `ProblemDetail` 与 35 项 `ErrorCode` 枚举同步）、错误码治理防线（`no-unregistered-errno`、`errno-owner-boundary`、`no-raw-http-error-write`、`no-orphan-errno`、`errno-client-sync` 强制 `pkg/errno` 35 码 ↔ 前端双语词典 100% 同步）、`cli/go.mod` 零 `server/` 依赖（`cli-module-isolation`）、`cmd/ello-node` 零 SQLite/Hertz/`biz/dal`（`node-stateless-isolation`）以及零桩检查（`no-stubs`）。
3. **`golangci-lint v2` 静态与格式门禁**：
   - `server/.golangci.yml` 与 `cli/.golangci.yml` 均使用 `version: "2"` 配置；已关闭 `funlen` 与 `gocognit`（消除机械切碎函数与一次性碎片辅助函数），保留全部纠错、格式与依赖边界规则（`depguard`、`dupl`、`errcheck`、`errorlint`、`contextcheck`、`govet`、`ineffassign`、`nakedret`、`nilnil`、`revive`、`staticcheck`、`unused`，其中 `dupl`、`nakedret`、`nilnil` 启用在 `server/`），以及 `gci`（三段式 import：`standard` > `default` > `prefix(github.com/LunaY77/ello)`）+ `gofumpt` 格式化，`golangci-lint fmt --diff ./...` 必须零差异。

---

## 5. 测试卫生纪律

- **按领域模块组织测试**：单元测试紧邻对应包（`*_test.go`），跨模块端到端集成与真实进程测试放在 `server/tests/{integration,live}/`。
- **零固定 `time.Sleep`**：超时、心跳、租约与重试优先使用 Go 1.25 `testing/synctest`（虚拟时钟）或 channel / 条件同步。
- **动态端口与无污染**：测试服务器一律绑定 `127.0.0.1:0`，创建临时主目录时同时设置 `HOME` 与 `USERPROFILE`，运行结束后彻底清理临时目录并按记录的 PID 精确终止子进程；优先通过构造器窄接口注入可控替身隔离外部依赖。
- **提交前必过清单**：`bash server/script/gen_idl.sh` 二次幂等、`bash server/script/check_arch.sh`、`cd server && golangci-lint run ./...`、`cd cli && golangci-lint run ./...`、`go test -race -count=1 ./...`（双模块，含 `server/biz/service/session/prompt/...` 内置 `bundled/ello` 同步校验）与 `bash server/script/build.sh`。
