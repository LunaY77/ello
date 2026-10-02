# Environment

状态：已确认。`LocalEnvironment`、`env` 参数、经 `EnvironmentFactory` 注入与 PATH 修正已设计；文件变更操作、后台进程与 stdin、关闭语义为本次扩展。

Environment 是工具读写文件和运行命令的执行环境端口。Agent 和工具只依赖端口，不区分本机、远端 Server 或托管 sandbox。结构参考 E2B python-sdk 的 `sandbox.files` / `sandbox.commands`，只保留 coding agent 有真实调用方的部分。

## 职责与边界

- 拥有：路径解析；文件读写与变更（remove、rename、make_dir）；前台命令 `run`；后台进程 `spawn` 返回的 `Process`，包括输出缓冲、stdin、进程组终止；`aclose` 时回收它 spawn 的全部进程组。
- 不负责：任务 ID、任务状态和完成通知（属于 `TaskRegistry`）；模型可见的读取游标、输出截断文案（属于工具，见 [bash](../tools/bash.md)、[bash_output](../tools/bash_output.md)）；基础环境变量与 PATH 的组成（由构造方决定，见[装配根](assembly.md#local-profile-的-environment)）；进程的持久化与 Server 崩溃后的恢复。
- 依赖：标准库 `asyncio` 子进程、`os`、`signal`、`shutil`。不依赖 Agent 或 Session。

## 包与依赖

```text
ello_server/environment/
├── __init__.py   # Environment、FileSystem、Commands、Process、ProcessOutput、EntryInfo、FileType、
│                 # CommandResult、PROCESS_BUFFER_CHARS、LocalEnvironment、link_bundled_tools
├── base.py       # 端口与数据类型
├── local.py      # LocalEnvironment、LocalFileSystem、LocalCommands
└── _process.py   # LocalProcess、输出缓冲、terminate_group（run 与 spawn 共用的进程组终止）
```

端口和数据类型同时被 Agent 工具和各实现使用，因此放在独立的顶层包，与 `models/` 的 `ModelResolver` 同理。Agent 只导入 `ello_server.environment` 的公共入口。实现由装配根按部署 profile 选定，经 Session 的 `EnvironmentFactory`（`Callable[[Path], Environment]`，见 [Session](session.md#公共契约)）按会话的执行目录构造；测试和 SDK 调用方直接构造 `LocalEnvironment`。`session/` 不导入 `LocalEnvironment`。

Environment 按会话绑定：`create_agent(definition, runtime, environment=...)` 接收一个实例，Agent 生命周期内不变。`AgentRuntime` 是可被多个 Agent 共享的 Engine 级依赖，不持有 Environment。构造 Environment 的一方负责关闭它（见[关闭](#关闭)）。

## 端口

```python
class Environment(Protocol):
    @property
    def cwd(self) -> Path: ...          # 执行目录
    @property
    def files(self) -> FileSystem: ...
    @property
    def commands(self) -> Commands: ...
    async def aclose(self) -> None: ... # 终止它 spawn 且仍在运行的全部进程组；幂等
```

| 成员 | 消费方 |
| --- | --- |
| `cwd`、`files`、`commands` | 内置工具、`ProjectInstructionsSource`、`Assembly.runtime_for` |
| `aclose` | `Session.close`（见[关闭](#关闭)） |

### FileSystem

```python
class FileSystem(Protocol):
    @overload
    async def read(self, path: str | Path, format: Literal["text"] = "text") -> str: ...
    @overload
    async def read(self, path: str | Path, format: Literal["bytes"]) -> bytes: ...
    async def write(self, path: str | Path, data: str | bytes) -> EntryInfo: ...
    async def get_info(self, path: str | Path) -> EntryInfo: ...
    async def exists(self, path: str | Path) -> bool: ...
    async def list(self, path: str | Path, depth: int = 1) -> list[EntryInfo]: ...
    async def remove(self, path: str | Path) -> None: ...
    async def rename(self, old_path: str | Path, new_path: str | Path) -> EntryInfo: ...
    async def make_dir(self, path: str | Path) -> bool: ...


class FileType(StrEnum):
    FILE = "file"
    DIR = "dir"
    SYMLINK = "symlink"


@dataclass(frozen=True)
class EntryInfo:
    name: str
    path: Path                  # 绝对路径
    type: FileType
    size: int
    mode: int
    modified_time: datetime     # UTC
    symlink_target: Path | None = None
```

签名沿用 E2B `sandbox.files`（去掉 `user` 和 `request_timeout`）。消费方：`read`/`write`/`get_info`/`exists`/`list` 为内置文件工具和项目指令等 source；`remove`/`rename`/`make_dir` 为 Memory 模块的条目删除、整理时的快照目录与替换。内置工具不新增 `rm`/`mv`/`mkdir` 工具，模型通过 `bash` 完成这些操作。

- 相对路径以 `cwd` 为基准解析，绝对路径原样使用；完全信任执行，不限制在执行目录内。
- `read(format="text")` 按 UTF-8 解码，非法字节以 `errors="replace"` 替换；二进制判断由工具负责。
- `write` 自动创建父目录并覆盖已有文件，返回写入后的 `EntryInfo`。
- `list(depth)` 中 `depth` 必须 ≥ 1，否则抛 `ValueError`；不跟随符号链接目录。
- `remove(path)`：删除文件、符号链接（只删链接本身，目标保留）或目录；目录连同内容递归删除（`shutil.rmtree`），递归时不跟随符号链接。不存在时抛 `FileNotFoundError`。
- `rename(old_path, new_path)`：移动或重命名文件、目录或符号链接，自动创建 `new_path` 的父目录，返回新位置的 `EntryInfo`（符号链接返回链接本身的信息）。`old_path` 不存在时抛 `FileNotFoundError`；`new_path` 已存在（含悬空符号链接，按 `os.path.lexists` 判断）时抛 `FileExistsError`，不覆盖。存在性检查与移动之间不加锁，并发写入同一目标属于调用方的责任。同一文件系统内是一次 `os.rename`（原子）；跨文件系统时经 `shutil.move` 复制后删除，此时不是原子的。需要替换已有目标的调用方先 `remove` 再 `rename`。
- `make_dir(path)`：递归创建目录（`mkdir(parents=True)`）。新建返回 `True`；目录已存在返回 `False`；同名的非目录条目已存在时抛 `FileExistsError`；某一级父路径是文件时抛 `NotADirectoryError`。

### Commands

```python
type OutputHandler = Callable[[str], None | Awaitable[None]]


class Commands(Protocol):
    async def run(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,          # 缺省为 Environment.cwd
        envs: Mapping[str, str] | None = None,  # 合并到基础环境变量之上
        timeout: float | None = None,           # 秒；None 不限制
        max_output_bytes: int = 1_048_576,      # 每个流保留的上限
        on_stdout: OutputHandler | None = None,
        on_stderr: OutputHandler | None = None,
    ) -> CommandResult: ...

    async def spawn(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
    ) -> Process: ...


@dataclass(frozen=True)
class CommandResult:
    stdout: str
    stderr: str
    exit_code: int
```

消费方：`run` 为前台 `bash`、`grep`/`glob`（经 `_ripgrep.py`）、环境信息 source（`uname`）；`spawn` 为后台 `bash`（`run_in_background=true`，见 [bash](../tools/bash.md#后台执行)）。

`run` 与 `spawn` 共同的规则：

- 命令以 `bash -c <cmd>` 执行（非登录 shell），子进程在独立进程组中运行（`start_new_session=True`），进程组 ID 等于 bash 的 pid。
- 环境变量为基础环境加 `envs`；两者使用同一份基础环境（`LocalEnvironment` 的 `env`）。
- 输出按 UTF-8 增量解码，非法字节以 `errors="replace"` 替换。
- **非零退出码不抛异常**；对 agent 来说非零退出是常态，由调用方判断。这是与 E2B `CommandExitException` 的有意差异。
- **终止进程组**（`_process.terminate_group`，两者共用）：向进程组发送 SIGTERM，等待 bash 退出最多 2 秒，然后无条件向进程组发送 SIGKILL（清理 bash 退出后仍存活的组内成员，包括忽略 SIGTERM 的子进程），再等待 bash 被回收。`ProcessLookupError` 忽略。下文"终止进程组"都指这一过程。

`run` 的规则：

- stdin 为 `/dev/null`；stdout 与 stderr 分开捕获。
- 回调收到全部输出；结果中每个流超过 `max_output_bytes` 时保留头尾各一半，中间替换为 `\n[... N bytes omitted ...]\n`。截断只发生在这里一处，调用方传入自己的上限。
- 超时：终止进程组，抛出 `TimeoutError`。取消：终止进程组，然后让 `CancelledError` 原样传播。
- 正常结束时不向进程组发信号：`run` 在 bash 退出且两个输出管道都关闭后返回。`cmd > log 2>&1 &` 这类既脱离管道又留在组内的子进程会在 `run` 返回后继续运行，`aclose` 不追踪它们；需要长期运行的进程应使用 `spawn`。

`spawn` 的规则：

- 启动成功后立即返回 `Process`，不等待输出。启动失败（bash 不存在、`cwd` 不存在）抛 `OSError` 子类，不留下进程。Environment 已关闭时抛 `RuntimeError("Environment is closed")`。
- `spawn` 中任何位置被取消都终止进程组：包括 `subprocess_exec` 已经 fork、尚未接好管道的时刻。此时等启动完成后对整个组执行终止，再让 `CancelledError` 传播。直接取消 `subprocess_exec` 时，标准库只 SIGKILL bash 本身，bash 已经启动的组内子进程会留下，所以不能依赖它。
- stdin 是管道，保持打开直到调用方 `close_stdin`、进程退出或进程被终止。
- stderr 重定向到 stdout（`stderr=STDOUT`），合并为一路输出，保留两者的相对顺序。参考 Claude Code 后台 shell 写单个输出文件、codex unified exec 用单个输出流：后台输出是给模型看的日志，分流没有消费方。
- 每个进程有一个读取协程持续排空输出管道并写入缓冲，调用方不读也不会让子进程因管道写满而阻塞。
- bash 退出后立即对进程组发送 SIGKILL，清理 `cmd &`、`nohup` 留下的组内成员；随后读完管道剩余内容，才公开退出码。后台进程的生命周期因此等于 bash 的生命周期，不会在 `Process` 之外留下无人管理的进程。脱离进程组的 `setsid` 子进程不在此列。
- 没有超时参数；后台进程运行到自行退出、被 `kill` 或 Environment 关闭为止。
- 输出缓冲只保留最近 `PROCESS_BUFFER_CHARS = 1_000_000` 个字符，更早的内容被丢弃；`spawn` 不提供修改上限的参数（唯一调用方使用默认值）。

### Process

```python
PROCESS_BUFFER_CHARS = 1_000_000


class Process(Protocol):
    async def read(self, offset: int = 0, *, timeout: float = 0) -> ProcessOutput: ...
    async def write_stdin(self, data: str) -> None: ...
    async def close_stdin(self) -> None: ...
    async def wait(self) -> int: ...          # 被信号终止时为 -signum
    async def kill(self) -> None: ...


@dataclass(frozen=True)
class ProcessOutput:
    text: str               # [max(offset, start), next_offset) 的输出
    next_offset: int        # 下一次读取的游标
    dropped: int            # offset 之后、已被缓冲丢弃而没有返回的字符数
    exit_code: int | None   # 非 None 时 next_offset 之后不会再有输出
```

结构参考 E2B `CommandHandle`（`wait`、`kill`、`send_stdin`）和 codex unified exec 的进程表（有上限的输出缓冲、按进程写 stdin）。

| 成员 | 消费方 |
| --- | --- |
| `read` | [bash_output](../tools/bash_output.md)；后台 bash 任务体读取完成时的剩余输出 |
| `write_stdin`、`close_stdin` | bash_output 的 `stdin`、`close_stdin` 参数 |
| `wait` | 后台 bash 任务体 |
| `kill` | 后台 bash 任务体被 `task_cancel` 取消时；`aclose` |
| `ProcessOutput.dropped` | bash_output 与完成通知的截断标记 |

端口只提供 `kill`，不提供任意信号：唯一的调用方是取消与关闭，二者都需要"整个进程组一定结束"的语义。SIGINT 一类的交互信号没有 pty 时用处有限，模型需要时可以在后台命令里自行 `kill -INT`。

游标：

- 游标是自进程启动以来合并输出的累计字符数（增量解码后的 Python `str` 长度），从 0 开始单调递增。Environment 不保存读取位置；每个读者自己持有游标（后台 bash 的游标由 `BackgroundShells` 持有，见 [bash_output](../tools/bash_output.md#游标与完成通知)）。并发的 `read` 互不影响。
- 缓冲保存的范围是 `[start, total)`，`total - start ≤ PROCESS_BUFFER_CHARS`。`read(offset)` 返回 `[max(offset, start), total)` 的文本，`next_offset = total`，`dropped = max(0, start - offset)`。
- `offset < 0` 或 `offset > total` 抛 `ValueError`。
- `timeout > 0` 且 `offset == total` 且进程仍在运行时，最多等待 `timeout` 秒，直到出现新输出或进程结束后再返回；到期不抛异常，返回空文本。`timeout == 0` 立即返回。等待期间被取消时 `CancelledError` 原样传播，进程不受影响。
- `ProcessOutput.exit_code` 只在进程已退出、进程组已清理且输出管道已读完时非 None。调用方据此判断"输出已经完整"。

stdin：

- `write_stdin(data)` 按 UTF-8 编码写入，并等待数据交给管道（`StreamWriter.drain`）。不自动追加换行。进程不读 stdin 且管道写满时会一直等待，期限由调用方设定；等待中被取消时，已进入传输缓冲的数据仍可能送达。
- stdin 已被 `close_stdin` 关闭、进程已退出或管道已断开时抛 `BrokenPipeError`。
- `close_stdin()` 关闭 stdin，进程随后读到 EOF。幂等；进程已退出时什么也不做。

结束：

- `wait()` 等待进程结束（与 `ProcessOutput.exit_code` 非 None 的条件相同），返回退出码。取消 `wait` 不影响进程。
- `kill()` 终止进程组，返回时 bash 已被回收、输出已读完。终止过程在 `LocalProcess` 自己持有的 `asyncio.Task` 中运行：多个协程同时 `kill` 时共享同一次终止；调用方在等待中被取消时终止过程照常完成。幂等；进程已结束时什么也不做（退出时已经清理过进程组，再发信号可能命中复用的 pid）。
- 退出码沿用 `asyncio` 约定：被信号终止为 `-signum`（SIGTERM 为 `-15`，SIGKILL 为 `-9`）。bash 捕获信号后自行退出时为 bash 返回的值（例如 `143`）。
- 进程结束后 `Process` 对象仍然可读，直到调用方丢弃它；缓冲不随进程退出释放。

## 关闭

`aclose()` 回收 Environment spawn 的全部后台进程：

- `LocalCommands` 从 `create_subprocess_exec` 返回起追踪每个 `LocalProcess`，直到它结束（bash 已回收、进程组已清理、管道已读完）后移出。
- `aclose` 先把 Environment 标记为已关闭，再并发 `kill` 所有仍被追踪的进程，全部结束后返回。幂等：重复或并发调用共享同一次关闭过程，已关闭时立即返回。
- 被关闭终止的进程退出码为 `-15` 或 `-9`，它们的 `wait()` 正常返回；后台 bash 任务因此以 `completed` 结束（见 [bash](../tools/bash.md#后台执行)），不是 `cancelled`。
- 关闭后 `spawn` 抛 `RuntimeError`；`run` 与文件操作不受影响。`run` 的子进程由调用方的取消或超时负责终止，不由 `aclose` 处理。

调用方：

| 场景 | 谁调用 `aclose` |
| --- | --- |
| 会话结束（daemon 关闭会话、SDK 嵌入关闭 Session） | `Session.close`：先 `await environment.aclose()`，再在 `finally` 中 `await writer.close()`（见 [Session](session.md#stream-与-close)） |
| create/resume 失败 | 不调用：Agent 尚未运行，不可能有后台进程 |
| 常驻进程正常退出（SIGTERM、SIGINT） | 常驻进程先关闭它持有的全部会话，经 `Session.close` 逐个回收 |
| SDK 直接使用 `create_agent` | 构造 Environment 的调用方自己调用 |

Server 被 SIGKILL 或崩溃时，后台进程组已经脱离 Server 的会话（`start_new_session`），不会被回收。识别和处理这些遗留进程属于后台任务持久化与恢复，见[不做](#不做)。

## 错误

Environment 抛 Python 内置异常，不定义平行异常树：

| 异常 | 场景 |
| --- | --- |
| `FileNotFoundError`、`IsADirectoryError`、`NotADirectoryError`、`PermissionError`、`FileExistsError` | 文件操作；`spawn` 的 `cwd` 不存在 |
| `TimeoutError` | `run` 超时 |
| `BrokenPipeError` | `write_stdin` 时 stdin 已关闭或进程已退出 |
| `ValueError` | `list(depth < 1)`；`read` 的 `offset` 越界 |
| `RuntimeError` | 关闭后 `spawn` |
| 其他 `OSError` | 无法启动 bash |

远端实现把自身协议错误映射到同一组异常；连接类失败使用 `C2xxx` 错误码的 `ElloError`。工具在边界把这些异常转换为 `ToolError`（见[工具通用约定](../tools/README.md#错误)）。本次扩展不新增错误码。

## LocalEnvironment

```python
LocalEnvironment(cwd: Path, *, env: Mapping[str, str] | None = None)
```

- `cwd` 必须是已存在的目录，构造时解析为绝对路径；不存在时抛 `FileNotFoundError`，不是目录时抛 `NotADirectoryError`。
- `env` 是子进程的完整环境变量；`None` 表示继承 Server 进程的 `os.environ`，在构造时取一次快照。`run(envs=)`、`spawn(envs=)` 合并在它之上。
- 文件操作通过 `asyncio.to_thread` 执行；`run` 的子进程使用 `asyncio.create_subprocess_exec("bash", "-c", cmd, start_new_session=True)`。
- `spawn` 使用 `loop.subprocess_exec`，参数相同，另传 `stdin=PIPE, stdout=PIPE, stderr=STDOUT`，协议是 `asyncio.subprocess.SubprocessStreamProtocol` 的子类，只覆盖 `process_exited` 来发出"bash 已退出"的通知。原因：`asyncio.subprocess.Process.wait()` 要等全部管道关闭才返回，而 `cmd &` 留下的组内成员一直持有 stdout，没有这个通知就无法在 bash 退出时清理进程组。stdout 与 stdin 仍是标准的 `StreamReader` / `StreamWriter`。
- `LocalEnvironment` 不修改 PATH。

| 参数 | 调用方 |
| --- | --- |
| `env=None` | 测试、SDK 调用方 |
| `env={...继承的环境, PATH 末尾追加 run/bin}` | 本机 profile（[装配根](assembly.md#local-profile-的-environment)） |
| `env=白名单` | claw profile：缺省 `PATH`、`HOME`、`LANG`、`TZ`、`TERM`，加 `[environment] pass_env` |

### PATH 与 bundled rg

Server 依赖 `ripgrep-bin` 把 `rg` 安装在 Python 环境的 scripts 目录，同一目录里还有 Server 自己的 `python`、`pytest`、`ruff`。把整个 scripts 目录放上 PATH 会让模型在用户项目里执行的 `python`、`pytest` 解析到 Ello 的解释器。因此只暴露 `rg`：

```python
def link_bundled_tools(directory: Path) -> Path:
    """在 directory 中建立只指向 bundled `rg` 的符号链接并返回 directory。

    bundled rg 由 `shutil.which("rg", path=sysconfig.get_path("scripts"))` 定位；找不到时只创建空目录。
    链接已存在且指向同一目标时不改动；否则以临时名创建后 `os.replace`，多个进程同时调用也安全。
    """
```

装配根把返回的目录追加到 PATH 末尾：系统和项目的可执行文件优先，找不到 `rg` 时回退到 bundled 版本。装配根不删除继承来的 PATH 中已有的条目，所以在已激活 Ello venv 的 shell（开发时的 `uv run`）里，venv 仍然在 PATH 上，这是调用方自己的环境。远端和容器环境可以直接预装 `rg`。

## 文件布局

- 修改 `environment/base.py`：`FileSystem` 增加 `remove`、`rename`、`make_dir`；`Commands` 增加 `spawn`；新增 `Process`、`ProcessOutput`、`PROCESS_BUFFER_CHARS`；`Environment` 增加 `aclose`。
- 新增 `environment/_process.py`：`LocalProcess`（读取协程、字符缓冲、stdin、`kill`）与 `terminate_group`。
- 修改 `environment/local.py`：删除 `_terminate`，`run` 改用 `terminate_group`；`LocalCommands` 增加 `spawn`、进程追踪与 `aclose`；`LocalEnvironment.aclose` 委托给 `LocalCommands`。
- 修改 `environment/__init__.py`：导出新增的公共对象。
- 修改 `session/session.py`：`Session` 保存它构造的 Environment，`close` 中调用 `aclose`。

## 测试

单元测试直接在 `tmp_path` 上使用 `LocalEnvironment`，不写假的 Environment。

正常：

- 相对/绝对路径解析、父目录自动创建、`list` 深度、非 UTF-8 内容、非零退出、`run` 输出截断标记。
- `remove`：文件、符号链接（目标保留）、含文件的目录、含指向外部目录的符号链接的目录（外部内容保留）。`rename`：文件、目录、自动创建 `new_path` 父目录，返回新位置的 `EntryInfo`。`make_dir`：新建返回 `True`，再次调用返回 `False`。
- `spawn("echo a; sleep 0.2; echo b >&2")`：两次带游标的 `read` 依次得到 `a\n`、`b\n`，第二次 `next_offset == 4`；`wait()` 返回 0 后 `read(4).exit_code == 0`。
- `spawn("read x; echo got:$x")`：`write_stdin("hi\n")` 后 `wait()` 为 0，输出为 `got:hi\n`。`spawn("cat")`：`close_stdin()` 后 `wait()` 为 0。
- `env`：传入 `{"PATH": "/usr/bin:/bin", "X": "1"}` 时 `run` 与 `spawn` 的子进程都只看到这些变量；`env=None` 时继承 `os.environ`；`envs=` 覆盖同名变量。
- PATH：`link_bundled_tools(tmp_path / "bin")` 只包含 `rg` 一个条目，且是指向 scripts 目录中 `rg` 的符号链接；重复调用结果不变。以 `env={"PATH": f"/usr/bin:/bin:{bin_dir}"}` 构造的环境中 `command -v rg` 成功、`command -v pytest` 不指向 scripts 目录。工具测试的 fixture（`tests/unit/agent/tools/conftest.py`）用同样的 PATH 构造 Environment。

边界：

- 产生 1.5M 字符输出的进程结束后 `read(0)`：`dropped == 500_000`，`len(text) == 1_000_000`，`next_offset == 1_500_000`。
- `read(total, timeout=0.2)` 在没有新输出时约 0.2 秒后返回空文本；进程在等待中退出时立即返回且 `exit_code` 非 None。
- 输出远超管道容量（`yes | head -c 5000000`）且调用方从不读取时，`wait()` 仍能返回。
- `spawn("sleep 100 & echo started")`：bash 退出后 `wait()` 返回，`sleep` 的 pid 不再存在。
- `remove`/`rename`/`make_dir` 的错误路径：不存在、目标已存在（含悬空符号链接）、父路径是文件。

非法输入：`list(depth=0)`、`read(-1)`、`read(total + 1)` 抛 `ValueError`；`close_stdin` 后 `write_stdin` 抛 `BrokenPipeError`；进程退出后 `write_stdin` 抛 `BrokenPipeError`，`close_stdin` 不抛。

下游失败：`spawn(cwd="missing")` 抛 `FileNotFoundError`，`LocalCommands` 不追踪任何进程；`aclose` 后 `spawn` 抛 `RuntimeError`，`run` 仍可用。

取消与终止：

- `run` 超时与取消时进程组被杀（子进程也被终止），`CancelledError` 传播。
- `kill()`：`spawn("trap '' TERM; sleep 100 & sleep 100")` 被 `kill` 后约 2 秒返回，组内所有 pid 都已不存在；`wait()` 返回 `-9`。普通 `sleep 100` 被 `kill` 后 `wait()` 返回 `-15`。
- `kill()` 幂等；两个协程同时 `kill` 都返回且只有一次终止过程；`kill` 的调用方被取消后进程仍被终止。
- 取消等待中的 `wait()` 或 `read(timeout=)` 后进程仍在运行。
- `aclose()`：两个后台进程（其中一个忽略 SIGTERM）在返回时都已结束；重复 `aclose()` 立即返回。
- `Session.close` 后，会话中由后台 bash 启动的进程不再存在（经 `Session` 公共接口的集成测试）。

## 不做

- pty：后台进程以管道交互已覆盖 dev server、watch、长测试；全屏交互程序需要终端仿真，另行设计。
- 任意信号：唯一调用方是取消与关闭，见 [Process](#process)。
- 远端 Environment：端口不变，实现随远端部署形态设计。
- 后台进程的持久化与 Server 崩溃后的回收：进程随 Server 退出而结束；崩溃后遗留进程的识别、任务的 `uncertain` 状态属于后台任务持久化。
- 追踪 `run` 在正常结束后遗留的子进程：需要在每次 `run` 结束时杀进程组，会改变前台 `bash` 中 `cmd > log &` 的现有行为；长期运行的进程应使用后台执行。
- `write` 的原子替换：与本次扩展无关，现有调用方不依赖。
