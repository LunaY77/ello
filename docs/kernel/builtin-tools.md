# Agent 17 个内置工具参考

> **Agent 速查卡**
> - **源码入口**：`server/pkg/agent/builtin/`（`register.go`、`fs_*.go`、`diff.go`、`shell*.go`、`callbacks*.go`）、`server/pkg/agent/tool/`（`tool.go`、`registry.go`、`scheduler.go`、`file_state.go`、`schema.go`）与 `server/pkg/agent/internal/{pathguard,envguard,netpolicy}/`
> - **核心职责**：提供全部 **17 个**领域无关内置工具（文件读写检索、Shell 执行、持久化记忆、计划更新、Skill 加载、子代理派生、后台任务控制与联网搜索），由 `builtin.RegisterAll(reg, deps)` 统一装配
> - **不可违反的边界**：覆盖或编辑已存在文件前必须通过 `tool.FileState` 先读后改校验；路径参数经 `pkg/agent/internal/pathguard`（含 `os.Root` 与跨平台 Reparse Point / NTFS Junction 守卫）防目录逃逸；只读并发安全工具进入 `gopool.CtxGo` 并发批，写与副作用工具严格串行
> - **相关文档**：[Agent 执行循环与模型层](./agent-loop.md) · [会话存储、上下文与记忆](./session-context-and-memory.md) · [运行时、MCP 与扩展](./runtime-and-extensions.md)
> - **验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./pkg/agent/builtin/... ./pkg/agent/tool/...`

---

## 1. 全部 17 个内置工具总览矩阵

清单与 `server/pkg/agent/builtin/register.go` 的 `RegisterAll` 严格一致：

| # | 工具名 | 源码文件 | 分组 | 执行并发特性 | 核心职责 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 1 | `read` | `fs_read.go` | 文件与检索 | 只读并发 | 按行号读取文本文件，或读取受支持图片内容，并登记 `FileState` |
| 2 | `write` | `fs_write.go` | 文件与检索 | 串行写 | 新建文件（自动建父目录）或覆盖已读取过的文件，产出结构化 Diff |
| 3 | `edit` | `fs_edit.go`、`fs_edit_match.go` | 文件与检索 | 串行写 | 基于 `FileState` 校验执行精确文本替换（支持 CRLF 兼容与单次/全局替换） |
| 4 | `glob` | `fs_glob.go` | 文件与检索 | 只读并发 | 按模式搜索工作区文件路径，遵循忽略规则并限制返回条数 |
| 5 | `grep` | `fs_grep.go`、`fs_grep_pure.go` | 文件与检索 | 只读并发 | 优先调用 `rg`、无 `rg` 时降级纯 Go 实现全文正则/字面量搜索 |
| 6 | `bash` | `shell.go`、`shell_manager.go` | Shell 执行 | 串行 / 后台 | 清洗敏感环境后在独立进程组 / Job Object 下执行命令，支持转后台运行 |
| 7 | `bash_output` | `shell.go`、`shell_output.go` | Shell 执行 | 串行 | 读取后台 Shell 增量输出，支持向 stdin 写入与关闭 EOF |
| 8 | `memory_read` | `callbacks.go` | 持久化记忆 | 只读并发 | 通过注入的 `MemoryStore` 列出可见主题摘要或读取指定主题全文 |
| 9 | `memory_write` | `callbacks.go` | 持久化记忆 | 串行写 | 凭可选 `expected_revision` 乐观锁创建或更新主题记忆 |
| 10 | `memory_delete` | `callbacks.go` | 持久化记忆 | 串行写 | 凭 `expected_revision` 删除指定主题记忆 |
| 11 | `plan_update` | `callbacks_plan_skill.go` | 计划与技能 | 串行写 | 通过 `PlanStore` 回调更新当前任务执行清单与各步骤状态 |
| 12 | `skill` | `callbacks_plan_skill.go` | 计划与技能 | 只读并发 | 通过 `SkillProvider` 实时加载指定技能的 `SKILL.md` 正文与基准目录 |
| 13 | `spawn_subagent` | `callbacks_runtime.go` | 子代理与后台 | 串行 | 通过 `SubagentRunner` 派生受深度上限约束的子代理任务 |
| 14 | `task_status` | `callbacks_runtime.go` | 子代理与后台 | 只读并发 | 非阻塞查询当前归属后台任务的运行状态 |
| 15 | `task_wait` | `callbacks_runtime.go` | 子代理与后台 | 只读并发 | 等待指定后台任务到达终态并读取摘要结果 |
| 16 | `task_cancel` | `callbacks_runtime.go` | 子代理与后台 | 串行写 | 请求取消后台任务并回收其关联子进程树 |
| 17 | `web_search` | `callbacks_runtime.go` | 联网检索 | 只读并发 | 经 `netguard.OutboundPolicy` 校验后调用 `WebSearcher` 执行实时联网搜索 |

> 若某个可选回调依赖（如 `Memory`、`Plan`、`Skills`、`SubagentRunner`、`Tasks`、`WebSearcher`）未注入（为 `nil`），调用对应工具时会返回清晰的结构化工具错误，绝不发生空指针 `panic`。

---

## 2. 工具调度管线与安全护栏

```mermaid
flowchart TD
    Calls["单轮 assistant 工具调用集合"] --> Batch["tool.Scheduler 分批\n连续只读并发(gopool.CtxGo) / 写操作串行"]
    Batch --> Schema{"工具已注册且 JSON 参数\n符合 Schema?"}
    Schema -- "否" --> Retry["返回可自纠错的 retry 工具消息"]
    Schema -- "是" --> Hook{"配置了 agent.ApprovalHook?"}
    Hook -- "拒绝 / L3 硬阻断" --> Denied["直接写入拒绝消息 (不执行工具)"]
    Hook -- "放行" --> Guard["内部护栏校验\n(pathguard / envguard / netpolicy / FileState)"]
    Guard --> Exec["执行 tool.Call(ctx, args)"]
    Exec -- "成功" --> Ok["输出模型文本 + 结构化元数据"]
    Exec -- "失败 / 超时" --> Err["包装为 failed 工具消息交还模型决策"]
```

### 四项核心安全不变量

1. **先读后改（`tool.FileState`）**：`read`、`write`、`edit` 共享会话级 `FileState`。对已存在文件执行 `write` 或 `edit` 前，强制核验该文件已被当前 Agent 读取且磁盘修改时间未发生变化，防止覆盖外部最新改动。
2. **跨平台路径沙箱（`pkg/agent/internal/pathguard/`）**：
   - 结合 Go 1.25 `os.Root` 限制文件访问严格留在 `WorkDir` 内；
   - 剥离 Windows 扩展前缀（`\\?\` / `\\.\` / `\\?\UNC\`），拒绝驱动器相对路径、根相对路径、NTFS ADS、尾部点/空格与 Windows 保留设备名；
   - 通过 `os.Lstat` 与平台特定 Reparse Point 检测阻断符号链接与 NTFS Directory Junction 逃逸。
3. **子进程环境清洗与输出截断（`pkg/agent/internal/envguard/`、`shell_output.go`）**：执行 Shell 前自动剥离敏感凭据环境变量；stdout/stderr 输出实施头尾保留的有界截断，防止单条巨型输出打爆上下文窗口或内存。
4. **外联策略防护（`pkg/agent/internal/netpolicy/` + `pkg/netguard/`）**：联网搜索等外联工具统一受出站 URL 策略检查，阻断私网/回环 SSRF、明文公网泄露与 URL 走私。
