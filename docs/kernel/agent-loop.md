# Agent 执行循环、运行守护与多模型 Provider 层

本篇剖析领域无关内核 `server/pkg/agent/{loop,provider,tool}/` 的 ReAct 状态机、重复失败死循环护栏、只读并发与写串行工具调度器，以及 OpenAI / Anthropic / Gemini 三大官方 Go SDK 流式适配与双预算退避重试机制。该层由 `depguard` 强制保持对 `server/biz/**` 零业务依赖。关联阅读：[17 个基础工具与安全沙箱](builtin-tools.md) · [轨迹日志与上下文压缩](journal-and-compaction.md) · [运行时回调、MCP 与多级 Skills](runtime-and-extensions.md) · [多引擎执行协议](../backend/harness-protocols.md)。

---

## 1. 底层工程问题与无全局状态装配

长程多步工具调用在真实网络与大模型环境下会频繁遇到五类硬故障：
1. **流式输出半途断连**：首包前遇到 `429/503` 与已经吐出一半文本后 TCP 闪断，两者的重试风险与预算完全不同；
2. **残缺工具 JSON 污染历史**：模型因触碰 `max_output_tokens` 在输出工具参数中途截断，若将该残缺 `assistant` 消息写入历史，下一轮请求会立即触发上游 `400` 语法报错；
3. **工具调用与结果配对断裂**：OpenAI、Anthropic 与 Gemini 均要求每条 `ToolCall.ID` 必须紧跟唯一对应的 `tool` 结果消息；一旦并发执行中途取消或单个工具报错漏写回执，整条会话历史即告损坏；
4. **死循环空转烧毁配额**：模型偶发以完全相同的参数反复调用必定报错的命令，或因系统提示词过大陷入“刚压缩完又触发压缩”的无限空转；
5. **运行时与业务库强耦合难以单测**：若循环引擎直接读写 SQLite 或全局单例，就无法在毫秒级纯内存环境下回归复杂的多轮断流与压缩边界。

`server/pkg/agent/loop/` 将配置静态注入 `loop.NewEngine(cfg)`，将单次运行全部可变状态收敛在 `*loop.RunState` 内：

| 结构体 | 核心字段 | 默认值 / 类型 | 职责说明 |
| :--- | :--- | :--- | :--- |
| **`loop.Config`** | `Provider`、`Model`、`MaxOutputTokens`、`Temperature`、`TopP`、`ReasoningEffort` | `agent.Provider`（必填） | 抽象三大模型厂商流式接口与推理强度档位 |
| | `PromptCacheKey`、`CacheControl` | `string` / `*agent.CacheControl` | OpenAI 粘性前缀缓存路由键与 Anthropic `ephemeral` 缓存断点标记 |
| | `Tools`、`Approval`、`WorkDir`、`MaxParallelRead` | `*tool.Registry` / `ApprovalHook` / `8` | 工具注册表、外部审批挂起钩子与只读并发度上限 |
| | `Compactor` | `*compaction.Compactor` | 每轮请求前预算裁剪/摘要压缩，以及上游报窗口溢出时的紧急被动压缩 |
| | `Retry` | `provider.RetryPolicy`（`5` / `3` 次） | 首帧前请求重试与出流后断连重试双独立预算 |
| | `Guard` | `loop.GuardConfig`（`MaxTurns=200`） | 轮次、累计 Token、总时长上限与重复同参失败熔断（`RepeatStop=8`） |
| **`loop.RunState`** | `System`、`History`、`UsageTotals`、`Sequence`、`Steer` | 线程安全转向队列 | 保存对话历史与单调事件序号；运行期外部协程可随时向 `Steer` 推入补充指令，下一轮推理前由 `deliverSteer` 原子排空注入为新 `user` 消息 |

---

## 2. ReAct 状态机与死循环护栏（`server/pkg/agent/loop/`）

### 2.1 确定性状态流转图

```mermaid
stateDiagram-v2
    [*] --> TurnCheck: Engine.Run(ctx, state, userInput)
    TurnCheck --> Cancelled: ctx 已取消 (ErrKindCancelled)
    TurnCheck --> LimitTripped: 超出 MaxTurns(200) / MaxTokens / Timeout
    TurnCheck --> PreCompact: deliverSteer 排空实时转向输入

    PreCompact --> StreamModel: Compactor.MaybeCompact (无需压缩 / 已裁剪 / 已摘要)
    PreCompact --> LoopTripped: 两次压缩间隔不足 3 轮工具进展 (ErrKindLoopDetected)

    StreamModel --> ReactiveCompact: 上游返回 ErrKindContextOverflow (最多 2 次)
    ReactiveCompact --> StreamModel: 紧急摘要压缩成功并重建视图重发
    StreamModel --> Failed: 不可重试鉴权/参数错误 或 双重试预算耗尽

    StreamModel --> TruncatedRecovery: StopReason == max_output_tokens 且工具 JSON 残缺
    TruncatedRecovery --> TurnCheck: 丢弃残缺帧并追加分块重试提醒 (最多 2 次)
    TruncatedRecovery --> Failed: 连续超过 2 次仍截断 (ErrKindIncompleteResponse)

    StreamModel --> DispatchTools: 模型返回合法 ToolCalls
    DispatchTools --> LoopTripped: LoopGuard 命中 RepeatStop (连续 >= 8 轮同参同失败)
    DispatchTools --> TurnCheck: tool.Round 1:1 写入全部 Tool 结果消息

    StreamModel --> AutoContinue: 无工具调用，命中截断续写(<=2) / 纯推理空包重试(<=1) / 新 Steer 到达
    AutoContinue --> TurnCheck: 追加续写提示或消费 Steer 进入下一轮

    StreamModel --> Completed: 无工具调用且 StopReason == end_turn
    Completed --> [*]
    Failed --> [*]
    Cancelled --> [*]
    LimitTripped --> [*]
    LoopTripped --> [*]
```

### 2.2 自愈规则与 `LoopGuard` 熔断真值表

`Engine` 在保持模型自主调试空间的同时，用四项硬规则兜住异常边界：
1. **残缺工具调用零入库**：当 `StopReason == StopReasonMaxOutputTokens` 且任一 `ToolCall.Arguments` 不是完整合法的 JSON 对象时，引擎直接丢弃该半截 `assistant` 帧，注入一条 `<system-reminder>` 引导模型拆小单次写入粒度（上限 `2` 次），防止残缺 JSON 污染历史。
2. **被动上下文压缩（Reactive Compaction）**：即使本地离线 Token 估算未达预压缩线，只要上游接口实际返回窗口溢出（`ErrKindContextOverflow`），状态机当场触发最多 `2` 次紧急摘要压缩并无感重发本轮请求。
3. **纯思考空响应纠偏**：推理模型偶发只返回 `Reasoning` 思考块而无可见文本与工具调用，引擎自动给予 `1` 次系统提醒促使其输出明确结论或下一步工具调用。
4. **物理上限与同参同错熔断（`LoopGuard`）**：不向历史塞入干扰模型的说教提示，也不打断正常的“改代码 → 跑单测报错 → 再改代码”迭代，仅对完全停滞的物理死循环果断熔断：

| 护栏参数 | 默认阈值 | 判定指纹与熔断行为 |
| :--- | :---: | :--- |
| **`MaxTurns`** | **`200` 轮** | 单次 Run 最大模型往返轮次（可按任务覆写），超限返回预算耗尽错误 |
| **`MaxTokens` / `Timeout`** | 按需配置（`0` 为不限） | 累计输入输出 Token 总额或墙钟总耗时超限时立即终止 |
| **`RepeatStop`** | **连续 `8` 轮** | 对每轮全部失败的工具批次按 `(规范化工具名+排序后JSON参数, outcome, exit_code, 去首尾空白错误文本)` 计算 SHA-256 指纹；仅当连续 8 轮指纹逐字节完全一致时返回 `ErrKindLoopDetected`。任意一次成功、改换参数或错误输出变化均立即清零计数 |
| **`CompactionMinProgress`** | **`< 3` 轮** | 上次压缩后累计执行的工具轮次不足 3 轮便再次触发压缩，判定为基础提示词超载空转并直接熔断 |

### 2.3 循环输出的 13 种强类型事件（`loop.EventKind`）

`Engine` 按单调递增 `Sequence` 向同步 `EventSink` 发射 13 类事件，供控制面实时转为单会话 SSE 帧与 `.v4.jsonl` 持久化节点：
- **模型推理流（3 种）**：`model.delta`（`TextDelta` / `ThinkingDelta`，内部摘要器调用静默不发）、`model.completed`（完整单轮 `Turn`）、`model.retrying`（携带 `RetryAttempt`、`RetryDelay` 与脱敏 `Err`）；
- **工具与审批（4 种）**：`tool.called`、`tool.finished`、`approval.requested`、`approval.resolved`；
- **上下文维护（4 种）**：`compaction.started`、`context.pruned`、`context.compacted`、`compaction.failed`；
- **运行终态（2 种）**：`run.completed`、`run.failed`。

---

## 3. 只读并发与写串行工具调度器（`server/pkg/agent/tool/`）

当模型单轮并发请求多个工具（例如连读 4 个文件、修改 1 个文件再执行 `bash` 测试）时，`tool.Scheduler` 与 `tool.Round` 协同保证 **「相邻只读高并发 + 副作用严格串行屏障 + 结果 1:1 保序闭合」**：

```mermaid
sequenceDiagram
    autonumber
    participant Loop as loop.Engine
    participant Round as tool.Round (1:1 保序槽位)
    participant Sched as tool.Scheduler
    participant Pool as gopool.CtxGo (readSem <= 8)
    participant Gate as ApprovalHook & PathMutex

    Loop->>Round: NewRound(calls) 按模型原始顺序预分配结果槽位
    Loop->>Sched: Run(ctx, round, hooks)
    Sched->>Sched: partitionBatches 相邻 (ReadOnly && ConcurrentSafe) 合批，其余单条成障

    loop 按批次顺序执行
        alt 只读并发批 (len > 1)
            Sched->>Pool: 并发派发 (受 readSem=8 信号量限流)
            Pool->>Gate: 可选审批检查
            Pool->>Round: 执行只读工具并按原槽位 Settle(call, msg)
        else 写操作或外部副作用工具 (单条串行屏障)
            Note over Sched: 先等待前序并发批次 wg.Wait() 全员结束
            Sched->>Gate: ApprovalHook.Approve(ctx, req) -> Allow / Modify / Deny
            Note over Sched,Gate: 若返回 Modify 改写参数，强制重跑 JSON Schema 校验
            Sched->>Gate: 若实现 PathTargeter，按归一化绝对路径加细粒度互斥锁
            Sched->>Round: 带独立 Timeout 执行工具并 Settle(call, msg)
        end
    end

    Loop->>Round: round.Results()
    Note over Round: 未完成槽位自动回填 ErrKindCancelled 的 OutcomeFailed 工具消息
    Round-->>Loop: 返回与原始 ToolCalls 等长且 ID 严格 1:1 对应的 []agent.Message
```

工具结果统一归类为三态 `agent.ToolOutcome`：
- **`OutcomeSuccess`**：工具正常执行完毕；
- **`OutcomeRetry`**：工具名未注册或入参违反 JSON Schema（如漏填必填项、多传未知字段、类型不匹配），自动附带 `"Fix the errors and try again."` 提示模型下一轮修正参数；
- **`OutcomeFailed`**：用户拒绝审批、沙箱路径越界、子进程非零退出、单工具超时（`ErrKindToolTimeout`）或 `ctx` 取消（`ErrKindCancelled`），封装为标准 `tool` 消息交还模型，保持对话协议结构完好。

---

## 4. 三大官方 Go SDK 适配与双预算退避（`server/pkg/agent/provider/`）

### 4.1 官方一等 SDK 适配矩阵

`server/pkg/agent/provider/` 直接调用厂商官方维护的 Go SDK，显式关闭 SDK 内置隐式重试（将重试可观测性与预算统一收归 `CollectStreamWithRetry` 管理），并把不同协议的流事件归一化为 `agent.StreamDelta`：

| 适配器子包 | 官方 Go SDK | 协议与能力细节 |
| :--- | :--- | :--- |
| **`provider/openai`** | `github.com/openai/openai-go` | 同时适配 **`Chat Completions`** 与 **`Responses API`**；支持 `ReasoningEffort`、多工具流式参数索引拼装、多模态图像输入与粘性 `PromptCacheKey` |
| **`provider/anthropic`** | `github.com/anthropics/anthropic-sdk-go` | 适配 `Messages API` 流式输出；支持 `Extended Thinking` 思考块与加密签名回传、流式 `input_json_delta` 拼接及系统提示/历史尾部 `CacheControl`（`ephemeral`）断点 |
| **`provider/gemini`** | `google.golang.org/genai` | 适配 Gemini 流式生成、推理思考分片、多模态 `ContentPart` 字节内联与函数调用映射 |
| **`provider/scripted`** | 纯内存确定性状态机 | 面向单测与 L1 回归，按预设剧本精确注入流式分片、中途断流、`429` 限流或窗口溢出错误，零网络波动 |

> `ModelProfile` 通过未导出字段与自定义序列化隐藏 `APIKey`，防止配置结构体被日志或调试输出误打印明文密钥。

### 4.2 双预算指数退避与错误脱敏分类

```mermaid
flowchart TD
    Req["调用 Provider.Stream(ctx, req)"] --> Watch{"异常发生前是否已收到\n有效正文/思考/工具分片?"}
    Watch -- "正常收齐 Done" --> Done["组装完整 StreamTurn 返回"]
    Watch -- "发生异常 -> ClassifyError 脱敏分类" --> Route{"判定 RuntimeError 类别"}

    Route -- "401/403 鉴权失败 · 4xx 参数非法 · ctx 已取消" --> Fail["立即中止并返回脱敏 RuntimeError"]
    Route -- "400/413/422 命中窗口溢出特征\n(ErrKindContextOverflow)" --> Compact["不走网络重试 -> 交还 loop 触发紧急被动压缩"]
    Route -- "408 / 409 / 429 / 5xx / 网络超时 /\n未收齐完成帧提前断流" --> Budget{"按阶段扣减独立预算\n首帧前 <= 5 次 | 已出流 <= 3 次"}

    Budget -- "对应预算耗尽 或 Retry-After > 75s" --> Fail
    Budget -- "预算充足" --> Sleep["发射 model.retrying 事件\n按 Retry-After 或 [0.5, 1.0] 随机抖动指数退避"]
    Sleep --> Req
```

重试策略核心参数与安全不变量：
- **首帧前预算 `RequestMaxRetries = 5` vs 出流后预算 `StreamMaxRetries = 3`**：尚未吐出任何有效分片时重试无副作用，给予 5 次容错；一旦流中途断开，重试需要丢弃本轮半截缓冲重新请求模型，限制为 3 次以控制额外 Token 消耗。
- **有界抖动退避与 `Retry-After` 硬上限**：基础退避 `BaseDelay = 500ms`，封顶 `MaxDelay = 75s`，每次乘 `crypto/rand` 在 `[0.5, 1.0]` 采样的抖动因子防止多会话并发惊群；优先采用上游返回的 `Retry-After-Ms` / `Retry-After` 头，但若上游要求等待时长超过 `75s`（例如天级配额耗尽），立即快速失败报错，绝不挂死后台运行槽位。
- **异常冒泡强制脱敏**：`ClassifyError` 在构造 `*agent.RuntimeError` 时强制通过 `SecretRedactor` 擦除上游 SDK 原始报错中的 API Key、Bearer 令牌与 URL 凭据，并切断未脱敏的原始 `Cause` 引用。

---

## 5. 关键工程取舍

1. **基于三大官方 Go SDK 手写 ~2k 行透明 ReAct 内核，对比引入通用黑盒 Agent 编排框架**：
   - **备选路线**：直接引入第三方重型图编排框架托管提示词组装、流重试与工具分发。
   - **当前取舍**：通用编排框架的抽象层往往掩盖了厂商特有的 `PromptCacheKey`、`CacheControl` 断点、加密思考块透传以及流中途截断恢复细节，遇到协议升级或缓存失效时极难排查。手写 `pkg/agent/{loop,provider,tool}` 代码体量小、控制流一目了然，可对每一帧流分片、每一个缓存断点与每一次 `tool.Round` 1:1 补齐做确定性虚拟时钟单测。
2. **确定性同参同失败熔断（`RepeatStop=8`），对比启发式每轮注入系统警告或小模型旁路裁判**：
   - **备选路线**：只要工具连续报错 2–3 次就向对话历史插入一段警告文字，或每轮额外调一次小模型判断 Agent 是否卡死。
   - **当前取舍**：向历史动态插入警告文本会破坏前缀 KV-Cache 并在长任务中污染上下文，而盲目限制报错次数会误杀正常的编译排错迭代。仅在“规范化工具参数 + 失败状态 + 退出码 + 错误输出”四元组连续 8 轮逐字节相同时硬熔断，既保护了正常修改尝试，又能在真正陷入死循环时零额外模型调用开销地精准止损。
3. **关闭上游 SDK 黑盒重试并拆分为首帧前/出流后双预算，对比直接复用 HTTP 客户端重试**：
   - **备选路线**：直接使用各家 SDK 默认的 HTTP 层自动重试。
   - **当前取舍**：SDK 内置重试对上层静默不可见（前端看不到 `model.retrying` 状态提示，用户以为界面卡死），且无法处理 SSE 已经返回 HTTP `200` 后在读取流中途断开的半包故障。统一由 `CollectStreamWithRetry` 接管后，每一次退避都实时推送到会话流，并精确区分未出流与已出流风险。
