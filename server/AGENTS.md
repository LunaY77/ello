# Ello Go 后端与 CLI 工程规范（`server/` & `cli/` & `idl/`）

本文件沉淀 Ello 后端全面重写为 **字节跳动 Go + CloudWeGo** 工程栈后的硬性架构纪律、避坑红线、防偷懒检查与测试卫生标准。所有在 `idl/`、`server/`、`cli/` 下工作的工程师与 AI Agent 均须严格遵守。

---

## 1. 多模块边界与三二进制物理隔离

仓库根目录通过 `go.work` 串联 `./server` 与 `./cli`，按职责彻底拆分为三个独立二进制，**严禁 `exec` 转发**：

1. **`cli/` → 二进制 `ello`**（纯控制面与 Agent CLI）
   - `cli/go.mod` 严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite WASM 或任何 LLM SDK。
   - 仅使用 `github.com/spf13/cobra` + Go 标准库 `net/http`（支持 loopback HTTP 与 `unix://` UDS）。
   - 不包含 `serve` 与 `db migrate` 命令，保持 `--help` 零噪音；默认输出 `--json`，非 TTY 自动关闭终端装饰，所有错误遵循 `{ok:false, error_code, message, usage_hint}`。
2. **`server/cmd/ello-server/` → 二进制 `ello-server`**
   - 仅作为 **≤120 行纯薄 Cobra 入口**，所有运行时装配、公网/内部 Hertz 服务、停机协调、本地 `api.token` 管理与直连 SQLite 维护子命令一律收口在 **`server/biz/app/`**（`app.New(...) (*App, error)`，绝不在 `init()` 中 `panic`）。
3. **`server/cmd/ello-node/` → 二进制 `ello-node`**
   - RFC-3A 无状态跨机执行节点。**严禁 import `server/biz/dal/**`、`gorm.io/**` 或 SQLite**，仅依赖 `server/pkg/{pty,proc,watcher,netguard}` 与 WS 客户端。

## 2. 严格单向分层、DI 路由与 `biz/pack/` 黄金标杆

- **唯一调用方向**：`biz/app`（装配）→ `biz/router`（DI 路由）→ `biz/handler` → `biz/service` → `biz/dal` → `pkg/`。
- **唯一公共 HTTP 绑定与响应包 `server/biz/pack/`**：
  - 统一提供 `pack.OK`、`pack.Created`、`pack.NoContent`、`pack.JSON`、`pack.Error`、`pack.ClientIP`、`pack.NewStrictBinder()`、`pack.Bind`、`pack.BindPatch`（返回 `pack.FieldSet` 区分 PATCH 省略与显式 `null`）。
  - 所有 Hertz 引擎必须注册 `server.WithCustomBinder(pack.NewStrictBinder())`，通过 Hertz 原生 `c.BindAndValidate(&req)` 完成 path/query/header 绑定 + 严格 JSON 解码（`DisallowUnknownFields` + 尾随垃圾校验 + 禁止 path/query 字段经 body 偷渡，统一归一 `422 VALIDATION_ERROR`），完整保留标准 REST 状态码（`200/201/204/400/401/403/404/409/422/500/503`）。
  - **严禁在 `biz/pack/` 外重复定义** `ConfigureDefault`、`currentHandler`、`writeJSON`、`decodeStrictJSON`、`decodeOptionalStrictJSON`、`parseBoolQuery`、`parseIntQuery`、`requireService`。
- **真实 DI 路由生成（`cmd/idlgen`）**：
  - 已迁移 DI 的 proto（以 `idl/public/auth.proto` 为标杆）由 `cmd/idlgen` 调用 `hz model` 生成 `biz/model/.../*.pb.go`，并直接生成强类型 DI 路由 `biz/router/<domain>/routes_gen.go`（定义 `ServiceHandler` 接口 + `Register(r *server.Hertz, h ServiceHandler, mw ...app.HandlerFunc)`）。
  - 严禁在 `biz/handler/**` 中使用全局单例 handler、`var _ *Model` 假模型锚点、私有匿名/具名请求 body 结构体或 `map[string]any`。
- **Service 直连 `biz/dal`（消灭 `biz/dal/adapters/`）**：
  - Service 层直接消费 `*dal.DBPair` 与 `biz/dal/` 强类型仓库（`PairedDeviceRepo`、`PairingSessionRepo`、`AppSettingRepo`、`ChangeEventRepo` 等），并利用 `DBPair.SetOnCommittedChange(func(*model.ChangeEvent))` 在锁保护下按 `change_events.seq` 严格单调有序广播 Outbox 事件。
  - **严禁新增任何 `biz/dal/adapters/` 文件**，禁止恢复 `auth_store.go` 或 `errSkipOutboxEmit` 等桥接黑魔法。
- **`server/pkg/agent/` 绝对领域无关**：作为通用基础工具包，**严禁 import `server/biz/**`**（`.golangci.yml` `depguard` 强门禁）。`biz/service/harness` 作为极薄业务适配层向 `pkg/agent` 注入 Bot / Session / Permission / Inbox 回调。
- **DTO 与实体物理隔离**：`biz/model/` 仅放 `hz` 从 `idl/` 生成的传输层 DTO，`biz/dal/model/` 仅放 GORM 持久化实体，两者严禁混用，必须在 `service` 层显式转换。
- **Handler 瘦身**：`biz/handler/` 只做 `pack.Bind`/`pack.BindPatch`、调用 `service`、`pack.OK/Created/NoContent/Error`，严禁 import `biz/dal/**` 或编写业务逻辑。

## 3. 2025–2026 五大技术红线（CI `depguard` 强阻断）

1. **Hertz 传输层与实时通道**：
   - 全平台统一使用 `standard.NewTransporter`，**严禁在 Windows 引入 `cloudwego/netpoll`**。
   - SSE 使用 Hertz 内置 `pkg/protocol/sse`，必须自带 **15s `: ping\n\n` 心跳写错断连检测** + 显式 `/cancel` 路由（Windows 上 `WithSenseClientDisconnection` 无效）。
   - WebSocket 统一采用内置 `pkg/common/adaptor.HertzHandler` + `github.com/gorilla/websocket`，优雅停机采用原子关闭标记 + 锁协调一次性踢出并等待 `wg`/`ctx` 完成（严禁 `time.NewTicker` 轮询踢连接）；**严禁引入已废弃的 `hertz-contrib/websocket` 或 `hertz-contrib/swagger`**。
2. **IDL 驱动与 OpenAPI 零漂移**：
   - 顶级 `idl/public/*.proto` 为公开控制面唯一事实源，同时驱动 `cmd/idlgen`（`server/biz/{router,model}`）、`protoc-gen-openapi`（公开 OpenAPI）与 `cli/internal/api/`，且二次运行必须 100% 幂等（零 `git diff`）。
   - `idl/internal/*.proto` 仅生成内部桥接路由与 CLI 内部客户端，**严禁泄漏任何 `/internal/` 路径到公开 OpenAPI**。
   - **严禁使用已归档的 `cloudwego/cwgo`**。
3. **纯自研 Agent 内核**：
   - **严禁引入 `cloudwego/eino`**。基于三大官方一等 Go SDK（`openai-go/v3`、`anthropic-sdk-go/v2`、`google.golang.org/genai`）、官方 `modelcontextprotocol/go-sdk` 与离线 `tiktoken-go` 手写透明可控的 Loop / HITL / Compaction / Skills。
4. **SQLite WAL 显式双池（零 CGo）**：
   - 使用 `gorm.io/gorm`（必开 `TranslateError: true`）+ `gorm.io/gen` + `github.com/ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）+ `pressly/goose/v3`（`//go:embed`）。
   - **严禁使用 `gorm.io/plugin/dbresolver`**。必须在 `biz/dal/` 显式维护 `WriterDB`（`MaxOpenConns=1` + `_txlock=immediate`）与 `ReaderDB`（`MaxOpenConns=4` + `query_only=1`），并在 `WriteTx` 内原子写入 `change_events` Outbox 与记录 `>100ms` 慢事务告警。
5. **字节核心工程惯用法与跨平台安全防线**：
   - `bytedance/sonic` 锁定与 Go 1.25.x 零降级警告的精确版本。
   - **严禁在 Handler 中裸起 `go func()`**，统一使用 `bytedance/gopkg/util/gopool` 的 `gopool.CtxGo` 并于启动期注册 `gopool.SetPanicHandler`；长驻后台循环使用 `golang.org/x/sync/errgroup`。
   - `ctx context.Context` 永远作为函数第一参数，严禁存入 struct 字段；所有 DAL 查询必传 `.WithContext(ctx)`。
   - 结构化错误统一通过 `pkg/errno`，包装用 `fmt.Errorf("...: %w", err)`，匹配用 `errors.Is`/`errors.As`，业务逻辑零裸 `panic`。
   - Windows 打包严禁 UPX；路径沙箱使用 Go 1.25 `os.Root` 并完整落实 Windows 扩展前缀、驱动器相对路径、NTFS ADS、尾部点空格、保留设备名、`os.Lstat` + Reparse Point Junction 检测、单次 `file://` 解码与 Job Object 无误杀回收。

## 4. 机械硬门禁（`cmd/archcheck` + `golangci-lint v2` + `cmd/paritycheck`）

1. **生产文件规模与洁净度**：
   - 所有非生成生产 `.go` 文件强制 **≤500 行**（推荐 ≤400 行），`cmd/ello-server/main.go` 强制 **≤120 行**（目标 ≤100 行）。
   - 生产源码与注释**严禁出现内部施工编号**（`M[0-3]-[AB]\d[a-z]?`、`HTTP-\d{3}`、`INTERNAL-\d{3}`、`RT-SSE-[GS]-\d{3}`、`RT-WS-\d{3}`、`SEC-\d{3}`、`ERR-\d{3}`），只留清晰的业务/并发/安全不变量说明。
2. **`server/cmd/archcheck`（纯 AST 机械门禁 + 严格棘轮）**：
   - 通过 `server/docs/archcheck-baseline.json` 仅锁定尚未清洗的历史旧域存量；任何阶段 1 与新迁移包必须 **0 豁免**；若 baseline 条目已清零或可收紧但未更新，门禁直接报错，确保技术债只减不增。
   - 统一接入 `server/script/check_parity.sh` 与 `.github/workflows/go-server.yml`。
3. **`golangci-lint v2` 格式化与静态门禁**：
   - 启用 `depguard`、`dupl`、`nilnil`、`nakedret`、`funlen`、`gocognit`、`contextcheck`、`errorlint`、`revive` 等 linter，以及顶层 `formatters`（`gci` 三段式 import：`standard` > `default` > `prefix(github.com/LunaY77/ello)` + `gofumpt`），所有新代码与已迁移包须保持 `golangci-lint fmt --diff` 零差异。
4. **零占位、零桩代码与清单闭环**：
   - 业务代码严禁残留 `TODO`、`FIXME`、`not implemented`、`ErrNotImplemented`、`panic("implement")`。
   - 每个业务 Wave 合入前必须更新 `server/docs/parity-manifest.json` 的 `status` 与 `test_refs`，并通过 `server/script/check_parity.sh`。
   - 所有导出类型、函数、常量及非直观并发/安全不变量必须编写清晰注释，禁止无差别删注释。

## 5. 测试卫生纪律

- **按领域模块组织测试**：严禁创建按 Wave/Milestone 命名的杂烩测试文件。
- **零固定 `time.Sleep`**：超时、心跳、租约与重试优先使用 Go 1.25 `testing/synctest`（虚拟时钟）或条件等待/channel 同步。
- **动态端口与无污染**：测试服务器一律绑定 `127.0.0.1:0`，清理临时文件与全局状态；仅在无法抽象的包级函数/系统调用缝隙使用 `bytedance/mockey` + `goconvey`（执行 `mockey` 用例时传 `-gcflags="all=-N -l"`，Windows Go 1.25+ 另加 `-tags mockey_disable_ss` 以绕过 `runtime.usleep` 符号差异）。
- **全门禁必过**：提交前 `server/` 与 `cli/` 均须通过 `go run ./cmd/idlgen` 二次幂等、`golangci-lint run ./...`、`golangci-lint fmt --diff`（已迁移包）、`go test -race ./...`、`CGO_ENABLED=0 go build` 与 `server/script/check_parity.sh`（含 `paritycheck` + `archcheck`）。
