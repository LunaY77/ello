# Ello 独立 Go CLI 开发规范（`cli/`）

本文件定义独立命令行二进制 `ello`（`cli/go.mod`）的零服务端依赖边界、4 域 25 个一级入口 / 108 条可执行叶命令结构、AX-First 7 项硬契约、`skills-src` 单源生成流水线与验证门禁。关联文档：
- 工程总约与后端契约：[根目录 `AGENTS.md`](../AGENTS.md) · [`server/AGENTS.md`](../server/AGENTS.md)
- 横向技术文档：[AX-First CLI 与技能派生架构](../docs/backend/cli-ax-and-skills-architecture.md) · [控制面架构](../docs/backend/control-plane.md) · [配置、35 错误码与日志](../docs/operations/config-errors-and-observability.md)
- 纵向特性技术方案：[04 Bot 生命周期](../docs/features/04-bots-lifecycle-offer-and-overview.md) · [05 会话与上下文](../docs/features/05-sessions-composer-and-context.md) · [06 工作项与决策卡](../docs/features/06-work-items-decisions-and-deck.md) · [08 工作台与终端](../docs/features/08-workbench-code-and-terminal.md) · [09 网页预览板与外部自动化技能](../docs/features/09-web-preview-and-external-automation-skills.md) · [10 邮箱、委派与事件等待](../docs/features/10-mailbox-delegation-and-waits.md) · [11 两层记忆与整理](../docs/features/11-layered-memory-soul-and-tidying.md) · [12 自动化、watch-pr 与连接器](../docs/features/12-automations-watch-pr-and-connectors.md)

---

## 1. 零 `server/` 依赖隔离与 25 一级入口 / 108 叶命令分层

- **模块物理隔离与 `CGO_ENABLED=0`**：
  - `cli/go.mod` 独立维护，仅允许 **2 个直接第三方依赖**：`github.com/spf13/cobra v1.10.2` 与纯 Go `github.com/itchyny/gojq v0.12.19`，其余能力（含回环 HTTP / UDS 传输、WHATWG `StreamSSE` 消费器与 `.gz` 轮转日志读取）全部使用 Go 标准库；
  - **严禁引入 `github.com/LunaY77/ello/server`、Hertz、GORM、SQLite、任何 LLM SDK、`golang.org/x/term` 或其他第三方包**（由 `archcheck` 的 `cli-module-isolation` 零豁免拦截），保证 macOS / Linux / Windows 纯静态交叉编译与 `10–25ms` 冷启动，且严禁暴露 `serve`、`db migrate` 或交互式 `terminal attach`。
- **代码生成与 `skills-src` 单源派生**：
  - `cli/internal/api/client_gen.go` 与确定性内嵌契约 `cli/internal/schemadata/openapi.json.gz`（清空 `ModTime`、`OS=255`、0 条 `/internal/`）由 `make openapi`（`bash server/script/gen_idl.sh`）生成；少量零值敏感或传输扩展方法集中放在单文件 `cli/internal/api/endpoints.go`，严禁手改生成物；
  - 全仓官方技能文稿以 **`skills-src/**`** 为唯一手写源，修改后必须运行 `cd cli && go run ./tools/skillgen --write` 确定性更新 `skills/{ello,ello-help}/SKILL.md`、`server/biz/service/session/prompt/bundled/{ello,ello-help}/SKILL.md`、`cli/internal/skillsdata/bundle.json.gz` 与单调只增指纹表 `resources/skills/released-digests.json`（由 `skillgen --check` 与 `archcheck` 5 条技能门禁联合守卫）。
- **目录结构与完整命令规模（4 域 / 25 个一级入口 / 108 条可执行叶命令）**：
  - `cli/cmd/ello/` 为唯一产品二进制入口；`cli/tools/skillgen/` 隔离开发期生成器；`cli/internal/{clictx,output,schemadata,skillsdata,transport}/` 提供公共运行时、输出裁剪与传输层；
  - `cli/internal/commands/root.go` 装配 4 个领域子包（17 个命令组 + 8 个直接命令 = **25 个一级入口**，合计 **108 条叶命令**）：
    1. **`collab/`（8 个入口 / 44 条叶命令）**：`approvals`(3)、`ask`(1)、`bot`(6)、`delegate`(6)、`items`(14)、`mail`(4)、`session`(7)、`wait`(3)；
    2. **`workbench/`（5 个入口 / 34 条叶命令）**：`browser`(9)、`memory`(5)、`open`(7)、`terminal`(7)、`worktree`(6)；
    3. **`automation/`（3 个入口 / 17 条叶命令）**：`automation`(11)、`events`(1)、`github`(5)；
    4. **`system/`（9 个入口 / 13 条叶命令）**：`api`(1)、`devices`(2)、`doctor`(1)、`logs`(1)、`schema`(1)、`skills`(4)、`token`(1)、`version`(1)、`whoami`(1)。

---

## 2. AX-First 7 项硬契约

1. **紧凑单行确定性 JSON 默认输出**：除 `ello skills get` 默认输出能力过滤后的原始 Markdown（传 `--json` 才封装 JSON）外，全部命令默认向 `stdout` 输出单行紧凑 JSON（含 `"ok":true`，保留空数组 `[]` 与 `0`/`false` 零值键）；严禁添加 ANSI 彩色装饰、ASCII 美化表格或阻塞式 `stdin` 确认提示（高危动作统一要求显式 `--yes` / `--force` / `--offer`，缺失返退出码 `5`）。
2. **`16 KiB` 边界安全截断与 `--fields` 投影**：单次 `stdout` 输出经 `cli/internal/output/` 硬限制在 **`16 KiB`** 以内，超限时按条目或完整 UTF-8 行边界截断并附 `"truncated":true`、`next_cursor` 与 `next_command`；全局支持 `--fields` 点路径投影（在 `ello api` 中与 `--jq` 互斥）。
3. **7 档语义退出码（`0..6`）+ 14 字段扁平 RFC 9457 `stderr`**：
   - 所有失败统一向 `stderr` 输出与 `ello-server` 同构的单行顶层扁平 RFC 9457 `ProblemDetail` JSON（无外层 `error` 嵌套，收敛至 35 个 `domain.reason` 错误码，必含 `origin`、`retryable`，优先从响应体并兜底从 `X-Trace-ID` / `X-Request-ID` / `Retry-After` 头提取关联元数据，并附加 `guidance` 与 `next_actions`）；
   - 7 档退出码：**`0` (`ExitOK`)** 成功或 `--dry-run` 通过；**`1` (`ExitRuntime`)** 不可重试内部错误（`500`）、`session.run_cancelled`、`ello doctor` 检出异常、`terminal run|wait --wait-exit` 子命令非零退出；**`2` (`ExitValidation`)** HTTP `400/405/413/415/422`、未知子命令或标志、路径/输入语法拦截、`--fields`/`--jq` 语法错、`harness.context_overflow`；**`3` (`ExitAuth`)** HTTP `401/403`、`auth.*`（含 `auth.host_token_required`）、策略/路径越界、上游凭据错误；**`4` (`ExitNotFound`)** HTTP `404` 及本地 Schema/Skill/文件未找到；**`5` (`ExitConflict`)** HTTP `409`（乐观锁、资源忙、幂等冲突、已决议）或缺少 `--yes`/`--offer`；**`6` (`ExitRetryable`)** 非 409 可重试故障（`429/502/503/504`、守护进程不可达、超时、`session.stop_unknown`）。
4. **不可信输入纵深防御 + `--dry-run` + `--idempotency-key`**：发请求或落盘前本地拦截 `..`、ASCII 控制字符、资源 ID 含 `?`/`#`/`%`、Windows 扩展前缀（`\\?\`/`\\.\`）、盘符相对路径、NTFS ADS、尾点/尾空格、保留设备名（`CON`/`NUL` 等）及软链/NTFS Junction（退出码 `2`）；写删命令统一支持 `--dry-run` 零网络预演与 `--idempotency-key` 幂等头透传。
5. **单一 `/v1/` 双身份通道与 Fail-Closed Agent Run 隔离**：宿主机终端从 `$ELLO_DATA_DIR/run/server.json` 发现本机地址并读取 `0600` `api.token`（远端地址强制显式传 `--token` / `ELLO_API_TOKEN`）；**只要环境出现任意 Agent Run 标记**（`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE`、`ELLO_ACP_SESSION_ENV_DIR`），立即锁定仅连本机回环/UDS，**严禁静默回退读宿主机 `api.token`**，并对 `logs`、`token`、`devices`、`events watch`、`bot delete`、`github policy`、`session list|new|send|stream|stop` 本地直接拦截返回退出码 `3` + `auth.host_token_required`。
6. **子命令退出码忠实透传与未知命令硬拦截**：`terminal run|wait --wait-exit` 在 `command_ok:false` 或 `exit_code != 0` 时输出完整 JSON 并返回退出码 `1`；`enforceStrictSubcommandGroups` 对未注册子命令一律返回退出码 `2`（`common.invalid_request`）。
7. **离线自省、离线日志排障与 300ms 能力门控**：`ello schema` 与 `ello skills` 断网可用；`ello skills get` 按本地身份与最多 1 次 `<= 300ms` 的 `/healthz` `desktop_online` 探针（超时静默回退 `false`）裁剪 `<!-- capability: ... -->` 条件块；`ello logs` 离线直读 `$ELLO_HOME/logs/`（或 `ELLO_LOG_DIR`）下的 `ello-server.jsonl`、`ello-error.jsonl` 及 `.gz` 归档。

---

## 3. 本地验证门禁

- 遵循三段式 import 分组（标准库 > 第三方 > `github.com/LunaY77/ello`）与 `gofumpt`；提交前在当前平台与 `GOOS=windows GOARCH=amd64` 下通过 `bash server/script/check_arch.sh`、`cd cli && golangci-lint run ./...` 与 `cd cli && CGO_ENABLED=0 go test -race -count=1 ./...`（测试绑定 `127.0.0.1:0`，零固定 `time.Sleep`，不触碰宿主机 `~/.ello`）。
- 涉及命令签名、认证边界或流消费改动时，必须编译真实 `ello-server` 与 `ello` 在隔离临时 `ELLO_HOME` 下跑通 `server/tests/live/` 的 L1 实测并确认精确 PID 清场。
