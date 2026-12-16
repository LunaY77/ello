# Agent 执行循环与多模型 Provider 层

> **Agent 速查卡**
> - **源码入口**：`server/pkg/agent/`（`agent.go`、`errors.go`）、`loop/`（`react.go`、`state.go`、`event.go`、`guard.go`）、`provider/`（`openai.go`、`openai_responses.go`、`anthropic.go`、`gemini.go`、`profile.go`、`retry.go`、`errors.go`、`scripted.go`）、`tool/`（`scheduler.go`、`registry.go`、`tool.go`、`file_state.go`）
> - **核心职责**：以领域无关的纯 Go 工具箱驱动单次 Agent 的 ReAct 循环（输入接入 → 上下文裁剪与压缩 → 多模型流式调用与重试 → 工具并发/串行调度 → 结构化事件输出），绝不依赖任何 `server/biz/**` 业务包
> - **不可违反的边界**：`server/pkg/agent/**` 严禁 import `server/biz/**`（由 `.golangci.yml` `depguard` 强阻断）；禁止引入外部黑盒 Agent 框架（如 `cloudwego/eino`）；无论工具成功、失败、被审批拒绝或中途取消，历史消息中绝不允许残留未配对的 `ToolCall`
> - **相关文档**：[17 个内置工具参考](./builtin-tools.md) · [会话存储、上下文与记忆](./session-context-and-memory.md) · [运行时、MCP 与扩展](./runtime-and-extensions.md)
> - **验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./pkg/agent/...`

---

## 1. 领域无关装配结构（`loop.Config` & `loop.Engine`）

`server/pkg/agent/` 完全不读取全局环境变量、本地路径或控制面数据库；所有外部依赖均通过结构体与接口在构造 `loop.NewEngine(cfg)` 时显式注入：

| 配置维度 | 对应字段（`loop.Config`） | 职责说明 |
| :--- | :--- | :--- |
| **模型与推理参数** | `Provider`、`Model`、`MaxOutputTokens`、`Temperature`、`TopP`、`ReasoningEffort`、`PromptCacheKey`、`CacheControl` | 屏蔽 OpenAI / Anthropic / Gemini SDK 差异，透传推理力度与提示词缓存键 |
| **工具与审批** | `Tools`（`*tool.Registry`）、`Approval`（`agent.ApprovalHook`）、`WorkDir`、`MaxParallelRead` | 统一注册工具并接入业务侧审批回调（无循环依赖） |
| **上下文压缩** | `Compactor`（`*compaction.Compactor`） | 每轮请求前按 Token 预算裁剪与摘要，并在上下文溢出时触发被动压缩 |
| **重试与运行守护** | `Retry`（`provider.RetryPolicy`）、`Guard`（`loop.GuardConfig`） | 控制首帧前/流中途独立重试预算以及 `MaxTurns` / `MaxTokens` 安全上限 |

---

## 2. ReAct 执行循环与工具调度流程

`Engine.Run(ctx, state, userInput)` 驱动确定性的状态机循环：

1. **输入与状态检查**：检查 `ctx` 取消信号、`GuardConfig` 轮次与 Token 上限；记录用户本轮输入并通知 `RunState`；
2. **前置上下文预算检查**：调用 `Compactor` 检查当前上下文是否超过阈值，先裁剪过长工具输出，仍超限时自动摘要压缩；
3. **流式模型请求与自愈**：调用 `Provider.Stream(...)` 获取流式增量（文本、思考过程、工具调用与用量）：
   - 瞬时网络/限流故障由 `provider.RetryPolicy` 分类并按双预算退避重试；
   - 上游返回上下文溢出错误时，自动触发被动压缩（最多 `maxReactiveCompactions = 2` 次）后重发；
   - 遇到截断未完成响应或空推理输出时，在有限次上限（`maxIncompleteContinuations = 2`、`maxEmptyReasoningRetries = 1`）内自动续接；
4. **工具分批执行与强配对保障**：当模型返回 `ToolCall` 时，交由 `tool.Scheduler` 执行：
   - 连续只读且并发安全的工具合并为并发批次，使用 `bytedance/gopkg/util/gopool` 的 `gopool.CtxGo` 并行执行（默认最大并行度 `defaultMaxConcurrentReads = 8`）；
   - 遇到写文件、修改记忆、执行 Shell 或有副作用的工具时，先等待前一批只读完成，再单条串行执行；
   - `tool.Round` 保证按原始调用顺序产出全部配对的 `tool` 消息——即使中途取消或报错，未结算调用也会由 `Round.Results()` 自动补齐失败/取消消息，绝不产生悬空调用；
5. **终止判定**：当本轮无工具调用时结束循环并返回 `*loop.Result`。

```mermaid
sequenceDiagram
    autonumber
    participant Caller as "biz/service/harness (NativeAdapter)"
    participant Engine as "pkg/agent/loop.Engine"
    participant Comp as "pkg/agent/compaction"
    participant Prov as "pkg/agent/provider (OpenAI / Anthropic / Gemini)"
    participant Sched as "pkg/agent/tool.Scheduler"
    participant Hook as "agent.ApprovalHook (Permission + Inbox)"

    Caller->>Engine: "Run(ctx, state, userInput)"
    Engine->>Comp: "检查 Token 预算 (裁剪 / 自动压缩)"
    Comp-->>Engine: "返回请求视图"
    Engine->>Prov: "Stream(ctx, req) + RetryPolicy 双预算保护"
    loop 流式增量
        Prov-->>Engine: "TextDelta / ThinkingDelta / ToolCallDelta"
        Engine-->>Caller: "emit(loop.Event)"
    end
    Prov-->>Engine: "ResponseDone (output + usage)"

    alt 模型返回工具调用
        Engine->>Sched: "ExecuteRound(ctx, calls)"
        loop 相邻只读并发(gopool.CtxGo) / 写操作串行
            opt 配置了 ApprovalHook
                Sched->>Hook: "校验权限 / 必要时挂起 Inbox 等待决议"
                Hook-->>Sched: "放行或返回拒绝消息"
            end
            Sched->>Sched: "执行 tool.Call() 或提交后台任务"
        end
        Sched-->>Engine: "Round.Results() (严格 1:1 配对)"
        Note over Engine: 追加全部 tool 消息，进入下一轮
    else 无工具调用
        Engine-->>Caller: "返回 *loop.Result"
    end
```

---

## 3. 多模型 Provider 层与官方一等 SDK

`server/pkg/agent/provider/` 直接封装三大官方一等 Go SDK，不经过黑盒中间框架：

| Provider 文件 | 底层官方 SDK | 核心能力 |
| :--- | :--- | :--- |
| `openai.go`、`openai_responses.go` | `github.com/openai/openai-go/v3` | 同时支持 OpenAI Chat Completions 与无状态 Responses API，保留推理力度、工具定义与 Prompt Cache 键 |
| `anthropic.go` | `github.com/anthropics/anthropic-sdk-go/v2` | 原生支持 Anthropic Messages 流式输出、Extended Thinking 与 Cache Control 块 |
| `gemini.go` | `google.golang.org/genai` | 原生支持 Google Gemini 流式对话、工具调用与多模态输入 |
| `scripted.go` | 内存可控桩 | 供离线单元测试与集成测试确定性回放文本、工具调用与异常序列，零外部费用 |

---

## 4. 双预算重试与错误分类（`provider/retry.go`、`provider/errors.go`）

所有上游 SDK 默认关闭重复重试，统一由 `provider.RetryPolicy` 管理：

- **两类独立重试预算**：区分“未收到任何流式分片前失败（`RequestMaxRetries`）”与“已收到部分流式输出后中途断连（`StreamMaxRetries`）”，配合 `MaxDelay` 上限控制。
- **尊重上游 `Retry-After`**：当服务端返回 `Retry-After` / `Retry-After-Ms` 且不超过 `MaxDelay` 时按建议退避；超出上限时直接报错不无限挂起。
- **错误归一分类（`agent.Error`）**：将各厂商错误映射为统一错误类别（认证失败、限流、超时、上下文溢出、取消、工具错误、配置错误等），便于上层决定重试、触发被动压缩或向用户展示清晰提示。

```mermaid
flowchart TD
    Err["Provider 返回错误"] --> Classify["分类错误类型"]
    Classify -->|"认证失败 / 参数非法"| Fail["立即失败 (不重试)"]
    Classify -->|"上下文溢出"| Reactive["触发被动压缩 (最多 2 次) -> 重发"]
    Classify -->|"408 / 409 / 429 / 5xx / 网络中断"| Budget{"是否还有对应阶段重试预算\n且退避 <= MaxDelay?"}
    Budget -->|"是"| Wait["发出重试事件 -> 指数退避加抖动 -> 重发"]
    Budget -->|"否"| Fail
```
