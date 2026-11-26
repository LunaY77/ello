# Environment

Environment（`ello_agent/environment/`）是工具读写文件和执行命令的执行环境端口。Agent 与内置工具只依赖端口协议，不直接耦合本机文件系统或子进程实现。

## 职责与边界

- **拥有**：路径解析与 `roots` 目录边界校验；文件读写与变更（`read`、`write`、`get_info`、`exists`、`list`、`remove`、`rename`、`make_dir`）；前台命令 `run`；后台进程 `spawn` 及其 `Process` 句柄（合并输出环形缓冲、stdin 管道、进程组终止）；`stop_process_group` 工具函数；`aclose` 回收全部由本实例 `spawn` 的后台进程组；`link_bundled_tools` 暴露随包附带的 `rg`。
- **不负责**：任务 ID、状态与完成通知（属于 `TaskRegistry`）；模型可见的读取游标与输出截断文案（见 [`bash`](../tools/bash.md)、[`bash_output`](../tools/bash_output.md)）；工作区环境变量白名单、凭据过滤与授权目录计算（由 Ello 服务 `ello.boundary` 决定并注入）；OS 级文件系统沙箱（`bash` 命令不运行在操作系统容器/沙箱内）；进程跨崩溃持久化与恢复。
- **依赖**：仅使用 Python 标准库（`asyncio`、`os`、`signal`、`shutil`、`sysconfig`），不依赖 Agent 或 Session。

## 包与导出

```text
ello_agent/environment/
├── __init__.py   # 公共导出：Environment、FileSystem、Commands、Process、ProcessOutput、
│                 # EntryInfo、FileType、CommandResult、OutputHandler、PROCESS_BUFFER_CHARS、
│                 # LocalEnvironment、link_bundled_tools、stop_process_group
├── base.py       # 端口 Protocol 与数据类型
├── local.py      # LocalEnvironment、LocalFileSystem、LocalCommands、link_bundled_tools
└── _process.py   # LocalProcess、输出缓冲、terminate_group、stop_process_group
```

Environment 按会话绑定：`create_agent(definition, runtime, environment=...)` 接收单个实例并在会话生命周期内持有；`Session` 通过 `EnvironmentFactory`（`Callable[[Path], Environment]`）构造它，并在 `Session.close()` 中调用 `aclose()`。

## 端口契约（`environment/base.py`）

```python
class Environment(Protocol):
    @property
    def cwd(self) -> Path: ...          # 执行目录绝对路径
    @property
    def platform(self) -> str: ...      # 运行环境平台标识
    @property
    def files(self) -> FileSystem: ...
    @property
    def commands(self) -> Commands: ...
    async def aclose(self) -> None: ... # 终止它 spawn 且仍在运行的全部进程组；幂等
```

### `FileSystem`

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

核心行为：

- 相对路径以 `cwd` 为基准解析，绝对路径直接使用；启用 `roots` 时校验解析后路径处于授权目录内（见 [LocalEnvironment](#localenvironment)）；
- `read(format="text")` 按 UTF-8 解码，非法字节替换为 `U+FFFD`；二进制判定由上层工具负责；
- `write` 自动创建父目录、覆盖写入，不转换换行符，返回写入后的 `EntryInfo`；
- `get_info` 对符号链接返回 `type=FileType.SYMLINK` 及 `symlink_target`，大小/权限/修改时间取自链接目标（悬空链接回退为 `lstat`）；
- `list(path, depth=1)` 按名称升序遍历 `depth` 层（`depth < 1` 抛 `ValueError`），不进入符号链接目录；
- `remove(path)` 删除文件、符号链接本身（不删目标）或递归删除目录（`shutil.rmtree`，不跟随符号链接）；不存在抛 `FileNotFoundError`；
- `rename(old_path, new_path)` 自动创建父目录并移动（同文件系统原子重命名，跨文件系统复制后删除）；`old_path` 不存在抛 `FileNotFoundError`，`new_path` 已存在（含悬空链接，`os.path.lexists`）抛 `FileExistsError`；
- `make_dir(path)` 递归建目录，新建返回 `True`，已存在目录返回 `False`，同名非目录抛 `FileExistsError`，父路径为文件抛 `NotADirectoryError`。

### `Commands`

```python
DEFAULT_MAX_OUTPUT_BYTES = 1_048_576
PROCESS_BUFFER_CHARS = 1_000_000
type OutputHandler = Callable[[str], None | Awaitable[None]]


class Commands(Protocol):
    async def run(
        self,
        cmd: str | Sequence[str],
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
        timeout: float | None = None,
        max_output_bytes: int = DEFAULT_MAX_OUTPUT_BYTES,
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

`run` 与 `spawn` 共用规则：

- 以 `bash -c <cmd>`（非登录 shell）在独立进程组（`start_new_session=True`）中运行，进程组 ID 等于 `bash` 的 PID；
- 环境变量为 `LocalEnvironment` 的基础 `env` 叠加调用方 `envs`；
- 输出按 UTF-8 增量解码，非法字节替换为 `U+FFFD`；
- **非零退出码不抛异常**，由调用方按 `exit_code` 判断；
- **无 OS 级文件系统沙箱**：`bash` 命令不受 `LocalFileSystem` 的 `roots` 拦截，子进程直接在宿主文件系统上执行，风险由服务的环境变量白名单/凭据过滤和工具权限审批（`ToolGate`）控制。

`run` 规则：

- stdin 绑定 `/dev/null`，stdout 与 stderr 分别捕获；
- 回调（`on_stdout` / `on_stderr`）收到全部增量输出；返回结果中单个流超过 `max_output_bytes`（默认 1 MiB）时保留头尾各一半字节，中间替换为 `\n[... N bytes omitted ...]\n`；
- 超时或取消时调用 `terminate_group` 终止整个进程组，随后抛出 `TimeoutError` 或传播 `CancelledError`；
- 正常结束时在 `bash` 退出且管道关闭后返回，不主动向进程组发信号。

`spawn` 规则：

- 立即返回 `Process`；`Environment` 已关闭时抛 `RuntimeError("Environment is closed")`；启动途中被取消时在 `asyncio.shield` 下等待创建完成并 `kill()` 整个进程组后再传播取消；
- stdin 为管道，stderr 合并进 stdout（`stderr=STDOUT`），无超时限制；
- 后台协程持续排空输出管道并写入最近 `PROCESS_BUFFER_CHARS = 1_000_000` 个字符的环形缓冲，防止管道写满阻塞子进程；
- 一旦 `bash` 进程退出（由自定义 `SubprocessStreamProtocol.process_exited` 捕获），立即对进程组发送 `SIGKILL` 清理残留子进程（如 `cmd &` / `nohup`），待管道读完后公开退出码。

### `Process`

```python
class Process(Protocol):
    async def read(self, offset: int = 0, *, timeout: float = 0) -> ProcessOutput: ...
    async def write_stdin(self, data: str) -> None: ...
    async def close_stdin(self) -> None: ...
    async def wait(self) -> int: ...
    async def kill(self) -> None: ...


@dataclass(frozen=True)
class ProcessOutput:
    text: str               # [max(offset, start), next_offset) 的输出
    next_offset: int        # 下一次读取的字符游标
    dropped: int            # offset 之后被环形缓冲丢弃的字符数
    exit_code: int | None   # 仅在进程退出、进程组清理且管道读完后非 None
```

- **游标**：从 `0` 起单调递增的累计字符数；`offset < 0` 或 `offset > total` 抛 `ValueError`；`timeout > 0` 且当前无新输出且进程仍在运行时最多等待 `timeout` 秒，超时返回空文本不抛异常；
- **stdin**：`write_stdin(data)` UTF-8 编码写入并 `drain`（不追加换行），stdin 关闭或进程退出抛 `BrokenPipeError`；`close_stdin()` 幂等；
- **结束与终止**：`wait()` 返回退出码（信号终止为 `-signum`）；`kill()` 在独立任务中终止整个进程组并等待退出与管道读完，多协程并发共享同一次终止且对调用方取消免疫，幂等。

## 进程组终止与 macOS `EPERM` 防护（`environment/_process.py`）

`_process.py` 提供两个进程组终止函数：

1. **`terminate_group(pid, exited)`**（供 `LocalCommands.run` 与 `LocalProcess.kill` 使用）：
   - 向进程组 `pid` 发送 `SIGTERM`，最多等待 `KILL_GRACE_SECONDS = 2.0` 秒让 `bash` 退出；
   - 在 `finally` 中调用 `_kill_remaining_group(pid)` 无条件发送 `SIGKILL` 清理仍存活的子进程，再等待 `exited()` 回收直接子进程。
2. **`stop_process_group(pgid, grace)`**（导出供服务外部子进程终止使用）：
   - 向独立进程组 `pgid` 发送 `SIGTERM`，在 `grace` 秒宽限内轮询 `os.killpg(pgid, 0)` 等待进程组彻底消失（返回 `ProcessLookupError`）；
   - 宽限到期仍未退出时调用 `_kill_remaining_group(pgid)` 发送 `SIGKILL` 并继续等待进程组消失；直接子进程的 `wait()` 回收由调用方负责。

**macOS `EPERM` 防护**：在 macOS 上，当进程组的最后一个成员正在退出时，`os.killpg` 可能短暂返回 `PermissionError`（`EPERM`），随后才返回 `ProcessLookupError`（`ESRCH`）。`_kill_remaining_group` 与 `stop_process_group` 在遇到 `PermissionError` 时**绝不重发终止信号**（防止误杀复用该 PGID 的新进程组），而是在 `KILL_GRACE_SECONDS`（2 秒）宽限内以 `os.killpg(pgid, 0)` 轮询探测：若很快变为 `ProcessLookupError` 则正常返回，否则传播原异常。

## `LocalEnvironment`

```python
LocalEnvironment(cwd: Path, *, env: Mapping[str, str] | None = None, roots: tuple[Path, ...] = ())
```

- **`cwd`**：构造时执行 `cwd.resolve(strict=True)`；不存在抛 `FileNotFoundError`，非目录抛 `NotADirectoryError`；
- **`env`**：子进程的完整环境变量；为 `None` 时取构造时刻的 `os.environ` 快照；`LocalEnvironment` 本身不修改 `PATH`。服务装配根和 `NativeHarness` 通过 `ello.boundary` 注入过滤后的 `env`（含凭据剔除与 `PATH` 末尾追加 `run/bin`）；
- **`roots`**：`LocalFileSystem` 的授权目录白名单（构造时全部 `resolve()`）。
  - 为空元组 `()` 时不限制路径范围（SDK 嵌入或全权限模式）；
  - 非空时，所有文件操作经 `_resolve(path)` 先规范化 `Path(os.path.normpath(self._cwd / path))`，再校验 `target.resolve().is_relative_to(root)` 是否命中任一授权根——同时阻止 `..` 路径穿越与指向授权目录之外的符号链接。越界时抛 `PermissionError("路径不在授权目录内")`（`exists()` 捕获并返回 `False`）。
  - 注意：`roots` 仅约束 `LocalFileSystem`，不构成 `bash` 命令的 OS 级沙箱。
- **`aclose()`**：标记已关闭（拒绝后续 `spawn`），并发 `kill()` 所有追踪中的 `LocalProcess` 并等待退出；幂等。

### Bundled `rg`（`link_bundled_tools`）

```python
def link_bundled_tools(directory: Path) -> Path: ...
```

Ello 服务通过 `ripgrep-bin` 随包安装 `rg` 于 Python 环境的 scripts 目录。为避免将整个 scripts 目录（含 Ello 自身的 `python`/`pytest`）暴露给子进程 `PATH`，`link_bundled_tools(directory)` 在指定目录（装配根默认 `<home>/run/bin`）中仅创建指向 `rg` 的符号链接：

- 通过 `shutil.which("rg", path=sysconfig.get_path("scripts"))` 查找 bundled `rg`，找不到时仅确保目录存在并返回；
- 链接已指向同一目标时不改动；否则通过 `.rg-<pid>` 临时符号链接加 `os.replace` 原子更新，多进程并发安全；
- 装配根将该目录追加到子进程 `PATH` 末尾，系统或项目自带的 `rg` 优先，缺失时回退到 bundled 版本。

## 错误约定

Environment 直接抛出 Python 标准异常，不定义平行异常树：

| 异常 | 场景 |
| --- | --- |
| `FileNotFoundError`、`IsADirectoryError`、`NotADirectoryError`、`FileExistsError` | 文件操作；`spawn` 的 `cwd` 不存在 |
| `PermissionError` | 文件系统权限不足，或路径超出 `LocalFileSystem` 的 `roots` 边界 |
| `TimeoutError` | `run` 超时 |
| `BrokenPipeError` | `write_stdin` 时 stdin 已关闭或进程已退出 |
| `ValueError` | `list(depth < 1)`；`Process.read` 的 `offset` 越界 |
| `RuntimeError` | `aclose()` 之后调用 `spawn` |
| 其他 `OSError` | 无法启动 `bash` 或底层 IO 错误 |

内置工具在边界层将这些异常转换为 `ToolError`（见[工具通用约定](../tools/README.md#错误)）。
