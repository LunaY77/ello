# daemon 与 Launcher

状态：已实现（实例锁、run/ 与 socket 路径、ShutdownController、启动器 `ello-server daemon`、`serve --profile local` 的启动与收尾、TS 侧的 Launcher 与 `runDaemonCommand`；TUI 入口接入 `ello daemon` 随 TUI 实现）；serve 中的记忆与定时任务启停随各自的模块加入。`LOCAL.environment` 尚未调用 `prepare_run_dir`（exec 先创建 `run/` 时权限由之后的 serve 或启动器收紧）。本机 profile 的进程层：daemon 的实例锁、脱离终端、身份、信号与退出码，以及 TS 侧的 Launcher 和 `ello daemon` 命令。停止与 drain 的领域语义属于 [Engine](engine.md#停止与-drain)；socket 监听、握手和连接属于传输层；协议方法的字段属于[协议](../protocol/README.md)。

目标：用户执行 `ello` 时自动发现或启动唯一的共享 daemon；Client 退出后 daemon 继续运行；两个 Client 同时首次启动，最终只有一个 daemon（[架构 §3.4、§5.1、§7](../design/architecture.md)）。

## 职责与边界

本模块拥有：

- **实例锁** `<home>/run/daemon.lock`：本机 profile 的 Server 进程在整个生命周期内持有它（`flock`），同一 `ELLO_HOME` 至多一个；锁文件内容即 daemon 身份（pid、daemon ID、启动时间）。
- **启动器** `ello-server daemon`：幂等地确保 daemon 在运行。已在运行时立即返回 0；否则以脱离终端的方式启动 `serve --profile local`，等到 socket 可连接后返回 0；失败时非零退出并在 stderr 写出根因。
- **本机 serve 的进程规则**：`serve --profile local` 在构造任何资源前取得实例锁、准备 `run/` 与 socket 路径、处理残留 socket、安装信号处理、按固定顺序收尾，以及它的退出码。
- **ShutdownController**：把信号和 `server.shutdown` 请求统一成"drain 或强制停止"，驱动 Engine 的 `drain`/`stop`。
- **Launcher**（TS，`@ello/client/node`）：解析 `ELLO_HOME`、健康握手探测、必要时调用启动器、返回已完成握手的连接；失败时给出可以直接打印的根因。
- **`ello daemon start|status|stop`** 命令的实现（TS）；`ello` 入口（`@ello/tui`）只做分派。

不负责：

- Engine 的 drain/stop 语义、运行终态（[Engine](engine.md)）；
- Unix socket 上的 WebSocket 服务、连接收发、慢连接（[传输层](transport.md)，`ello/transport/`）；握手字段（协议层）；
- `server.info`、`server.shutdown` 的请求与响应字段（协议层；本文件只写 daemon 对它们的语义需求，见[对协议与传输层的需求](#对协议与传输层的需求)）；
- 发布后的 `ello-server` 安装位置（打包发布设计；本文件只预留查找顺序）；
- 系统服务（launchd/systemd）、远端连接、空闲自动退出、自动升级（见[不做](#不做)）。

依赖：

```text
@ello/tui  cli.ts ── argv[0] == "daemon" ──> @ello/client/node  runDaemonCommand
           └─ 启动 TUI ──────────────────> @ello/client/node  connectLocalDaemon
                                                 │ spawn（探测失败时）
                                                 v
ello-server daemon（启动器，ello.daemon.start）
                                                 │ spawn，setsid
                                                 v
ello-server serve --profile local（cli/serve.py，见传输层）
  -> ello.daemon：InstanceLock、prepare_run_dir、prepare_socket_path、ShutdownController
  -> assembly.build(LOCAL, paths) -> Engine -> ProtocolServer -> TransportServer
```

`ello/daemon/` 只依赖标准库、`assembly.Paths` 和 `engine.Engine`（ShutdownController 调用 `drain`/`stop`）；不导入 `transport/`、`protocol/`。

## 公共契约

### 目录与文件

```text
$ELLO_HOME/
├── logs/
│   ├── ello.log                 # Loguru（装配根配置），daemon 与 exec 共用
│   └── daemon.stderr.log        # daemon 进程的 stdout/stderr：装配前的错误和未捕获异常
└── run/                         # 0700，属主为当前用户
    ├── bin/rg                   # 装配根
    ├── daemon.sock              # 0600，仅在 daemon 监听期间存在
    └── daemon.lock              # 0600，实例锁；内容为 daemon 身份 JSON
```

`assembly.Paths` 增加三个属性（只描述位置，不创建）：

| 属性 | 值 | 消费方 |
| --- | --- | --- |
| `daemon_socket` | `run / "daemon.sock"` | 本机 serve 的监听地址；启动器的就绪探测 |
| `daemon_lock` | `run / "daemon.lock"` | `InstanceLock`；启动器判断锁是否空闲 |
| `daemon_stderr` | `logs / "daemon.stderr.log"` | 启动器重定向 daemon 的 stdout/stderr，失败时读取尾部 |

TS 侧按同一布局由 `ELLO_HOME` 推出路径（见 [Launcher](#launcher)），不经过 Python。

### `ello.daemon`

导出 `InstanceLock`、`DaemonIdentity`、`InstanceLockedError`、`prepare_run_dir`、`prepare_socket_path`、`ShutdownController`、`ShutdownMode`、`main`（启动器入口）。

```python
# daemon/lock.py
class DaemonIdentity(BaseModel):
    """锁文件中的 daemon 身份；只在锁被持有时可信。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    pid: int
    daemon_id: str          # secrets.token_hex(16)，每次取得锁时新生成
    started_at: AwareDatetime


class InstanceLockedError(Exception):
    """同一 ELLO_HOME 的实例锁已被另一个进程持有。"""

    identity: DaemonIdentity | None     # 锁文件可解析时为持有者身份


class InstanceLock:
    """本机 Server 的实例锁：进程存活期间持有，进程退出（含 kill -9）时由内核释放。"""

    identity: DaemonIdentity

    @classmethod
    def acquire(cls, path: Path) -> Self:
        """以 O_RDWR|O_CREAT（0600）打开并 flock(LOCK_EX|LOCK_NB)，成功后把新身份写入文件。

        Raises:
            InstanceLockedError: 锁已被持有。
            OSError: 文件无法打开（例如 PermissionError），原样抛出。
        """

    @staticmethod
    def is_free(path: Path) -> bool:
        """以只读方式试探加锁并立即释放；文件不存在视为空闲。"""

    @staticmethod
    def read_identity(path: Path) -> DaemonIdentity | None:
        """读取锁文件内容；不存在、为空或无法解析时为 None。不判断锁是否被持有。"""

    def release(self) -> None:
        """释放锁并关闭文件；不删除锁文件。"""
```

| 对象 | 消费方 |
| --- | --- |
| `DaemonIdentity.pid` | `ello daemon status` 显示；`ello daemon stop` 的信号目标与"进程已退出"判断；启动器超时报错中的持有者 |
| `DaemonIdentity.daemon_id` | 握手的 `daemon_id`（传输层从 `InstanceLock.identity` 取得）；`stop` 用它核对锁文件与所连 daemon 是同一实例 |
| `DaemonIdentity.started_at` | `ello daemon status` 的运行时长 |
| `InstanceLock.acquire` | 本机 serve 启动的第一步 |
| `InstanceLock.is_free` | 启动器：子进程因锁被占而退出后，判断是否需要重试 |
| `InstanceLock.read_identity` | 启动器的超时报错；TS 侧按同一 JSON 格式直接读取文件 |
| `InstanceLockedError` | 本机 serve 以退出码 3 结束（见[退出码](#退出码)） |

锁文件是 JSON 一行：`{"pid": 4242, "daemon_id": "…", "started_at": "2026-10-01T08:00:00Z"}`。写入方式是 `ftruncate(0)` 后 `pwrite`，不用临时文件加 rename：rename 会换掉被锁的 inode。读取方必须容忍空文件或半行（返回 None）。kill -9 之后文件内容残留，**只有在 socket 可连接（持有者存活的证据）时才信任其中的 pid**。

`daemon_id` 每次启动都变：Engine 的 revision 不持久化，daemon 重启后 Client 必须重新订阅；Client 用握手中的 `daemon_id` 是否变化来判断这一点。"哪个 `ELLO_HOME`"由握手中的 `ello_home` 表达，不由 `daemon_id` 表达。

```python
# daemon/paths.py
def prepare_run_dir(run: Path) -> None:
    """创建 run/（0700）；已存在时要求是当前用户拥有的真实目录，权限不是 0700 时改为 0700。

    Raises:
        PermissionError: run/ 是符号链接、不是目录、或属主不是当前有效用户；消息含路径与属主 uid。
    """


def prepare_socket_path(socket: Path) -> None:
    """在持有实例锁的前提下清理 socket 路径：残留的 socket 文件直接删除。

    Raises:
        ValueError: 路径编码后超过 103 字节（macOS 的 sun_path 上限 104 含结尾 NUL）；消息给出长度和建议（缩短 ELLO_HOME）。
        FileExistsError: 路径存在但不是 socket（普通文件、目录）；不删除。
    """
```

`prepare_run_dir` 的调用方：本机 serve（取锁之前）、启动器（读写锁文件之前）。`LOCAL.environment` 在 `build` 中创建 `run/bin` 时也调用它，保证 exec 先创建 `run/` 的情况下权限同样正确。`prepare_socket_path` 只由本机 serve 在 bind 之前调用。

持有实例锁本身就证明不存在另一个监听者，所以残留 socket 不需要"先 connect 再删除"的试探（区别于不加锁的实现）。

```python
# daemon/shutdown.py
type ShutdownMode = Literal["drain", "force"]


class ShutdownController:
    """一个 Server 进程的停止请求：第一次请求决定 drain 或强制，drain 期间的 force 请求升级为强制。"""

    def request(self, mode: ShutdownMode, *, timeout: float | None = None) -> None:
        """登记停止请求；同步、幂等，可在信号回调和协议请求处理中调用。

        timeout 只对第一次 drain 请求有效：传给 engine.drain(timeout)。
        """

    def install_signals(self, loop: asyncio.AbstractEventLoop) -> None:
        """SIGTERM、SIGINT 经 loop.add_signal_handler 接入：第一次 request("drain", timeout=SIGNAL_DRAIN_TIMEOUT)，之后 request("force")。"""

    async def requested(self) -> ShutdownMode:
        """等待第一次停止请求并返回它的模式；已有请求时立即返回。"""

    async def run(self, engine: Engine) -> ShutdownMode:
        """等待第一次请求后执行 engine.drain(timeout) 或 engine.stop()；drain 期间收到 force 时调用 engine.stop()。
        返回时 Engine 已 stopped，全部会话已关闭；返回值是最终生效的模式（drain 中升级过即为 "force"）。"""
```

| 对象 | 消费方 |
| --- | --- |
| `request("drain")` | `server.shutdown(mode="drain")`；`server.shutdown(mode="reject")` 检查通过后（此时没有活动运行，drain 立即完成） |
| `request("force")` | `server.shutdown(mode="force")` |
| `install_signals` | 本机 serve；claw server 复用同一规则 |
| `requested` | serve：停止请求到达后先停定时任务，再进入 `run`（定时任务必须在 drain 之前停止，见[定时任务的装配](schedule.md#装配)） |
| `run` | serve 的主协程：它返回即进入收尾；返回值决定记忆 drain 的期限 |

`SIGNAL_DRAIN_TIMEOUT = 5 s`。第一次 SIGTERM/SIGINT 是有期限的 drain：5 s 内结束的运行正常完成，其余被中断并写出 `cancelled`；第二次等于 `stop --force`。信号通常来自系统关机或容器停止，它们会在自己的期限后 SIGKILL，先写出确定的终态比多等更重要。`ello daemon stop --drain` 走协议，不设期限。不处理 SIGHUP：daemon 由 `setsid` 脱离终端，收不到终端挂断；前台调试时 SIGHUP 按默认行为终止进程，之后的恢复与 kill -9 相同。

### 启动器 `ello-server daemon`

```text
ello-server daemon
```

没有参数（出现任何参数：退出码 2）。`app.py` 把 `daemon` 子命令分派给 `ello.daemon.main(argv) -> int`。

| 常量 | 值 | 含义 |
| --- | --- | --- |
| `START_TIMEOUT` | 20 s | 从开始到 socket 可连接的期限（冷启动 import 加 `Engine.start` 打开有未交付输入的会话） |
| `POLL_INTERVAL` | 50 ms | 就绪探测间隔 |
| `STDERR_TAIL` | 最后 20 行 | 失败时附在根因后面的 `daemon.stderr.log` 片段，只取本次启动写入的部分 |
| `STDERR_LOG_LIMIT` | 1 MiB | 启动前 `daemon.stderr.log` 超过它时先截断为空 |

| 退出码 | 含义 | stdout / stderr |
| --- | --- | --- |
| 0 | daemon 已在运行，或已启动并可连接 | stdout 一行：`daemon running (pid 4242)` 或 `daemon started (pid 4242)` |
| 1 | 启动失败 | stderr：根因（见[启动器流程](#启动器流程)），不输出 traceback |
| 2 | 参数错误 | stderr：用法 |

"可连接"只表示 socket 接受了连接：协议版本是否兼容由 Launcher 在握手中判断。启动器不实现协议客户端。

### 退出码

本机 serve（`ello-server serve --profile local`，由启动器或开发者前台启动）：

| 退出码 | 含义 | 启动器的处理 |
| --- | --- | --- |
| 0 | 经 ShutdownController 正常停止 | 不会在启动期间出现 |
| 1 | 未捕获异常（traceback 写入 stderr 与 Loguru） | 失败，报告根因 |
| 2 | 监听前的配置、路径或权限错误（`build` 的 `ValueError`、`OSError`，`prepare_*` 与 `listen_unix` 的错误），stderr 一行 `error: <文案>` | 失败，报告根因 |
| 3 | 实例锁已被持有，stderr 一行 `error: another daemon holds <lock>（pid N）` | 不是失败：另一个进程正在启动或已在运行，继续等待（见启动器流程） |
| 被信号终止 | 例如 SIGKILL、SIGSEGV | 失败，根因写 `daemon was killed by signal N during startup` |

### Launcher

位于 `@ello/client` 的 `node` 子路径导出（`@ello/client/node`）：它使用 `node:child_process`、`node:fs`，不能进入浏览器包。Client 包的 Unix transport 与握手是它的下层。

```ts
/** 本机 daemon 的位置；与 Python 的 Paths 使用同一布局。 */
export interface LocalDaemonTarget {
  readonly home: string;        // ELLO_HOME 的绝对路径（realpath；不存在时为 path.resolve 的结果）
  readonly socket: string;      // <home>/run/daemon.sock
  readonly lock: string;        // <home>/run/daemon.lock
}

/** ELLO_HOME（非空时）或 ~/.ello；只读环境变量，不访问文件系统以外的状态。 */
export function resolveLocalDaemon(env?: NodeJS.ProcessEnv): LocalDaemonTarget;

/** 连接本机 daemon 并完成握手；必要时启动它。失败只抛 LauncherError。 */
export function connectLocalDaemon(options?: {
  readonly env?: NodeJS.ProcessEnv;
  readonly start?: boolean;     // 缺省 true；ello daemon status/stop 传 false
  readonly reconnect?: boolean; // 缺省 true；透传给 ElloClient，ello -p 与 ello daemon status/stop 传 false
}): Promise<ElloClient>;        // 已完成握手与 server.info 的 Client（TS Client 的 ElloClient）

/** 根因可以直接打印的 Launcher 失败；message 不含堆栈，可能多行（附 daemon 日志尾部）。 */
export class LauncherError extends Error {}

/** `ello daemon <args>` 的实现；返回退出码。 */
export function runDaemonCommand(
  argv: readonly string[],
  io: { stdout: NodeJS.WritableStream; stderr: NodeJS.WritableStream; env?: NodeJS.ProcessEnv },
): Promise<number>;
```

| 对象 | 消费方 |
| --- | --- |
| `resolveLocalDaemon` | `connectLocalDaemon`、`runDaemonCommand`；TUI 定位 `ELLO_HOME/tui/`（与 Launcher 的解析一致） |
| `connectLocalDaemon` | TUI 入口（启动顺序的"Launcher 连接"一步）；`runDaemonCommand` 的 status/stop（`start: false`） |
| `LauncherError` | TUI 入口：`instanceof LauncherError` 时打印 `message`，退出码 1；其余异常是缺陷，打印堆栈 |
| `runDaemonCommand` | TUI 入口：第一个位置参数为 `daemon` 时调用，`process.exitCode` 取返回值 |

不导出失败种类枚举：两个消费方都只打印文案。App 不调用这些函数，它执行 `ello daemon start`（见[对 App 的契约](#对-app-的契约)）。`ElloClient` 与它的构造方式见 [TS Client 的 Launcher 接入](client.md#launcher-接入)：Launcher 用只打开 socket、从不启动 daemon 的 `unixConnector`，探测失败的分类基于 `ConnectError.failure`，返回的实例之后自己断线重连。

### `ello daemon` 命令

```text
ello daemon start
ello daemon status
ello daemon stop [--drain | --force]
```

| 命令 | 行为 | 退出码 |
| --- | --- | --- |
| `start` | `connectLocalDaemon()` 成功后关闭连接，stdout 打印 `daemon running (pid N)` | 0 成功；1 `LauncherError` |
| `status` | 不启动 daemon；见[status](#status) | 0 运行中；1 无响应或不兼容；3 未运行 |
| `stop` | 不启动 daemon；见[stop](#stop) | 0 已停止或本来未运行；1 被拒绝或失败；130 等待时被 Ctrl-C |
| 其他子命令、`--drain` 与 `--force` 同时给出 | stderr 打印用法 | 2 |

`status` 的 3 与 LSB 的"程序未运行"一致，方便脚本判断。

## 行为规则

### 本机 serve 的启动与收尾

`serve --profile local` 的入口（`cli/serve.py`，见[传输层](transport.md#ello-server-serve)）按下列顺序执行；每一步失败都按[退出码](#退出码)结束，已取得的锁随进程退出释放：

1. `paths = Paths.from_env()`；`prepare_run_dir(paths.run)`。
2. `lock = InstanceLock.acquire(paths.daemon_lock)`：在 `build` 之前，保证锁被占时不读配置、不打开存储、不配置日志。
3. `assembly = build(LOCAL, paths)`；`engine = Engine(assembly.deps, assembly.state, hooks=assembly.hooks)`：钩子为开启的记忆服务与 Trace 管线，都关闭时为空（[Memory §8.3](memory.md#83-进程入口)、[可观测性](observability.md#接入点)）。
4. `asyncio.run(main())`，`main` 中：
   1. `await engine.start()`：打开有待交付输入的会话（[Engine](engine.md)）；`assembly.memory` 不为 None 时 `await assembly.memory.start()`；`await assembly.schedules.start(engine)`（[定时任务](schedule.md#装配)）。
   2. `controller.install_signals(loop)`。
   3. 构造 `ServerContext`（`daemon_id = lock.identity.daemon_id`）与 `ProtocolServer`，`await protocol.start()`。
   4. `prepare_socket_path(paths.daemon_socket)`；`await transport.listen_unix(paths.daemon_socket)`：在 0700 的 `run/` 中绑定，随后 `chmod 0600`，两步之间没有其他用户可以进入该目录。不修改 umask：umask 是进程级的，此时恢复出的会话可能已经在运行工具，它们创建的文件与子进程会继承被改掉的 umask。
   5. 日志 `daemon ready`（字段 `pid`、`daemon_id`、`socket`）。
   6. `await controller.requested()`；`await assembly.schedules.stop()`；`mode = await controller.run(engine)`：drain 期间继续接受连接和握手，Client 可以观察和中断；新建会话由 Engine 拒绝（`SERVER_DRAINING`）。
   7. 收尾，顺序固定，每步在 `finally` 中：删除 socket 文件（新的 Launcher 立即看到"未运行"并可以开始启动）→ `await transport.aclose()`（已有连接以 1001 going away 关闭，关闭前发送缓冲中已有的帧先发出，见[传输层的关闭](transport.md#关闭)）→ `await protocol.aclose()` → `assembly.memory` 不为 None 时 `await assembly.memory.drain(...)`（`mode` 为 drain 时 `MEMORY_STOP_TIMEOUT = 5` 秒，force 时 0 秒；未完成的抽取下次启动继续，见 [Memory §8.3](memory.md#83-进程入口)）→ `await assembly.close()` → `lock.release()`。记忆的 drain 排在关闭传输层之后：Client 不必为后台抽取多等，新的启动器在这几秒内看到锁被持有，按[启动器流程](#启动器流程)轮询等待，锁释放后立即启动新 daemon。`assembly.close()` 排在记忆之后：抽取还要写数据库与 trace。
   8. 第 4.1–4.6 步抛出时，同样按第 7 步的顺序收尾已经开始的部分；Engine 未经 `controller.run` 停止时，在删除 socket 文件之前先 `await engine.stop()`。
5. 退出码 0。

在第 4.4 步之前监听不存在，所以"socket 可连接"意味着 Engine 已经完成恢复并开始处理。删除 socket 文件发生在持有实例锁期间，所以删掉的一定是本进程的 socket。

前台启动（开发者直接执行 `serve --profile local`）走同一流程：它同样取得实例锁，与 daemon 互斥；日志仍写 `logs/ello.log`。

### 启动器流程

```text
prepare_run_dir(run)
deadline = now + START_TIMEOUT
loop:
  connect(socket) 成功                -> 打印 running，退出 0
  lock 被持有（not is_free）          -> sleep(POLL_INTERVAL)；超过 deadline -> 失败 A
  否则 spawn 子进程，等待以下之一：
    connect(socket) 成功              -> 打印 started，退出 0
    子进程退出码 3                    -> 回到 loop（另一个启动者赢了锁）
    子进程以其他方式退出              -> 失败 B
    超过 deadline                     -> 失败 C（不杀子进程）
```

- spawn：`subprocess.Popen([sys.executable, "-m", "ello", "serve", "--profile", "local"], start_new_session=True, stdin=DEVNULL, stdout=log, stderr=log, cwd="/", close_fds=True)`，`log` 以追加模式打开 `daemon.stderr.log`，并记下打开时的文件长度作为本次启动的起点。`start_new_session` 即 `setsid`：daemon 成为新会话的首进程，没有控制终端，不随 Launcher 所在终端的 SIGINT/SIGHUP 退出；启动器退出后它由 init 收养，不需要二次 fork。
- 环境：子进程继承启动器的全部环境变量（本机 profile 的 Environment 继承进程环境，见[装配根](assembly.md#local-profile-的-environment)），`ELLO_HOME` 由 Launcher 显式设置为解析后的绝对路径。
- 工作目录 `/`：daemon 不应占住某个项目目录；会话的执行目录来自会话记录。
- 失败 A：`daemon lock <lock> is held by pid N but <socket> does not accept connections after 20s; see <logs>/ello.log`（pid 取自 `read_identity`，取不到时写 `unknown pid`）。
- 失败 B：`daemon exited with code N during startup` 或 `daemon was killed by signal N during startup`，下一行起附本次写入的 `daemon.stderr.log` 最后 20 行，末行 `log: <daemon.stderr.log 路径>`。
- 失败 C：`daemon did not accept connections on <socket> within 20s (pid N)`，附同样的日志尾部。子进程不被杀掉：它可能只是恢复较慢，之后的 Launcher 会连上它；它持有锁，不会出现第二个 daemon。
- 并发：两个启动器同时 spawn 时，两个子进程只有一个取得锁；另一个在读取配置和打开存储之前以退出码 3 结束，它的启动器回到循环，随后连上胜者。任何时刻至多一个进程持有锁并监听。

### Launcher

`connectLocalDaemon` 的流程：

1. `target = resolveLocalDaemon(env)`。socket 路径超过 103 字节时直接抛 `LauncherError`（同 `prepare_socket_path` 的文案）。
2. **探测**：连接 `target.socket` 并完成握手，连接加握手期限 `PROBE_TIMEOUT = 2 s`。按结果分类：

| 探测结果 | 动作 |
| --- | --- |
| 握手成功，`ello_home` 等于 `target.home` | 返回连接 |
| 握手成功，`ello_home` 不同 | `LauncherError`：`<socket> is served by a daemon for <其 home>`（只在符号链接或挂载变化时出现） |
| 握手失败：协议版本不兼容 | `LauncherError`：`daemon at <socket> speaks protocol <a> (server <v>); this client needs <b>. Run "ello daemon stop --drain" and retry.`。不启动 daemon |
| `ENOENT`、`ECONNREFUSED` | `start` 为 true 时进入第 3 步；否则抛"未运行"（调用方 status/stop 自行处理） |
| `EACCES`、`EPERM` | `LauncherError`：`permission denied: <socket>`，附 `run/` 的属主 uid 与权限。不启动 daemon |
| 连接成功但握手超时 | `LauncherError`：`daemon at <socket> (pid N) is not responding; run "ello daemon stop --force"`。不启动 daemon |
| 其他错误 | `LauncherError`：`cannot connect to <socket>: <code> <message>` |

3. **启动**：按[查找顺序](#ello-server-的查找顺序)得到命令，`spawn(cmd, [...args, "daemon"], { env: {...env, ELLO_HOME: target.home}, stdio: ["ignore", "ignore", "pipe"] })`，等待它退出，不设 Launcher 自己的超时（启动器自带 `START_TIMEOUT`；`uv run` 首次同步依赖的时间不应被截断）。
   - 退出码 0：回到第 2 步再探测一次；此时 `ENOENT`/`ECONNREFUSED` 视为失败，文案 `daemon reported ready but <socket> refuses connections`。
   - 非 0：`LauncherError`，`message` 为启动器 stderr 的全文（已是根因加日志尾部）。
   - spawn 本身失败（`ENOENT`）：`LauncherError`：`cannot find ello-server: <尝试过的位置>`。
4. 任何路径都不会让 Launcher 启动第二个启动器或直接启动 serve；唯一性完全由实例锁保证。

### `ello-server` 的查找顺序

1. **`ELLO_SERVER`**：环境变量给出可执行文件的绝对路径时直接使用，不带额外参数；不可执行时报 `cannot find ello-server: ELLO_SERVER=<path> is not executable`，不回退到后面的位置。用于把 Client 与 Server 分别安装的场景（ello-bench 的容器 bundle：`/opt/ello/bin/ello-server`）。
2. **随包捆绑**：TODO（打包发布设计）。安装包内的固定相对位置，存在即使用。
3. **开发检出**：从 `@ello/client` 包所在目录向上查找含 `python/pyproject.toml` 的仓库根，命令为 `uv run --project <root>/python ello-server`。找到仓库根但 `uv` 不在 PATH 上时报 `cannot find ello-server: uv is not installed (dev checkout at <root>)`。
4. **PATH**：`ello-server`。

开发检出排在 PATH 之前：同一检出的 Client 与 Server 版本一致，避免连到全局安装的旧版本。启动器以 `sys.executable -m ello` 拉起 serve，所以长期运行的 daemon 进程树里没有 `uv`。改动 Server 代码后需要 `ello daemon stop` 再启动，daemon 才会使用新代码。

### status

`connectLocalDaemon({start: false})` 后调用 `server.info`，读取锁文件中的 `pid`、`started_at`：

```text
daemon running
  pid        4242
  daemon id  3f9c…
  server     0.1.0 (protocol 1)
  home       /home/u/.ello
  socket     /home/u/.ello/run/daemon.sock
  uptime     2h 13m
  sessions   3 open, 1 running
```

- 锁文件中的 `daemon_id` 与握手不同（理论上不会发生）：pid 一行显示 `unknown`。
- 未运行：stdout `daemon not running`，退出码 3。锁被持有但 socket 不可连接时追加一行 `lock held by pid N (starting or stuck); see <logs>/ello.log`。
- 握手超时、不兼容、权限错误：打印 Launcher 的根因，退出码 1。

### stop

先探测（不启动），按结果分支：

| 状态 | 无参数 | `--drain` | `--force` |
| --- | --- | --- | --- |
| 未运行 | `daemon not running`，0 | 同左 | 同左 |
| 运行中、没有活动运行 | `server.shutdown(drain)`，等待退出，0 | 同左 | `server.shutdown(force)`，等待退出，0 |
| 运行中、有活动运行 | `server.shutdown(reject)` 被拒绝：列出活动会话，提示 `use --drain to wait or --force to interrupt`，1 | `server.shutdown(drain)`：打印活动会话，`waiting for N running sessions…`，等待退出，0 | `server.shutdown(force)`，等待退出，0 |
| 不兼容或握手超时 | 打印根因并提示 `--drain`/`--force`，1 | 向锁文件 pid 发 SIGTERM（5 s 期限的 drain），等待退出 | SIGTERM 两次（等于 force），等待退出 |

- "活动运行"指 `SessionStatus.state` 不是 `idle` 的已打开会话（`running` 或手动 `compacting`）。仅有待交付输入或后台任务的会话不算；停止时后台任务被取消、其进程组被终止（[Engine 的关闭](engine.md#关闭)）。
- 无参数时 Client 不先查询再决定：判断在 Server 内完成（`reject` 模式），避免查询与停止之间开始新运行的竞态。
- **等待退出**：先等连接关闭，再以 `process.kill(pid, 0)` 每 100 ms 轮询，直到 `ESRCH`。`--force` 的等待期限 `FORCE_GRACE = 10 s`，到期后 SIGKILL 并打印 `daemon did not exit within 10s; killed (pid N)`，之后的恢复同 kill -9。`--drain` 与无参数不设期限。
- 发信号前核对：只在 socket 可连接（持有者存活）且握手成功时使用 `daemon_id` 相同的锁文件 pid；握手失败的两行只能依据"socket 可连接"，这时 pid 取自锁文件，其写入早于监听，所以可信。
- Ctrl-C 等待中：stderr `stopped waiting; the daemon keeps draining (pid N)`，退出码 130。drain 一旦开始不能撤销；需要中断时再执行 `stop --force`。
- 已在 drain 的 daemon 再收到 `stop`：无参数和 `--drain` 只等待退出；`--force` 升级为强制。

### 恢复与残留

| 场景 | 行为 |
| --- | --- |
| daemon 被 kill -9 | 锁由内核释放；socket 文件残留。下一个 Launcher 探测得到 `ECONNREFUSED`，启动新 daemon；新 daemon 取锁后删除残留 socket 并监听。`Engine.start` 恢复有待交付输入的会话；崩溃前正在运行的那一轮在会话被打开时修补为 `interrupted`，工具不重放（[Session](session.md)、[Engine](engine.md#打开时恢复)） |
| socket 文件残留且被其他用户占有、或路径是目录/普通文件 | serve 以退出码 2 结束，启动器报失败 B，文案指出路径和文件类型；不删除非 socket 文件 |
| 锁文件残留 | 无影响：锁状态由 `flock` 决定，文件内容只在持有者存活时被信任 |
| `run/` 权限过宽（例如 0755） | serve 与启动器改为 0700 |
| `run/` 属于其他用户或是符号链接 | 启动器与 serve 都拒绝（`PermissionError`），文案含路径与属主 uid |
| 锁文件不可打开（`EACCES`） | serve 以退出码 2 结束；启动器在 `is_free` 处得到同样的错误，直接失败，文案含路径 |
| daemon 进程存在但卡住 | 探测得到握手超时：Launcher 不启动新 daemon，提示 `stop --force` |
| 系统重启 | 锁与 socket 都失效（socket 文件残留同 kill -9）；下一次 `ello` 正常拉起 |

### 与 `ello -p` 的关系

Server 端的 exec 入口已删除，本机的全部运行都经过 daemon；非交互运行由 Client 端的 `ello -p` 经 Launcher 发起（[非交互模式](print-mode.md)）。会话级 `flock`（`SESSION_LOCKED`，B2009）仍在：它防止两个 daemon 进程（例如不同 `ELLO_HOME` 指向同一会话目录的情形）同时写一个会话。

### 版本

- 协议版本不兼容：握手失败，Launcher 报告双方版本并提示 `ello daemon stop --drain`（见上表）。不自动停止或替换 daemon。
- 协议兼容、Server 版本不同：照常连接；`status` 显示 Server 版本。
- TODO（升级）：自动 drain 旧 daemon 并启动新版本。需要先由打包发布确定"新版本"如何被发现。

### 日志

- daemon 的 Loguru 日志与 exec 相同：`logs/ello.log`（装配根配置），记录 `daemon ready`、收到的停止请求及模式、drain 结果、收尾。
- `daemon.stderr.log` 只接收装配前的错误和未捕获异常；它的唯一读者是启动器的失败报告和排障的用户。

## 对协议与传输层的需求

本文件不定义字段名，只规定语义；对方按此写 fake。

**握手**（[协议](../protocol/README.md)已列出的 `daemon_id`、`ello_home`）：

- 本机 profile 中 `daemon_id = lock.identity.daemon_id`；其他 profile 自行生成，每个进程一个。
- `ello_home` 为 `realpath(paths.home)`。
- 版本不兼容的失败对 Client 可区分（错误码或独立的失败类型），并携带 Server 的协议版本和 Server 版本，供 Launcher 写出提示。

**`server.info`**：返回已打开会话的列表，每项至少含会话 ID、`status.state`、执行目录和标题（可空）。消费方：`ello daemon status`、`stop` 被拒绝时的列表（也可以直接取拒绝错误的 data）。

**`server.shutdown(mode)`**，`mode ∈ {"reject", "drain", "force"}`，缺省 `"reject"`：

- `reject`：在同一个同步段内检查 `engine.list()` 中是否有 `status.state != "idle"` 的会话；有则返回 `SERVER_BUSY`（B2012），data 为活动会话列表（同 `server.info` 的项）；没有则 `controller.request("drain")`。
- `drain`、`force`：`controller.request(mode)`。
- 响应在请求登记后立即返回，不等待 drain 完成；Client 通过连接关闭和进程退出得知结束。
- Server 正在 drain 时再次调用：`reject` 和 `drain` 返回成功（不改变状态），`force` 升级。

新增错误码：

| 错误码 | 枚举名 | 含义 |
| --- | --- | --- |
| `B2012` | `SERVER_BUSY` | 有活动运行，停止请求未指定 drain 或 force；data 列出活动会话 |

**传输层**（已由[传输层](transport.md)实现）：
- 本机 serve 的启动与收尾顺序按[本机 serve 的启动与收尾](#本机-serve-的启动与收尾)；`serve` 对其他 profile 的行为不在本文件范围内。
- 关闭连接在 `controller.run` 返回之后，使用 1001。
- 握手阶段需要的 `daemon_id` 由入口传入，传输层不读锁文件。
- Python 测试客户端 `tests/protocol_client.py`（[传输层的测试客户端](transport.md#测试客户端)）。

**Engine**：drain 进行中调用 `stop()` 必须可行：状态直接置为 `stopped`，中断仍在运行的会话，正在等待的 `drain` 随之返回 `False`。

## 对 Client 的需求

`connectLocalDaemon` 建立在 Client 包的 Unix transport 和握手之上，需要它的连接错误保留 Node 的 `code`（`ENOENT`、`ECONNREFUSED`、`EACCES`、`EPERM`），握手失败中"版本不兼容"与"超时"可以区分，并能取得 Server 报告的版本。Client 的重连在发现 `daemon_id` 变化时丢弃全部订阅状态、重新订阅（协议没有 `last_revision` 续传，见[协议 v1](../protocol/README.md#握手)）。以上由 [TS Client](client.md) 满足：`ConnectFailure` 的 `transport.code`、`timeout`、`rejected`（`A0010` 的 `error.data`），以及重连后的 `restarted` 重新订阅。

## 对 App 的契约

App 的 Tauri 主进程执行 `ello daemon start`（`ello` 从 PATH 查找），满足：

- 幂等：已在运行时立即退出 0；否则启动、完成握手后退出 0。
- 失败时退出 1，stderr 是可直接显示的根因（含 daemon 日志尾部）。
- 并发调用安全：多个 App 窗口和 TUI 同时执行时只产生一个 daemon。
- 耗时上限约为启动器的 `START_TIMEOUT`（20 s）加一次探测；开发检出首次执行 `uv run` 可能更久。App 的命令超时应不小于 30 s。

## 文件布局

```text
python/packages/ello/src/ello/
├── app.py                     # 分派：exec -> cli.main；daemon -> daemon.main；serve -> cli.serve_main（传输层）
├── assembly/build.py          # Paths 增加 daemon_socket、daemon_lock、daemon_stderr
├── assembly/profiles.py       # LOCAL.environment 调用 prepare_run_dir
├── daemon/
│   ├── __init__.py            # 公共导出
│   ├── lock.py                # InstanceLock、DaemonIdentity、InstanceLockedError
│   ├── paths.py               # prepare_run_dir、prepare_socket_path
│   ├── shutdown.py            # ShutdownController、ShutdownMode
│   └── start.py               # main：启动器流程
└── errors/__init__.py         # SERVER_BUSY = "B2012"、ServerBusyError

python/tests/
├── unit/daemon/               # lock、paths、shutdown（Engine fake）、start 的错误文案
└── integration/daemon/
    ├── conftest.py            # daemon_home：短路径临时 ELLO_HOME；结束时 SIGKILL 残留进程并断言不存在
    ├── fake_openai.py         # 线程内 HTTP 服务：按脚本返回 chat completions 流，可挂起某次请求
    ├── test_start.py
    ├── test_stop.py
    ├── test_recovery.py
    └── test_permissions.py

client/packages/client/
├── package.json               # exports 增加 "./node"
└── src/node/
    ├── index.ts               # resolveLocalDaemon、connectLocalDaemon、LauncherError、runDaemonCommand
    ├── target.ts              # ELLO_HOME 与路径
    ├── server-command.ts      # ello-server 的查找顺序
    ├── launcher.ts            # 探测、启动、分类
    ├── daemon-command.ts      # start、status、stop
    └── *.test.ts

client/packages/tui/src/cli.ts # argv[0] == "daemon" -> runDaemonCommand；否则 connectLocalDaemon
```

删除：`app.py` 中"daemon transport not implemented"的提示和 `TODO(phase-3)`。

## 测试要点

集成测试都是真实进程：每个测试一个 `daemon_home`（`tempfile.mkdtemp(dir="/tmp")`，保证 socket 路径不超长），配置文件只含一个指向 `fake_openai` 的 `openai`/`chat` 档案（离线，进入 `make check`）。fixture 结束时读锁文件 pid，存活则 SIGKILL，并断言 `os.kill(pid, 0)` 抛 `ProcessLookupError`；测试中启动的所有进程都登记到 fixture。驱动协议用传输层提供的 Python 测试客户端（[`ProtocolClient`](transport.md#测试客户端)）。

- 正常：
  - `ello-server daemon` 退出 0，stdout `daemon started (pid N)`；socket 为 0600，`run/` 为 0700；锁文件 pid 等于该进程，握手的 `daemon_id` 等于锁文件的 `daemon_id`。
  - 再次执行，退出 0，stdout `daemon running`，pid 不变。
  - 连接、创建会话、断开（模拟 Client 退出）后 daemon 仍在，重新连接后会话可以订阅。
  - SIGTERM 后进程以 0 退出，socket 文件已删除，锁空闲。
- 并发：同时执行 5 个 `ello-server daemon`，全部退出 0，只有一个 serve 进程存活，握手得到的 `daemon_id` 相同；`daemon.stderr.log` 中出现退出码 3 的落败者行，数目等于 spawn 次数减一。
- 停止（`fake_openai` 让一次请求挂起，造成活动运行）：
  - `server.shutdown(reject)` 返回 `B2012`，data 列出该会话；daemon 继续运行，运行未受影响。
  - `drain`：释放挂起的请求后运行以 `completed` 结束，然后进程退出 0。
  - `force`：运行以 `cancelled` 结束（`run.ended` 已写入），模型返回的 `bash sleep 30` 进程组已不存在，进程退出 0。
  - drain 期间再发 `force`：立即中断并退出。drain 期间 `session.create` 返回 `B2011`。
  - 有活动运行时 SIGTERM：约 5 s 后运行以 `cancelled` 结束，进程退出 0；SIGTERM 后立即再发一次：不等 5 s 直接中断。
  - 记忆补抽（`fake_openai` 让抽取请求挂起）：一个会话完成一轮后 `stop --drain`，Client 连接在抽取挂起期间已以 1001 关闭、socket 已删除；进程在约 5 s 后退出 0，`memory/.state.json` 的 `pending` 含该会话；再次启动后 `fake_openai` 收到该会话的抽取请求。`force` 时进程不为抽取等待。
- 恢复：
  - 运行中（`fake_openai` 先返回一次 `bash` 调用写标记文件，第二次请求挂起）SIGKILL daemon；再执行启动器，新 daemon 删除残留 socket 并监听；打开该会话，最后一轮为 `interrupted`，标记文件只有一行，`fake_openai` 没有收到重放该工具调用的请求。
  - kill -9 前已 accepted、未交付的输入在新 daemon 中交付一次。
- 非法输入与边界：`ello-server daemon extra` 退出 2；`ELLO_HOME` 使 socket 路径超过 103 字节时退出 1，文案含长度；socket 路径是目录时退出 1 且目录仍在；配置文件非法时退出 1，根因含 `config.toml:` 与日志尾部。
- 权限（以 root 运行时跳过）：`run/` 为 0755 时启动后变为 0700；`run/` 是符号链接时拒绝；锁文件 0000 时退出 1 且文案含路径。
- 下游失败：serve 在 `Engine.start` 中抛错（注入非法 SQLite 文件）时启动器失败 B，附日志尾部；没有进程残留。
- 单元：`ShutdownController` 用 Engine fake 验证 drain、force、drain 中升级、重复请求幂等；`InstanceLock` 在同一进程两次 acquire 抛 `InstanceLockedError` 且 `identity.pid` 为本进程；`read_identity` 对空文件和半行返回 None。

TS（Vitest，真实进程，用开发检出的 `uv run`；进入 `pnpm --dir client test`）：

- 两个 `connectLocalDaemon()` 并发调用，握手的 `daemon_id` 相同，系统中只有一个 serve 进程。
- 子进程中调用 `connectLocalDaemon()` 后退出，daemon 仍可握手。
- socket 文件残留、daemon 已死：连接成功（新 daemon 拉起）。
- socket 被 `chmod 000`：抛 `LauncherError`，文案含 `permission denied`，没有新的 spawn。
- 用 fake 握手 Server（Node `net` 加协议 fixture）返回不兼容版本：`LauncherError` 文案含双方版本，没有 spawn。
- `ello daemon status` 在未运行时退出 3；`stop` 在未运行时退出 0；`stop --drain --force` 退出 2；`stop` 后进程不存在且 `status` 退出 3。
- 查找顺序：`ELLO_SERVER` 优先于开发检出，不可执行时报错；开发检出与 PATH 都存在时使用开发检出；都不存在时文案列出尝试过的位置。

`make test-live`（`tests/live/test_live_daemon.py`）：启动 daemon，经 socket 用真实模型完成一个写文件任务，`stop --drain` 后进程退出、文件内容正确。

## 不做

- 系统服务（launchd/systemd unit）：本机 daemon 由 Launcher 按需拉起即可满足"Client 退出后继续运行"；开机自启没有需求。
- 空闲自动退出：第一版明确不做（ADR-0003），daemon 只因显式停止、系统关闭或信号结束。
- 自动升级与版本不一致时的自动替换：需要打包发布先定义版本发现方式；见上方 TODO。
- Launcher 自己加锁：Node 没有原生 `flock`，跨语言再实现一套锁只会多一个失效模式；唯一性由 daemon 持有的实例锁保证。
- 单独的 pid 文件：锁文件已承载身份，且其可信性由锁状态决定，第二个文件只会多一种不一致。
- 就绪管道或 fd 传递：socket 可连接本身就是就绪信号，并且是 Launcher 真正需要的那个信号。
- `ello daemon status --json`、`restart`、`logs`：没有调用方。
- 为 daemon 清洗环境变量：本机 profile 是完全信任执行，Environment 继承进程环境；改变它属于配置设计。
- 新的 TCP 监听：本机只有 Unix socket（D16）。

