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
   - 常驻控制面主脑守护进程，以及需要直连本地 SQLite 的运维子命令（`db migrate`、`telemetry export`、离线应急 `devices list/revoke`）。
3. **`server/cmd/ello-node/` → 二进制 `ello-node`**
   - RFC-3A 无状态跨机执行节点。**严禁 import `server/biz/dal/**`、`gorm.io/**` 或 SQLite**，仅依赖 `server/pkg/{pty,proc,watcher,netguard}` 与 WS 客户端。

## 2. 严格单向分层与 `pkg/agent` 独立原则

- **唯一调用方向**：`biz/router` → `biz/handler` → `biz/service` → `biz/dal` → `pkg/`。
- **`server/pkg/agent/` 绝对领域无关**：作为通用基础工具包，**严禁 import `server/biz/**`**（`.golangci.yml` `depguard` 强门禁）。`biz/service/harness` 作为极薄业务适配层向 `pkg/agent` 注入 Bot / Session / Permission / Inbox 回调。
- **DTO 与实体物理隔离**：`biz/model/` 仅放 `hz` 从 `idl/` 生成的传输层 DTO，`biz/dal/model/` 仅放 GORM 持久化实体，两者严禁混用，必须在 `service` 层显式转换。
- **Handler 瘦身**：`biz/handler/` 只做参数绑定、调用 `service`、映射 `pkg/errno`，严禁 import `biz/dal/**` 或编写业务逻辑。

## 3. 2025–2026 五大技术红线（CI `depguard` 强阻断）

1. **Hertz 传输层与实时通道**：
   - 全平台统一使用 `standard.NewTransporter`，**严禁在 Windows 引入 `cloudwego/netpoll`**。
   - SSE 使用 Hertz 内置 `pkg/protocol/sse`，必须自带 **15s `: ping\n\n` 心跳写错断连检测** + 显式 `/cancel` 路由（Windows 上 `WithSenseClientDisconnection` 无效）。
   - WebSocket 统一采用内置 `pkg/common/adaptor.HertzHandler` + `github.com/gorilla/websocket`，**严禁引入已废弃的 `hertz-contrib/websocket` 或 `hertz-contrib/swagger`**。
2. **IDL 驱动与 OpenAPI 零漂移**：
   - 顶级 `idl/public/*.proto` 为公开控制面唯一事实源，同时驱动 `hz`（`server/biz/{router,model}`）、`protoc-gen-openapi`（公开 OpenAPI）与 `cli/internal/api/`。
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

## 4. 反偷懒与零遗漏硬门禁

1. **逐文件读透旧 Python，按纯正字节 Go 重构**：对照 `server/docs/parity-manifest.json` 认领项，完整继承全部边界条件、错误码与安全护栏，绝不用 `map[string]any` 或 400 行上帝函数应付。
2. **零占位、零桩代码**：业务代码严禁残留 `TODO`、`FIXME`、`not implemented`、`ErrNotImplemented`、`panic("implement")`。
3. **对照清单闭环**：每个业务 Wave 合入前必须更新 `server/docs/parity-manifest.json` 的 `status` 与 `test_refs`，并通过 `server/script/check_parity.sh`。
4. **导出注释**：所有导出类型、函数、常量及非直观并发/安全不变量必须编写清晰注释，禁止无差别删注释。

## 5. 测试卫生纪律

- **按领域模块组织测试**：严禁创建按 Wave/Milestone 命名的杂烩测试文件。
- **零固定 `time.Sleep`**：超时、心跳、租约与重试优先使用 Go 1.25 `testing/synctest`（虚拟时钟）或条件等待/channel 同步。
- **动态端口与无污染**：测试服务器一律绑定 `127.0.0.1:0`，清理临时文件与全局状态；仅在无法抽象的包级函数/系统调用缝隙使用 `bytedance/mockey` + `goconvey`（执行 `mockey` 用例时传 `-gcflags="all=-N -l"`，Windows Go 1.25+ 另加 `-tags mockey_disable_ss` 以绕过 `runtime.usleep` 符号差异）。
- **双门禁必过**：提交前 `server/` 与 `cli/` 均须通过 `golangci-lint run`、`go test -race ./...`、`CGO_ENABLED=0 go build` 与 `server/script/check_parity.sh`。
