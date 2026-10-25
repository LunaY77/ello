# Trajectory

状态：已实现。与设计的差异：`QualityFlag` 没有 `truncated`（会话记录不保存 `finish_reason`，没有判定依据）；`TrajectoryPolicy` 定义在 `config/settings.py`；`build_commit` 读 `ello.build_info.GIT_COMMIT`。Trace 见[可观测性](observability.md)。

Trajectory 是一次运行的训练与评测事实：模型看到了什么（observation）、做了什么（action）、得到了什么（result）、结果如何（outcome），以及复现所需的元数据（metadata）。它是会话记录中这一次运行的那一段，加上版本号与可回填的评分字段，每次运行一个 JSON 文件。

## 职责与边界

`ello/trajectory/` 拥有：

- Trajectory 的 Pydantic 模型与版本号 `TRAJECTORY_VERSION`；
- 纯函数 `build_trajectory`：从会话记录切出一次运行并分类、汇总用量、判定质量；
- `TrajectoryRecorder`：实现 Session 的 `TrajectorySink` 端口，在运行终态写入之前把文件落盘；
- 文件位置 `trajectory_path` 与外部回填（reward、replay）的文件契约。

不负责：

- 采集时机与终态记录（`session/`：`Session` 在写 `run.ended` 之前 await 端口）；
- 评分、verifier、环境重放（Benchmark 与训练管线，在 Agent 进程之外）；
- SFT/RL 数据集格式转换、评估 UI；
- 子 Agent 自己的 Trajectory：委派在父 Trajectory 中是一次工具调用与它的结果。

依赖：`session`（`TrajectorySink` 端口、`SessionStore.read`、记录模型）、`agent`（`AgentDefinition`）、`ello.__version__`。不依赖 `engine/`、`tracing/`、`config/`；只有装配根导入它。

### 为什么是一个 Session 端口

Trajectory 只从会话记录重建，不读取 Agent 内部状态。采集点不能用 Engine 的会话钩子，原因是：

- 钩子观察者同步、不做 IO，而 `run.ended` 记录在 flush 后立即发布给订阅者：`ello -p` 看到终态即退出，Benchmark 随后 `docker rm -f` 整个容器，异步写入可能还没完成。端口在 `run.ended` 写入之前 await，订阅者看到终态时文件一定已经存在（或已确定写入失败）；
- 被中断的运行由 `Session.resume` 修补为 `interrupted`，这些记录在钩子 attach 之前写入，钩子看不到；
- SDK 嵌入不经过 Engine，但同样经过 `Session`。

端口只多一次 await，不进入 Agent Loop；关闭时 `SessionDeps.trajectories` 为 None，Session 不做任何额外工作。

## 公共契约

### Session 端口（`session/deps.py`）

```python
class TrajectorySink(Protocol):
    """运行终态写入之前接收这次运行；由 Session await。不得抛出异常（CancelledError 除外）。"""

    async def run_ended(self, header: SessionHeader, definition: AgentDefinition, ended: RunEndedData) -> None:
        """`ended` 是即将写入的 run.ended；此前的全部记录已 flush，`store.read` 可见。"""


@dataclass(frozen=True)
class SessionDeps:
    ...
    trajectories: TrajectorySink | None = None   # None：不采集
```

| 成员 | 调用方 |
| --- | --- |
| `TrajectorySink.run_ended` | `Session.stream` 的收尾；`Session.resume` 修补未结束的运行（见[采集时机](#采集时机)） |
| `SessionDeps.trajectories` | 装配根在 `[trajectory] enabled = true` 时设为 `TrajectoryRecorder`；SDK 调用方自行构造 |

`definition` 是本次打开会话实际使用的定义（含 `resume(agent=)` 的覆盖），`header` 提供会话 ID、执行目录与定义 ref。

### 模型（`trajectory/models.py`）

`ello.trajectory` 导出下列模型与 `TRAJECTORY_VERSION`、`TrajectoryPolicy`、`TrajectoryRecorder`、`build_trajectory`、`trajectory_path`。`_Model` 与 `session/records.py` 相同配置（`frozen=True, extra="forbid", ser_json_bytes="base64", val_json_bytes="base64"`），图片字节以 base64 往返。

```python
TRAJECTORY_VERSION: Final = 1

type StepRole = Literal["observation", "action", "result"]
type QualityFlag = Literal["no_response", "empty_response"]


class TrajectoryStep(_Model):
    role: StepRole
    record: MessageRecord | CompactionRecord | PruneRecord   # 会话记录原样（含 seq），判别字段 kind


class ReplaySpec(_Model):
    """离线重放到新环境所需的描述；由外部驱动方在运行结束后回填。"""

    image: str | None = None          # 容器镜像（含 digest）
    base_commit: str | None = None    # 运行开始时执行目录的 commit 或 tree
    patch: str | None = None          # 运行产生的 unified diff，可 git apply


class EnvironmentRef(_Model):
    cwd: str                          # 头记录的执行目录
    instance: str                     # 同一执行环境实例的引用：本机为会话 ID，会话打开期间经 Engine.open 取得同一 Environment
    replay: ReplaySpec | None = None


class TrajectoryMetadata(_Model):
    agent: str                        # 定义 ref（头记录）
    definition: str                   # definition.name
    model: str                        # 运行开始时的会话模型 ref；每次请求实际的模型见各 action 的 model_name
    tools: list[str]                  # definition.tools，按定义顺序
    profile: str | None               # 部署 profile 名；SDK 为 None
    server_version: str               # ello.__version__
    build_commit: str | None          # 构建时写入的源码 commit；源码运行时为 None
    environment: EnvironmentRef


class Outcome(_Model):
    status: Literal["completed", "failed", "cancelled", "interrupted"]   # 同 run.ended
    error_code: ErrorCode | None = None
    usage: UsageTotals                   # 见“用量”
    reward: float | None = None       # 外部 grader 回填
    grader_id: str | None = None
    graded_at: datetime | None = None


class Quality(_Model):
    usable: bool                      # status == "completed" 且 flags 为空
    flags: list[QualityFlag]


class Trajectory(_Model):
    version: Literal[1] = TRAJECTORY_VERSION
    run_id: str
    session_id: str
    started_at: datetime              # run.started.at
    ended_at: datetime                # run.ended.at
    history_seq: int = Field(ge=1)    # 本次运行 run.started 的 seq；更早的上下文在会话记录 seq < history_seq 中
    steps: list[TrajectoryStep]
    outcome: Outcome
    quality: Quality
    metadata: TrajectoryMetadata
```

| 字段 | 消费方 |
| --- | --- |
| `steps` | SFT 导出（observation/action 序列）；RL 的 action-observation 边界；离线评测重算工具统计 |
| `history_seq` | 需要完整上下文的导出：从同一会话记录读 `seq < history_seq` 的消息与最后一个 compaction |
| `outcome.status`、`error_code`、`usage` | 评测报告的终态与成本；训练数据过滤 |
| `outcome.reward`、`grader_id`、`graded_at` | 外部 grader 写入，训练管线读取 |
| `quality` | 数据管线落盘后的第一道过滤 |
| `metadata.model`、`definition`、`tools`、`server_version`、`build_commit` | 评测分组与复现 |
| `metadata.environment.instance` | 在线 grader 在会话打开期间取得同一执行环境 |
| `metadata.environment.replay` | 离线 verifier 在全新环境中重放 |

`UsageTotals` 是 `ello_agent.messages` 的累计模型，作为 Pydantic 字段直接序列化，与 `run.ended.usage` 相同。不定义平行的消息 DTO：步骤直接嵌入会话记录模型，同一条 `Message` 在会话文件与 Trajectory 中的 JSON 相同。

### 构造与写入

```python
def build_trajectory(
    records: Sequence[SessionRecord], *, definition: AgentDefinition, ended: RunEndedData,
    profile: str | None,
) -> Trajectory:
    """从会话全部记录与即将写入的 run.ended 构造这次运行的 Trajectory；纯函数。

    Raises:
        ValueError: records 中没有 run_id 对应的 run.started。
    """


def trajectory_path(root: Path, session_id: str, run_id: str) -> Path:
    """`root/<session_id>/<run_id>.json`。

    Raises:
        ValueError: 任一 ID 不是 32 位小写十六进制（防路径穿越）。
    """


class TrajectoryRecorder:
    """TrajectorySink 的文件实现。"""

    def __init__(self, store: SessionStore, root: Path, *, profile: str | None = None) -> None: ...
    async def run_ended(self, header: SessionHeader, definition: AgentDefinition, ended: RunEndedData) -> None: ...


class TrajectoryPolicy(BaseModel):
    """`[trajectory]`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = False
```

| 成员 | 调用方 |
| --- | --- |
| `build_trajectory` | `TrajectoryRecorder`；测试；离线从会话文件重建（同一函数，任何持有会话记录的工具都能调用） |
| `trajectory_path` | `TrajectoryRecorder`；测试；外部读取方按同一规则拼路径 |
| `TrajectoryRecorder` | 装配根：`TrajectoryRecorder(store, paths.trajectories, profile=profile.name)` |
| `TrajectoryPolicy.enabled` | 装配根决定 `SessionDeps.trajectories` |

`TrajectoryPolicy` 由 `ElloConfig.trajectory` 组合，只在用户层设置；项目层出现 `[trajectory]` 报错。目录固定为 `<home>/trajectories/`，不可配置：没有第二个位置的调用方。

## 行为规则

### 采集时机

`Session.stream` 的收尾（[Session](session.md#会话级控制)）：

```python
finally:
    ended = _run_ended(run_id, terminal)              # 即将写入的 RunEndedData
    try:
        if deps.trajectories is not None:
            await deps.trajectories.run_ended(header, definition, ended)
    finally:
        writer.write(ended)                           # run.ended 一定写入
        await writer.sync()
```

- 成功、失败、取消都采集：取消时未完成的工具调用已由 `ToolRound` 以 `RUN_CANCELLED` 配对追加，切片中没有未配对的调用。
- `Session.resume` 修补未结束的运行：先 `writer.append` 修补消息，再对每个未结束的 `run_id` `await run_ended(header, definition, RunEndedData(status="interrupted", ...))`，然后 `writer.write` 该 `run.ended`。修补消息因此进入被中断运行的切片。
- 采集只让 `run.ended` 晚出现一次 `store.read` 加一次文件写入的时间；关闭时没有这段等待。

### 切片与分类

`build_trajectory`：

1. 找到 `kind == "run.started"` 且 `run_id == ended.run_id` 的记录，它的 `seq` 是 `history_seq`；没有时抛 `ValueError`。
2. 取 `seq > history_seq` 的 `message`、`compaction`、`prune` 记录，按 seq 顺序成为步骤；`session.updated` 等其他记录不进入步骤。运行进行中会话同时只有一个运行（`RunBusyError` 保证），这一段只属于本次运行。
3. 角色：assistant 消息 → `action`；tool 消息 → `result`（修补的失败结果同样）；user 消息（用户输入、steer、任务完成通知）、`compaction`、`prune` → `observation`。工具调用与结果的配对沿用会话记录中的 `tool_call_id`，不另行维护。
4. `metadata.model`：`seq < history_seq` 的最后一条 `session.updated` 的 `model`，没有时取头记录；`metadata.environment = EnvironmentRef(cwd=header.cwd, instance=header.id)`；`build_commit` 读取 `ello.build_info.GIT_COMMIT`（构建时生成的 `ello/_build_commit.py`），不存在时为 None（与 `ello -p` 版本头同一来源）。
5. `started_at` 取 run.started 的 `at`，`ended_at` 取 `ended.at`。

### 用量

`outcome.usage` 是切片的折叠，与 [Engine 的会话用量](engine.md#用量)同一规则：每个 action 的 `usage` 累加并 `requests += 1`；每个 `outcome` 不是 retry 的 result 使 `tool_calls += 1`；每个 compaction 加上 `checkpoint.usage`。失败、取消、中断的运行同样有用量，不依赖只在 `completed` 时存在的 `run.ended.usage`。

### 质量

| flag | 条件 |
| --- | --- |
| `no_response` | 切片中没有任何 action |
| `empty_response` | 最后一个 action 既没有文本也没有工具调用 |

`usable = status == "completed" and not flags`。规则固定在 `build_trajectory` 中，不做插件：只有这两条有确定的判定依据；其他过滤（例如按 reasoning、reward）属于下游数据管线。

### 写入

`TrajectoryRecorder.run_ended`：

```python
try:
    records = await self._store.read(header.id)
    trajectory = build_trajectory(records, definition=definition, ended=ended, profile=self._profile)
    path = trajectory_path(self._root, header.id, ended.run_id)
    await asyncio.to_thread(_write_atomic, path, trajectory.model_dump_json().encode())
except Exception:
    logger.exception("Trajectory capture failed for run {}", ended.run_id)
```

- `_write_atomic`：`mkdir(parents=True, exist_ok=True)`，写同目录临时文件，`os.replace`。文件要么完整存在，要么不存在。
- `store.read` 不加锁，writer 已 flush 的记录可见（JSONL 实现；SQL 实现在 sync 之后可见）。
- 任何异常只记日志，运行与 `run.ended` 不受影响；`CancelledError` 照常传播，`run.ended` 由 Session 的 `finally` 写入。线程中的 `os.replace` 不会被取消打断。
- 同一路径已有文件时覆盖：只发生在进程于文件写入之后、`run.ended` 写入之前退出，resume 以 `interrupted` 重新采集的情况。
- 并发：路径由 `(session_id, run_id)` 唯一确定，不同运行互不竞争。

### 外部回填

Trajectory 写入后，Ello 不再修改它（上一条的崩溃重采集除外）。Agent 进程之外的 grader 与驱动方可以回填，规则是：

- 只修改 `outcome.reward`、`outcome.grader_id`、`outcome.graded_at`、`metadata.environment.replay`；
- 按 JSON 读取、只改这几个键、保留其他键原样，写临时文件后 `rename`；
- `version` 不是自己认识的值时不修改。

这是文件契约而不是 Python API：Benchmark 不导入 Ello 模块。`reward` 为 `float`，ello-bench 的 0/1 直接写入。

### Benchmark 对接

- 开启：attempt 的 `config.toml` 写 `[trajectory] enabled = true`。
- 定位：`<ELLO_HOME>/trajectories/<session_id>/<run_id>.json`。`session_id` 是 `stream-json` 每行 `SessionEvent` 的 `session_id`，`run_id` 是 `record` 中 `run.started` 的 `run_id`；每个 attempt 只有一个会话，也可以直接列出 `trajectories/` 下唯一的文件。过渡期的 exec 同样经过 `Session`，产生同样的文件。
- 时序：`run.ended` 出现在 `stream-json` 时文件已经写入，`ello -p` 退出、`docker rm -f` 之后从保留的 `agent-home/` 读取即可。
- 回填 verifier 的 reward 与 `model.patch` 按上一节规则写入。

### 恢复

进程崩溃：已写入的 Trajectory 不受影响；正在运行的那一轮在下次 resume 时以 `interrupted` 采集。只有经 resume（Engine 打开会话或 exec `--resume`）的会话会补采集，从未再打开的会话没有被中断运行的文件。

## 文件布局

```text
trajectory/
├── __init__.py        # 公共导出
├── models.py          # TRAJECTORY_VERSION 与全部模型、TrajectoryPolicy
├── build.py           # build_trajectory、角色分类、用量折叠、质量判定
└── recorder.py        # TrajectoryRecorder、trajectory_path、_write_atomic
```

修改：`session/deps.py`（`TrajectorySink`、`SessionDeps.trajectories`）、`session/session.py`（`stream` 收尾与 `resume` 修补的顺序）、`config/settings.py`（`ElloConfig.trajectory`）、`assembly/build.py`（`Paths.trajectories`、`deps.trajectories`）。

## 测试要点

`tests/unit/trajectory/`，以 `SessionDeps(trajectories=TrajectoryRecorder(JsonlSessionStore(tmp), tmp / "trajectories"))` 与 `ScriptedCompletion` 装配。

- 正常：
  - 一次运行（用户输入 → 工具调用 → 工具结果 → 回答）：步骤角色依次为 observation、action、result、action；`tool_call_id` 配对；`outcome.usage` 等于 `run.ended.usage`；`metadata.tools` 等于定义的工具列表；
  - `model_dump_json` → `model_validate_json` 往返相等，含 `image_url`（data URL）内容块 的用户输入字节一致；
  - 同一会话的第二次运行：`history_seq` 指向第二个 `run.started`，步骤不含第一次运行的消息；
  - 运行中自动 compaction 与裁剪：`compaction`、`prune` 记录作为 observation 出现，用量含摘要请求；
  - observer 在收到 `run.ended` 记录的那一刻文件已存在（以 `Session.create(observer=)` 的 fake 断言）；Engine 订阅者收到 `record(run.ended)` 时同样已存在。
- 边界：最后一个响应为空时 `quality.flags == ["empty_response"]`、`usable is False`；`finish_reason == "length"` 时 `truncated`；首次请求即失败时 `status == "failed"`、`no_response`、`error_code` 与 `run.ended` 相同；运行中切换模型，`metadata.model` 为切换前的 ref，各 action 的 `model_name` 反映实际模型。
- 非法输入：`trajectory_path` 对 `../x`、大写、长度不对的 ID 抛 `ValueError`；`build_trajectory` 找不到 `run.started` 抛 `ValueError`，经 Recorder 时只记日志、`run.ended` 照常写入；`version` 不是 1 的文件 `model_validate_json` 失败。
- 下游失败：目标目录不可写、`store.read` 抛错时运行正常结束、`run.ended` 写入、没有文件、日志有一条 exception。
- 取消：工具执行中 `cancel`，Trajectory 的 `status == "cancelled"`，最后一个 result 含 `RUN_CANCELLED`；取消发生在 `run_ended` 的 await 中时 `run.ended` 仍被写入。
- 恢复：写入 `run.started` 与一个未配对的工具调用后关闭 writer（模拟崩溃），`resume` 后文件存在，`status == "interrupted"`，最后一步是修补的 result，并且文件先于修补的 `run.ended` 写入。
- 外部回填：按规则以 dict 改写 `outcome.reward = 1.0` 后 `model_validate_json` 成功；关闭时（`enabled = false`）运行后 `<home>/trajectories` 不存在。

`make test-live`：`tests/live/test_trajectory.py`，开启 `[trajectory]` 经 Engine 跑一个真实模型的写文件任务，Trajectory `usable`，`outcome.usage.input_tokens > 0`，包含 `write` 的 action 与 result。

## 不做

- 记录每次请求的 system 指令与工具 schema：会话记录不含它们，复现以 `definition`、`tools`、`server_version`、`build_commit` 为准；需要逐字的请求时用 `content = "full"` 的 trace。
- 自包含的完整上下文：每次运行复制全部历史会使长会话的文件按运行数平方增长；`history_seq` 指向会话记录即可重建。
- 子 Agent 的独立 Trajectory：子 Agent 没有自己的会话记录。
- 删除会话时删除它的 Trajectory：Trajectory 是用户主动开启的独立数据集，与会话的生命周期分开。
- Ello 自己记录 git base commit 或 patch：执行目录不一定是 git 仓库，驱动方（Benchmark）已经掌握这些信息并回填 `replay`。
- 采集阶段的可插拔质量规则：没有第二种规则的调用方。
- SFT/RL 格式转换、评估 UI：属于下游数据管线。
