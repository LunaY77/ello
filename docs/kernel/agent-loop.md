# Agent 执行循环、运行守护与多模型 Provider 层

本篇阐述领域无关内核包 `server/pkg/agent/{loop,provider,tool}/` 的确定性 ReAct 状态机、`LoopGuard` 死循环熔断、官方三大模型 SDK 流式适配、双预算退避重试，以及 `ToolCall` 与 `ToolMessage` 1:1 强配对不变量。该层严禁导入任何 `server/biz/**` 业务包。关联阅读：[17 个原生工具与沙箱](builtin-tools.md) · [JSONL v4 日志与上下文压缩](journal-and-compaction.md) · [运行时回调、MCP 与 Skills](runtime-and-extensions.md) · [多引擎执行协议](../backend/harness-protocols.md)。

---

## 1. 领域无关装配模型（`loop.Config` & `loop.RunState`）

为了使 Agent 执行内核在不启动 SQLite、Hertz 或文件监听器的前提下即可毫秒级独立编译与测试，`server/pkg/agent/loop/` 不读取任何全局配置或进程环境变量，所有能力均通过 `loop.NewEngine(cfg)` 显式注入：

| 装配维度 | `loop.Config` 字段 | 类型与默认值 | 职责边界 |
| :--- | :--- | :--- | :--- |
| **模型与生成参数** | `Provider`、`Model`、`MaxOutputTokens`、`Temperature`、`TopP`、`ReasoningEffort` | `agent.Provider`（必填） | 统一屏蔽 OpenAI / Anthropic / Gemini 协议差异，透传推理强度档位 |
| **提示词缓存亲和** | `PromptCacheKey`、`CacheControl` | `string` / `*agent.CacheControl` | 向 OpenAI 传递粘性路由缓存键，向 Anthropic 标记系统提示与历史缓存断点 |
| **工具与权限门禁** | `Tools`、`Approval`、`WorkDir`、`MaxParallelRead` | `*tool.Registry` / `agent.ApprovalHook` / 默认并发读 `8` | 管理已注册工具集合、单路径写互斥与外部人工审批挂起钩子 |
| **上下文预算器** | `Compactor` | `*compaction.Compactor`（可选） | 每轮请求前执行双水位裁剪与摘要压缩，并在上游报溢出时执行被动压缩 |
| **流式重试策略** | `Retry` | `provider.RetryPolicy`（默认 `5` / `3` 次） | 区分“首帧前请求失败”与“流输出中途断连”两套独立退避预算 |
| **运行安全上限** | `Guard` | `loop.GuardConfig`（默认最多 `50` 轮） | 限制单次 Run 最大轮次、总 Token 预算、总超时，并检测重复调用与乒乓死循环 |

运行期可变状态全部封装在单次调用传入的 `*loop.RunState` 中：
- 维护系统消息 `System`、完整对话历史 `History`、累计 `UsageTotals`、单调递增事件序号 `Sequence` 与线程安全的转向指令队列 `Steer`；
- 外部协程可在运行途中随时向 `state.Steer` 推入用户补充转向消息，状态机在下一轮模型请求前通过 `deliverSteer` 原子排空并追加为新 `user` 消息，无需强杀重建整个循环。

---

## 2. ReAct 确定性状态机与异常自愈流转

多步工具调用在真实生产环境中常面临四类故障：**流中途网络闪断、请求触碰模型上下文窗口上限、`max_output_tokens` 截断导致工具 JSON 残缺、模型只输出推理过程而漏掉正文与工具调用**。`Engine.Run(ctx, state, userInput)` 用确定性状态机逐一兜底：

```mermaid
stateDiagram-v2
    [*] --> TurnCheck : "Engine.Run(ctx, state, userInput)"
    TurnCheck --> Cancelled : "ctx 已取消 -> ErrKindCancelled"
    TurnCheck --> LimitTripped : "超出 MaxTurns / MaxTokens / Timeout"
    TurnCheck --> PreCompact : "排空 state.Steer 转向队列"

    PreCompact --> StreamModel : "Compactor.MaybeCompact (未超限 / 已裁剪 / 已压缩)"
    PreCompact --> LoopTripped : "连续压缩无实质工具进展 -> ErrKindLoopDetected"

    StreamModel --> ReactiveCompact : "上游返回 ErrKindContextOverflow (<= 2 次)"
    ReactiveCompact --> StreamModel : "被动摘要压缩成功 -> 重建视图重发"
    StreamModel --> Failed : "不可重试错误 或 双预算耗尽"

    StreamModel --> TruncatedToolRecovery : "StopReason == max_output_tokens 且工具 JSON 残缺"
    TruncatedToolRecovery --> TurnCheck : "丢弃残缺帧 + 注入 <system-reminder> 分块提示 (<= 2 次)"
    TruncatedToolRecovery --> Failed : "超过 2 次仍截断 -> ErrKindIncompleteResponse"

    StreamModel --> DispatchTools : "模型产出合法 ToolCalls"
    DispatchTools --> LoopTripped : "LoopGuard 判定 Trip (重复>=5 / 连败>=7 / 乒乓未解)"
    DispatchTools --> TurnCheck : "1:1 写入 Tool 结果 (+ 可选 LoopGuard Nudge 纠偏提醒)"

    StreamModel --> AutoContinue : "无工具调用，但命中截断续写(<=2) / 纯推理空输出重试(<=1) / 新 Steer 到达"
    AutoContinue --> TurnCheck : "追加提醒或排空 Steer 进入下一轮"

    StreamModel --> Completed : "无工具调用且正常结束 (StopReason == end_turn)"
    Completed --> [*]
    Failed --> [*]
    Cancelled --> [*]
    LimitTripped --> [*]
    LoopTripped --> [*]
```

### 2.1 单轮核心自愈不变量

1. **残缺工具参数绝不入库**：当 `StopReason == agent.StopReasonMaxOutputTokens` 且任一 `ToolCall.Arguments` 无法反序列化为非空 JSON 对象时，状态机**不将该残缺 `assistant` 消息写入 `state.History`**，而是直接注入 `<system-reminder>` 要求模型缩小单次修改粒度重试（上限 `maxIncompleteContinuations = 2`），从根源避免非法参数污染后续轮次。
2. **被动压缩（Reactive Compaction）**：即便前置本地 Token 估算未达阈值，只要上游厂商实际返回 `ErrKindContextOverflow`，引擎立即触发最多 `maxReactiveCompactions = 2` 次紧急压缩并原地重发当前轮请求，对调用方完全透明。
3. **纯推理空包纠偏**：部分推理模型偶发只产出 `Reasoning` 思考块而未输出任何正文或工具调用；状态机自动给予 `maxEmptyReasoningRetries = 1` 次系统提醒促使其给出明确结论或下一步工具动作。

### 2.2 `LoopGuard` 死循环与空转熔断真值表（`server/pkg/agent/loop/`）

`LoopGuard` 对每轮工具调用按 `(tool_name, canonical_json_args)` 计算与空白符/键顺序无关的规范化指纹 `CanonicalCallFingerprint`，分 **`nudge`（注入 `<system-reminder>` 纠偏提示）** 与 **`trip`（立即报错终止运行，保护配额）** 两档确定性拦截：

| 检测维度 | `GuardConfig` 字段 | 默认 `nudge` 阈值 | 默认 `trip` 阈值 | 触发条件与工程语义 |
| :--- | :--- | :---: | :---: | :--- |
| **最大轮次 / Token / 时长** | `MaxTurns` / `MaxTokens` / `Timeout` | — | `50` 轮 / 按需配置 | 防止无人值守任务无限消耗模型配额 |
| **完全相同工具重复调用** | `RepeatWarn` / `RepeatStop` | 连续 **`3`** 轮 | 连续 **`5`** 轮 | 连续多轮发起指纹完全一致的工具批次（如反复读同一文件同一行） |
| **连续全败工具轮次** | `FailWarn` / `FailStop` | 连续 **`4`** 轮 | 连续 **`7`** 轮 | 整轮所有工具结果均为 `OutcomeFailed` 且模型盲目重试未改策略 |
| **`A <-> B` 乒乓振荡** | `PingPongCycles` | **`3`** 个完整周期（6 轮） | **`4`** 个周期（提醒后未收敛） | 最近 16 轮指纹窗口呈现严格 `A, B, A, B, A, B` 交替往复 |
| **压缩空转停滞** | `CompactionMinProgress` | — | 两次压缩间隔 **`< 3`** 轮工具进展 | 提示词本身过大导致“刚压缩完不到 3 轮又触发压缩”的死循环 |

### 2.3 全部 14 种强类型循环事件（`loop.EventKind`）

`Engine` 通过同步回调 `EventSink` 按单调递增 `Sequence` 输出 14 类事件，由上层 `NativeAdapter` 实时映射为单会话 SSE 帧与 JSONL v4 记录：

| 事件分类 | `EventKind` 常量 | 关键载荷字段 | 触发时机 |
| :--- | :--- | :--- | :--- |
| **模型流** | `model.delta` | `TextDelta`、`ThinkingDelta` | 收到模型可见正文或推理思考流式分片（后台摘要器调用静默不发射） |
| **模型流** | `model.completed` | `Turn` | 单轮模型流式响应完整收齐 |
| **模型流** | `model.retrying` | `RetryAttempt`、`RetryDelay`、`Err` | 瞬时故障命中退避预算，准备等待后重发 |
| **工具与审批** | `tool.called` | `ToolCall`、`ToolDisplay` | 工具开始调度，携带前端可读标题与参数摘要 |
| **工具与审批** | `tool.finished` | `ToolCall`、`ToolResult`、`ToolSummary` | 工具执行、拒绝或超时结算完毕 |
| **工具与审批** | `approval.requested` | `ApprovalRequest` | 命中需确认策略，进入 `ApprovalHook` 挂起等待决议 |
| **工具与审批** | `approval.resolved` | `ApprovalRequest`、`ApprovalDecision` | 收到放行、改参放行或拒绝决议 |
| **上下文与守护** | `compaction.started` | `CompactionKind`（`reactive` 等） | 启动紧急或显式上下文摘要压缩 |
| **上下文与守护** | `context.pruned` | `TokensBefore`、`TokensAfter`、`PrunedCount` | 完成阶段一确定性旧工具输出批量裁剪 |
| **上下文与守护** | `context.compacted` | `CompactionKind`、`TokensBefore`、`TokensAfter` | 完成阶段二结构化摘要检查点替换 |
| **上下文与守护** | `compaction.failed` | `CompactionKind`、`Err` | 摘要压缩失败（自动压缩失败不中断主流程，满 3 次自动熔断） |
| **上下文与守护** | `loop.nudge` | `Reason` | `LoopGuard` 触发 L1 软提醒并向上下文注入纠偏指令 |
| **运行终态** | `run.completed` / `run.failed` | `Result` / `Err` | 整个 ReAct 运行正常收官或因异常/取消/熔断退出 |

---

## 3. 工具批次调度与 1:1 强配对不变量（`server/pkg/agent/tool/`）

OpenAI、Anthropic 与 Gemini 协议均强制要求：**一条 `assistant` 消息中发出的每一个 `ToolCall.ID`，后续历史中必须紧跟且仅紧跟一条对应的 `tool` 结果消息**；一旦因中途取消、超时或其中某个工具报错而漏写配对结果，整个会话后续所有模型请求都会永久报 `400 Bad Request` 损坏。

`tool.Round` 与 `tool.Scheduler` 通过两层机制彻底锁死该不变量：

```mermaid
sequenceDiagram
    autonumber
    participant Engine as "loop.Engine"
    participant Round as "tool.Round (1:1 配对容器)"
    participant Sched as "tool.Scheduler"
    participant Pool as "gopool.CtxGo (readSem <= 8)"
    participant Hook as "agent.ApprovalHook"

    Engine->>Round: "NewRound(calls) 复制原始调用顺序"
    Engine->>Sched: "Run(ctx, round, hooks)"
    Sched->>Sched: "partitionBatches：相邻只读安全工具合批 / 有副作用工具独立成单条屏障"

    loop 按批次顺序推进
        alt 只读并发批次 (len > 1)
            Sched->>Pool: "并发派发 (受 readSem 信号量限流)"
            Pool->>Hook: "可选审批校验"
            Pool->>Round: "Settle(call, msg)"
        else 有副作用或非并发工具 (单条串行屏障)
            Note over Sched: 等待前序只读批次 wg.Wait() 全部落定
            Sched->>Hook: "Approve(ctx, req) -> Allow / Modify / Deny"
            Sched->>Sched: "若实现 PathTargeter 则获取规范路径级互斥锁"
            Sched->>Round: "执行带 Timeout 的 Execute -> Settle(call, msg)"
        end
    end

    Engine->>Round: "round.Results()"
    Note over Round: 按原始 Calls 顺序输出；任何因 ctx 取消未 Settle 的调用自动补齐 ErrKindCancelled 失败消息
    Round-->>Engine: "返回严格等长、顺序 1:1 对齐的 []agent.Message"
```

- **三态工具结果语义（`agent.ToolOutcome`）**：
  - `OutcomeSuccess`：工具正常返回；
  - `OutcomeRetry`：工具名不存在或参数未通过 JSON Schema 校验（如缺必填项、含未声明额外字段、数值越界），自动附加 `"Fix the errors and try again."` 引导模型下一轮自纠错；
  - `OutcomeFailed`：审批被拒、路径越界、命令非零退出、超时（`ErrKindToolTimeout`）或运行取消（`ErrKindCancelled`），错误详情作为普通 `tool` 消息交还模型决策，不直接击穿会话历史结构。

---

## 4. 多模型官方 SDK 适配与双预算退避重试（`server/pkg/agent/provider/`）

### 4.1 三大官方一等 SDK 直连矩阵

`server/pkg/agent/provider/` 直接封装上游官方 Go SDK，关闭 SDK 内部隐式黑盒重试，统一将流式分片归一为 `agent.StreamDelta`：

| 适配器实现 | 官方 Go SDK | 关键协议细节 |
| :--- | :--- | :--- |
| **OpenAI Chat & Responses** | `github.com/openai/openai-go/v3` | 同时支持传统 `Chat Completions` 与 `Responses API`；完整透传 `ReasoningEffort`、多工具增量索引拼接与 `PromptCacheKey` |
| **Anthropic Messages** | `github.com/anthropics/anthropic-sdk-go/v2` | 支持流式 `Extended Thinking` 思考块、工具参数流式 `input_json_delta` 组装及显式 `CacheControl`（`ephemeral`）断点 |
| **Google Gemini** | `google.golang.org/genai` | 支持 Gemini 流式生成、多模态图片 `ContentPart` 输入与函数调用映射 |
| **离线测试桩（`ScriptedProvider`）** | 纯内存确定性状态机 | 在单测与集成测试中按剧本精确回放流式分片、工具调用、中途断流与限流错误，零网络开销 |

### 4.2 双预算指数退避与脱敏错误分类

流式请求在“尚未吐出任何有效字节前报错”与“已向前端推出一半文字后断流”具有截然不同的重试风险。`provider.CollectStreamWithRetry` 维护两套独立计数器：

| 参数 / 行为 | 默认生产值 | 工程规则 |
| :--- | :--- | :--- |
| `RequestMaxRetries` | **`5` 次** | 尚未收到任何 `TextDelta / ThinkingDelta / ToolCallDelta` 前遇到可重试错误（`408 / 409 / 429 / 5xx` 或网络超时）时的最大重试次数 |
| `StreamMaxRetries` | **`3` 次** | 流已经吐出有效分片后意外断开（含无完成信号提前关流 `ErrKindIncompleteResponse`）时的最大重试次数 |
| `BaseDelay` / `MaxDelay` | **`500ms`** / **`75s`** | 退避计算公式 `min(MaxDelay, BaseDelay * 2^(attempt-1)) * Jitter`，其中 `Jitter` 由 `crypto/rand` 在 `[0.5, 1.0]` 均匀采样防惊群 |
| `Retry-After` 优先 | 解析 `Retry-After-Ms` 与 `Retry-After` | 若上游返回明确退避时长且 `<= MaxDelay`，严格按上游指定时长等待；若上游要求等待超过 `MaxDelay`（如配额耗尽锁数小时），立即放弃重试直接报错，绝不无限挂死协程 |
| `ClassifyError` 强制脱敏 | `eventbus.SecretRedactor` | 所有上游 SDK 原始报错文本在封装进 `*agent.RuntimeError` 前强制剥离 API Key、Bearer Token 与调用方额外传入密钥，且清空底层 `Cause` 引用，杜绝原始请求头中的密钥随异常冒泡泄漏 |

```mermaid
flowchart TD
    Call["发起 Provider.Stream(ctx, req)"] --> Chunk{"报错前是否已收到\n有效内容/工具分片?"}
    Chunk -- "无异常且收到 Done" --> Success["组装完整 StreamTurn 返回"]
    Chunk -- "出错: ClassifyError 脱敏分类" --> Kind{"错误类别判定"}

    Kind -- "ErrKindAuth (401/403)\n或 4xx 参数非法 / ctx 取消" --> Abort["立即终止返回脱敏 RuntimeError"]
    Kind -- "ErrKindContextOverflow\n(400/413/422 匹配窗口溢出特征)" --> Overflow["不走网络重试 -> 交上层 loop 触发被动压缩"]
    Kind -- "429 / 408 / 409 / 5xx /\n网络超时 / 提前断流" --> PickBudget{"选择对应阶段预算\n未出流 <= 5 次 | 已出流 <= 3 次"}

    PickBudget -- "预算已耗尽 或 Retry-After > 75s" --> Abort
    PickBudget -- "预算充足" --> Backoff["发射 model.retrying 事件\n按 Retry-After 或 [0.5,1.0] 抖动指数退避"]
    Backoff --> Call
```
