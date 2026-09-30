# Environment

状态：已确认，Phase 2 实现 `LocalEnvironment`；T1 增加 `env` 参数、改为经 `EnvironmentFactory` 注入，并修正 PATH。

Environment 是工具读写文件和运行命令的执行环境端口。Agent 和工具只依赖端口，不区分本机、远端 Server 或托管 sandbox。结构参考 E2B python-sdk 的 `sandbox.files` / `sandbox.commands`，只保留 coding agent 有真实调用方的部分。

## 包与依赖

```text
ello_server/environment/
├── __init__.py   # Environment、FileSystem、Commands、EntryInfo、FileType、CommandResult、LocalEnvironment、link_bundled_tools
├── base.py       # 端口与数据类型
└── local.py      # LocalEnvironment：本机文件与子进程
```

端口和数据类型同时被 Agent 工具和各实现使用，因此放在独立的顶层包，与 `models/` 的 `ModelResolver` 同理。Agent 只导入 `ello_server.environment` 的公共入口。实现由装配根按部署 profile 选定，经 Session 的 `EnvironmentFactory`（`Callable[[Path], Environment]`，见 [Session](session.md#公共契约)）按会话的执行目录构造；测试和 SDK 调用方直接构造 `LocalEnvironment`。`session/` 不导入 `LocalEnvironment`。

Environment 按会话绑定：`create_agent(definition, runtime, environment=...)` 接收一个实例，Agent 生命周期内不变。`AgentRuntime` 是可被多个 Agent 共享的 Engine 级依赖，不持有 Environment。

## 端口

```python
class Environment(Protocol):
    @property
    def cwd(self) -> Path: ...          # 执行目录
    @property
    def files(self) -> FileSystem: ...
    @property
    def commands(self) -> Commands: ...
```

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

- 相对路径以 `cwd` 为基准解析，绝对路径原样使用；完全信任执行，不限制在执行目录内。
- `read(format="text")` 按 UTF-8 解码，非法字节以 `errors="replace"` 替换；二进制判断由工具负责。
- `write` 自动创建父目录并覆盖已有文件，返回写入后的 `EntryInfo`。
- `list(depth)` 中 `depth` 必须 ≥ 1；不跟随符号链接目录。
- `remove`、`rename`、`make_dir` 按 E2B 签名（`remove(path) -> None`、`rename(old, new) -> EntryInfo`、`make_dir(path) -> bool`）在出现调用方时加入。

### Commands

```python
type OutputHandler = Callable[[str], None | Awaitable[None]]


class Commands(Protocol):
    async def run(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,          # 缺省为 Environment.cwd
        envs: Mapping[str, str] | None = None,  # 合并到继承的环境变量之上
        timeout: float | None = None,           # 秒；None 不限制
        max_output_bytes: int = 1_048_576,      # 每个流保留的上限
        on_stdout: OutputHandler | None = None,
        on_stderr: OutputHandler | None = None,
    ) -> CommandResult: ...


@dataclass(frozen=True)
class CommandResult:
    stdout: str
    stderr: str
    exit_code: int
```

- 命令以 `bash -c <cmd>` 执行（非登录 shell），stdin 为 `/dev/null`，子进程在独立进程组中运行。
- **非零退出码不抛异常**，直接返回 `CommandResult`；对 agent 来说非零退出是常态，由调用方判断。这是与 E2B `CommandExitException` 的有意差异。
- 输出按 UTF-8 增量解码（`errors="replace"`）。回调收到全部输出；结果中每个流超过 `max_output_bytes` 时保留头尾各一半，中间替换为 `\n[... N bytes omitted ...]\n`。截断只发生在这里一处，调用方传入自己的上限。
- 超时：向进程组发送 SIGTERM，2 秒后仍未退出则 SIGKILL，抛出 `TimeoutError`。
- 取消：同样终止进程组，然后让 `CancelledError` 原样传播。
- 后台进程、stdin 写入、信号、pty 在出现真实调用方时设计，届时参考 E2B 的 `run(background=True) -> CommandHandle`。

## 错误

Environment 抛 Python 内置异常，不定义平行异常树：`FileNotFoundError`、`IsADirectoryError`、`NotADirectoryError`、`PermissionError`、`FileExistsError`、`TimeoutError`。远端实现把自身协议错误映射到同一组异常；连接类失败使用 `C2xxx` 错误码的 `ElloError`。工具在边界把这些异常转换为 `ToolError`（见[工具通用约定](../tools/README.md#错误)）。

## LocalEnvironment

```python
LocalEnvironment(cwd: Path, *, env: Mapping[str, str] | None = None)
```

- `cwd` 必须是已存在的目录，构造时解析为绝对路径；不存在时抛 `FileNotFoundError`，不是目录时抛 `NotADirectoryError`。
- `env` 是子进程的完整环境变量；`None` 表示继承 Server 进程的 `os.environ`，在构造时取一次快照。`Commands.run(envs=)` 合并在它之上。
- 文件操作通过 `asyncio.to_thread` 执行；子进程使用 `asyncio.create_subprocess_exec("bash", "-c", cmd, start_new_session=True)`。
- `LocalEnvironment` 不再修改 PATH。

| 参数 | 调用方 |
| --- | --- |
| `env=None` | 测试、SDK 调用方 |
| `env={...继承的环境, PATH 末尾追加 run/bin}` | 本机 profile（[装配根](assembly.md#local-profile-的-environment)） |
| `env=白名单` | claw profile（C2）：缺省 `PATH`、`HOME`、`LANG`、`TZ`、`TERM`，加 `[environment] pass_env`（决策 Q7） |

### PATH 与 bundled rg

Server 依赖 `ripgrep-bin` 把 `rg` 安装在 Python 环境的 scripts 目录，同一目录里还有 Server 自己的 `python`、`pytest`、`ruff`。把整个 scripts 目录放上 PATH 会让模型在用户项目里执行的 `python`、`pytest` 解析到 Ello 的解释器（ENV-2）。因此只暴露 `rg`（决策 Q8）：

```python
def link_bundled_tools(directory: Path) -> Path:
    """在 directory 中建立只指向 bundled `rg` 的符号链接并返回 directory。

    bundled rg 由 `shutil.which("rg", path=sysconfig.get_path("scripts"))` 定位；找不到时只创建空目录。
    链接已存在且指向同一目标时不改动；否则以临时名创建后 `os.replace`，多个进程同时调用也安全。
    """
```

装配根把返回的目录追加到 PATH 末尾：系统和项目的可执行文件优先，找不到 `rg` 时回退到 bundled 版本。装配根不删除继承来的 PATH 中已有的条目，所以在已激活 Ello venv 的 shell（开发时的 `uv run`）里，venv 仍然在 PATH 上，这是调用方自己的环境。远端和容器环境可以直接预装 `rg`。

## 测试

- 单元测试直接在 `tmp_path` 上使用 `LocalEnvironment`，不写假的 Environment。
- 覆盖：相对/绝对路径解析、父目录自动创建、`list` 深度、非 UTF-8 内容、非零退出、输出截断标记、超时后进程组被杀（子进程也被终止）、取消时进程组被杀且 `CancelledError` 传播。
- `env`：传入 `{"PATH": "/usr/bin:/bin", "X": "1"}` 时子进程只看到这些变量（`env` 输出中没有 `_API_KEY`）；`env=None` 时继承 `os.environ`；`run(envs=)` 覆盖同名变量。
- PATH：`link_bundled_tools(tmp_path / "bin")` 只包含 `rg` 一个条目，且是指向 scripts 目录中 `rg` 的符号链接；重复调用结果不变。以 `env={"PATH": f"/usr/bin:/bin:{bin_dir}"}` 构造的环境中 `command -v rg` 成功、`command -v pytest` 不指向 scripts 目录。
- 工具测试的 fixture（`tests/unit/agent/tools/conftest.py`）用同样的 PATH 构造 Environment，使 grep、glob 测试不依赖运行测试的 shell 是否已激活 venv。
