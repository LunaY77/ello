# Ello 独立 Go CLI 开发规范（`cli/`）

本文件定义独立二进制 `ello`（`cli/go.mod`）的模块隔离边界、AX-First 7 项核心契约、安全与输入防御红线以及本地验证要求。全仓通用规则见 [根目录 `AGENTS.md`](../AGENTS.md)，控制面后端规范见 [server/AGENTS.md](../server/AGENTS.md)。

---

## 1. 模块物理隔离与编译红线

- **独立模块与零服务端依赖**：`cli/go.mod` 独立维护，仅允许依赖 `github.com/spf13/cobra`、纯 Go `github.com/itchyny/gojq`（锁定兼容 `go 1.25.0`、零 CGO）与 Go 标准库（离线读取 `.gz` 轮转日志直接使用标准库 `compress/gzip`），**严禁引入 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite、任何模型 SDK、`coder/websocket`、`golang.org/x/term`、`golang.org/x/sys` 或其他未批准的第三方库**（由 `bash server/script/check_arch.sh` 机械守卫）。
- **纯 Go 零 CGO 交叉编译**：`CGO_ENABLED=0` 在 macOS、Linux 与 Windows (`GOOS=windows GOARCH=amd64`) 上必须均可零报错编译，不嵌入任何数据库迁移或服务端维护命令（严禁暴露 `serve` 或 `db`）。
- **契约与内嵌 OpenAPI 自动生成**：`cli/internal/api/client_gen.go` 与确定性 gzip 压缩内嵌资产 `cli/internal/schemadata/openapi.json.gz`（固定清空头部时间戳 `ModTime = time.Time{}` 与 `OS = 255`，保证两次运行零 diff 且零 `/internal/` 路径泄漏）均由 `make openapi`（`bash server/script/gen_idl.sh`）从顶层 `idl/` 自动生成，严禁手工篡改生成产物；极少量需要保留显式零值/空切片/传输扩展的手写端点封装统一收口在单文件 `cli/internal/api/endpoints.go`。
- **目录分层与开发期工具隔离**：`cli/cmd/` 下仅保留可发布产品二进制入口 `cli/cmd/ello/`；开发期技能生成与防漂移校验器放在 `cli/tools/skillgen/`（`go run ./tools/skillgen --write|--check`）；公共运行时、语义错误包装、声明式校验链、写操作执行器与本地路径沙箱集中在 `cli/internal/clictx/`；`cli/internal/commands/` 仅保留极简顶层装配 `root.go` 与端到端命令测试，具体业务命令按 4 个领域子包组织：`collab/`（`bot`/`session`/`items`/`ask`/`approvals`/`mail`/`delegate`/`wait`）、`workbench/`（`terminal`/`open`/`browser`/`worktree`/`memory`）、`automation/`（`automation`/`github`/`events`）与 `system/`（`diagnostics`/`logs`/`schema`/`api`/`skills`）。

---

## 2. AX-First 7 项硬契约

`ello` 是 100% 面向 Agent 与自动化脚本的控制面命令行工具，严格执行不对称双面投影定位：所有视觉呈现与交互式审批归 Electron GUI，CLI 保持极薄、确定、无阻塞、可自愈。

1. **紧凑单行确定性 JSON 默认输出**：
   - 所有命令默认向 `stdout` 输出单行紧凑确定性 JSON，顶层携带 `"ok":true`，保留空数组（`"items":[]`、`"entries":[]`）与零值/布尔假键（`0` / `false`），绝不因 `omitempty` 静默吞键。
   - **禁止人类向 `--text` 美化表格、彩色 ANSI 装饰与任何交互式 `stdin` 确认提示**（危险操作统一采用显式 `--yes` / `--force` / `--offer` 标志，缺失时直接返回语义退出码 `5` 与 `common.conflict`）。
2. **16 KiB 硬截断分页与 `--fields` 字段投影**：
   - 列表、读取与离线日志查询类命令统一经 `cli/internal/output/` 裁剪输出，全局支持 `--fields <a,b.c>` 字段投影、以及按命令支持 `--limit` / `--tail` 与 `--cursor`。
   - 单次响应超过 **16 KiB** 时按条目边界或 UTF-8 行边界安全截断，并附 `"truncated":true`、续读游标（`next_cursor`）与下一步命令提示（`next_command`），避免撑爆调用方上下文。
3. **全局 7 档语义退出码 + 顶层扁平 RFC 9457 `stderr` 与 35 码统一词表**：
   - 全部本地与远端错误码严格收敛至 35 个稳定 `domain.reason` 规范码（详见 `cli/internal/output/catalog.go`），细节保留在 `details.reason` / `details.entity` / `details.dom_reason`：
     - **`0` (`ExitOK`)**：成功；
     - **`1` (`ExitRuntime`)**：不可重试的内部或运行时错误（`500` / `common.internal_error`）、`session.run_cancelled`、本地文件/资源损坏、托管子命令失败（`terminal run|wait --wait-exit` / `doctor`）；
     - **`2` (`ExitValidation`)**：HTTP `400` / `405` / `413` / `415` / `422`、Cobra 参数或标志错误、不可信路径/输入校验拦截、`--fields`/`--jq` 语法错、`harness.context_overflow`；
     - **`3` (`ExitAuth`)**：HTTP `401` / `403`、`auth.*`（含 `auth.host_token_required`）、`workspace.path_forbidden`、`common.policy_blocked`、`connector.auth_error`、`harness.auth_required`、`harness.policy_violation`；
     - **`4` (`ExitNotFound`)**：HTTP `404`、`common.not_found`（含本地 Project/Schema/Skill/Reference/Profile 未找到）；
     - **`5` (`ExitConflict`)**：HTTP `409`、`common.conflict`、`common.revision_conflict`、`common.resource_busy`、`common.idempotency_conflict`、`collab.already_resolved`（含缺失 `--yes` / `--offer`）；
     - **`6` (`ExitRetryable`)**：所有非 409 的 `retryable: true` 故障——HTTP `429` / `502` / `503` / `504`、守护进程断连、网络/流/`--jq` 超时、`common.rate_limited`、`common.upstream_rate_limited`、`common.upstream_error`、`common.service_unavailable`、`common.timeout`、`harness.execution_error`、`harness.model_unavailable`、`browser.driver_error`、`host.unavailable`、`session.stop_unknown`。
   - 所有命令失败统一向 `stderr` 输出与 `ello-server` 同构的单行紧凑**顶层扁平 RFC 9457** JSON 对象（零外层 `error` 套壳）：`{"type":"urn:ello:error:...","title":"...","status":...,"detail":"...","instance":"/v1/...","code":"domain.reason","origin":"client|system|upstream","retryable":false,"retry_after_seconds":...,"hint":"...","request_id":"...","trace_id":"...","fields":[...],"details":{...},"guidance":"...","next_actions":[...]}`。其中 `origin` 与 `retryable` 恒输出；`trace_id` 优先取响应体并兜底取 `X-Trace-ID` 响应头；`request_id` 优先取响应体并兜底取 `X-Request-ID` 响应头；`retry_after_seconds` 优先取 HTTP `Retry-After` 头并兜底取响应体。
   - 浏览器动作/批处理失败（`browser action|batch|screenshot`）与会话流错误（`session send --stream` 解析 SSE 扁平 `ProblemDetail` 与 `trace_id`）全链路统一输出扁平 RFC 9457 `stderr`；仅 `terminal run|wait --wait-exit` 与 `doctor` 保留结构化 `stdout` 报告 + 退出码 `1` 语义。
4. **不可信输入纵深校验 + `--dry-run` + `--idempotency-key` + 无锁只读**：
   - 请求发出前统一拦截路径穿越 `..`、ASCII 控制字符（`< 0x20` 或 `0x7f`）、资源 ID 夹带 `?`/`#`/`%` 双重编码及 UNC / NTFS ADS / Windows 保留设备名，直接以退出码 `2` 零网络拒绝。
   - 所有副作用写/删命令统一支持全局 `--dry-run`（本地校验并打印计划请求的 `method`/`path`/`query`/`headers`/`body` JSON，零网络发送）；核心写/发消息命令（`session send`、`items create`、`mail send`、`delegate start` 等）支持 `--idempotency-key <key>` 透传 HTTP `Idempotency-Key` 头。
   - 只读查询命令严格无锁无副作用。
5. **统一 `/v1/` 客户端与 Fail-Closed 凭据边界**：
   - 控制面命令统一调用 `/v1/` 接口：Agent Run 环境使用受限 `ELLO_RUN_TOKEN`（`ert_*`）访问本机回环/UDS `/v1/`；宿主机独立终端自动发现 `$ELLO_DATA_DIR/run/server.json` 并读取本机 `api.token`（或使用显式 `--token` / `ELLO_API_TOKEN`）。
   - **Fail-Closed 硬铁律**：只要环境中检测到任意 Agent Run 标记（`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE` 或 ACP 会话文件），**严禁静默回退读取宿主机 `api.token`**；凭据不完整时立即以 `auth.unauthenticated`（退出码 `3`）报错。
   - `ello token`、`ello logs`、`ello devices list|revoke`、`ello github policy`、`ello bot delete`、`ello events watch`、`ello session list|new|send|stream|stop` 等宿主专用命令在 Agent Run 上下文中本地预检直接返回 `auth.host_token_required`（退出码 `3`）。
6. **子命令退出码忠实传递**：
   - `ello terminal run --wait-exit` 与 `ello terminal wait --wait-exit` 在托管子命令返回 `command_ok:false` 或 `exit_code != 0` 时，必须完整输出含 `command_ok` 与 `exit_code` 的 JSON 并返回进程退出码 **`1`**，绝不假成功返回 `0`；`ello doctor` 检查失败同理输出结构化报告并返回退出码 `1`。
   - 顶层 `ello --help` 保持极薄清晰（`< 500 tokens`），任何未注册的命令或子命令直接返回 `common.invalid_request`（退出码 `2`）。
7. **无 GUI 独立完整可用与离线排障**：
   - 宿主机独立终端无需打开桌面 GUI 即可完成离线契约自省与通用 `/v1/` 调用（`ello schema [query]`、`ello api <METHOD> <PATH> [--jq]`）、离线日志检索（`ello logs [--errors] [--trace-id|--trace] [--request] [--run] [--session] [--level] [--event] [--since] [--tail] [--cursor]` 直读 `$ELLO_HOME/logs/` 或 `ELLO_LOG_DIR` 下的 `ello-server.jsonl` / `ello-error.jsonl` 及 `.gz` 轮转归档，拒绝软链与路径穿越）、健康体检（`ello doctor [--ping]` 含 `log_health` 日志目录体积/权限/OTLP 就绪度/近 10 分钟错误与 Panic 检查）、实时流式订阅（`ello events watch`、`ello session stream`、`ello session send --stream`）、无阻塞桌面导航（`ello open file|url|session|item|diff|bot|terminal`）、建 Bot（`ello bot create`）、建/发/停会话（`ello session new|send|stop`）、总览与管理工作树（`ello worktree ps|list|show|create|handover|release`）、受管终端与铺场（`ello terminal run|read|wait|kill|list|cleanup|stage`）、审批查撤（`ello approvals list|show|cancel`）及跨 Bot 委派与邮箱（`ello delegate *` / `ello mail *` / `ello wait *`）。
   - 严禁引入人类向交互式 TTY 附着命令（如 `terminal attach`）。

---

## 3. 编码规范与本地验证门禁

- **格式与静态检查**：遵循 3 段导入分组（`standard` → 第三方 → `github.com/LunaY77/ello`）与 `gofumpt`，并在 macOS 与 `GOOS=windows GOARCH=amd64` 下通过 `cd cli && golangci-lint run ./...`（0 issues）。
- **测试卫生**：单测集中在 `cli/internal/{output,transport,clictx,commands}/` 按业务域组织，使用 `httptest.NewServer`（`127.0.0.1:0`）与 `go test -race -count=1 ./...`，严禁在测试中引入固定 `time.Sleep` 或污染宿主机 `~/.ello`。
- **L1 双二进制无 Mock 回归**：改动 CLI 路由、认证边界或命令行为时，必须编译真实 `ello-server` 与 `ello` 并在隔离临时 `ELLO_HOME` 下执行 `server/tests/live/` 的 L1 实测，核验退出码、输出契约与精确 PID 清场。
