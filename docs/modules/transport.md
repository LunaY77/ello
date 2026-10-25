# 传输层

状态：已实现。Unix socket 监听（本机 daemon）、TCP 监听与 bearer token 认证（`ello-server serve --profile remote`）、`WebSocketPeer` 与测试客户端。`ello/transport/` 把 WebSocket 连接（本机 Unix socket、远端 TCP）接到[协议层](../protocol/README.md)，并提供进程入口 `ello-server serve`。线格式、握手、方法与通知属于协议层；本机进程的规则（实例锁、信号、启动与收尾顺序、退出码）属于 [daemon 与 Launcher](daemon.md)。容器部署（claw 镜像、compose）随 claw 部署实现。

## 职责与边界

本模块拥有：

- **监听**：Unix socket 上的 WebSocket（本机连接，`remote = False`）与 TCP 上的 WebSocket（远端连接，`remote = True`）；socket 文件的 0600 权限。
- **`Peer` 的实现**：出站帧上限的检查、发送背压与写超时、有期限的关闭。
- **连接处理**：每个连接 `connect`、逐帧 `receive`、结束时 `aclose`；拒绝二进制帧；连接日志。
- **关闭**：停止接受连接，以 1001 关闭全部连接，期限内发不出关闭帧的直接中止。
- **进程入口** `ello-server serve --profile local`（`cli/serve.py`）：按 [daemon 的启动与收尾](daemon.md#本机-serve-的启动与收尾)顺序组装装配根、Engine、协议层和本模块。
- **Python 测试客户端** `python/tests/protocol_client.py`：供传输层、daemon、远端认证、claw 部署与 Channel 的集成测试驱动协议。

不负责：

- 握手、认证调用、请求并发、订阅转发、广播、错误映射（协议层）；
- token 校验、TLS 证书的来源与默认 TLS 模式（远端认证）；
- 实例锁、信号、停止模式、退出码（daemon）；
- Client 侧的连接、重连与帧上限（TS Client）。

依赖：

```text
cli/serve.py ──> assembly、engine、protocol、transport、daemon
transport ──> protocol（ProtocolServer、Peer、PeerClosedError、FrameTooLargeError、MAX_INBOUND_FRAME、MAX_OUTBOUND_FRAME）
          ──> websockets（websockets.asyncio）
```

`transport/` 只导入 `protocol/` 与 `websockets`，不导入 `engine/`、`assembly/`、`daemon/`。进程入口放在 `cli/`，与 `exec` 并列：组装要导入几乎全部顶层包，放进 `transport/` 会让它从叶子包变成第二个装配点。

## 公共契约

### 依赖

`python/pyproject.toml` 的 `dependencies` 增加 `websockets==17.1`（要求 Python 3.11+），使用 `websockets.asyncio` 实现。本模块依赖它的以下行为，升级版本时显式修改版本号并重新运行传输层测试：

- `send` 在调用时同步把帧写入传输缓冲，之后在缓冲超过高水位时等待；因此并发调用的帧按调用顺序发出；
- 连接关闭后 `send` 抛 `ConnectionClosed`，`async for` 读循环正常结束（1000/1001）或抛 `ConnectionClosedError`；
- `serve(..., sock=)` 接受调用方已绑定的 Unix socket；`max_size` 超限时以 1009 关闭，非 UTF-8 文本帧以 1007 关闭。

### `ello.transport`

导出 `TransportServer`。

```python
# transport/server.py
WRITE_TIMEOUT = 60.0        # 一次 Peer.send 等待发送缓冲的上限（秒）；超过即中止连接
CLOSE_TIMEOUT = 2.0         # 关闭握手的期限（秒）；超过即中止连接
KEEPALIVE = 20.0            # TCP 连接的 ping 间隔与 pong 期限（秒）
MAX_QUEUE = 4               # 读循环停下时最多缓冲的入站帧数


class TransportServer:
    """一个进程的 WebSocket 监听：把每个连接交给同一个 ProtocolServer。"""

    def __init__(self, protocol: ProtocolServer, *,
                 write_timeout: float = WRITE_TIMEOUT, close_timeout: float = CLOSE_TIMEOUT) -> None: ...

    async def listen_unix(self, path: Path) -> None:
        """在 path 绑定 Unix socket、chmod 0600 并开始接受连接；连接的 remote 为 False。

        调用方保证 path 的父目录是当前用户拥有的 0700 目录且 path 不存在（daemon 的
        prepare_run_dir、prepare_socket_path）。本方法不修改 umask。

        Raises:
            OSError: bind 或 chmod 失败；已绑定的 socket 被关闭，文件被删除。
        """

    async def listen_tcp(
        self, host: str, port: int, *, ssl: SSLContext | None = None, app_dir: Path | None = None
    ) -> int:
        """在 host:port 开始接受连接并返回实际端口（port 为 0 时由系统分配）；连接的 remote 为 True。

        WebSocket 端点固定为 `/ws`（`WS_PATH`）；给出 app_dir 时其他 GET 路径从该目录提供 App 的 Web 构建产物。
        ssl 不为 None 时由本进程终止 TLS（WSS）；为 None 时监听明文 WS，TLS 由前置的反向代理终止。

        Raises:
            ValueError: protocol.context.authenticator 为 None：远端连接必须认证。
            OSError: 端口被占用等 bind 失败。
        """

    async def aclose(self) -> None:
        """停止接受连接，以 1001 关闭全部连接（每个最多 close_timeout 秒，超时中止），等待全部连接处理结束。幂等。"""
```

| 对象 | 消费方 |
| --- | --- |
| `TransportServer(protocol)` | `cli/serve.py`（`local` 与 `remote` 两个 profile）；传输层集成测试 |
| `listen_unix` | 本机 serve（`paths.daemon_socket`）；集成测试 |
| `listen_tcp` | `serve --profile remote`；`tests/integration/transport/test_tcp.py`（token、路径、静态文件、自签证书的 TLS、执行目录限制） |
| `aclose` | serve 收尾中删除 socket 文件之后的一步（[daemon](daemon.md#本机-serve-的启动与收尾)）；测试 |
| `write_timeout`、`close_timeout` | 只有测试传入：慢连接与关闭场景需要亚秒级的期限才能进入 `make check` |
| `CLOSE_TIMEOUT` | 停止时间预算（见[serve](#ello-server-serve)），claw 部署据此设 `stop_grace_period` |

`listen_tcp` 在没有 `Authenticator` 时拒绝启动：远端连接是完全信任执行，未认证的 TCP 监听等于把执行环境交给网络上的任何人。本机 profile 不调用它（daemon 不新增 TCP 监听）。

### 监听参数

两种监听都调用 `websockets.asyncio.server.serve`（Unix socket 经 `sock=` 传入已绑定的 socket），参数如下：

| 参数 | Unix socket | TCP | 理由 |
| --- | --- | --- | --- |
| `max_size` | `MAX_INBOUND_FRAME`（32 MiB） | 同左 | 协议的入站上限，见[帧上限](#帧上限) |
| `max_queue` | `MAX_QUEUE`（4） | 同左 | 读循环停下时的入站缓冲上限为 4 帧（最多约 128 MiB）；缺省的 16 帧在 32 MiB 上限下可达 512 MiB |
| `write_limit` | 缺省（32 KiB） | 同左 | 发送缓冲的高水位；`send` 超过它时等待，形成背压 |
| `compression` | None | None | 见[不做](#不做) |
| `ping_interval`、`ping_timeout` | None | `KEEPALIVE_INTERVAL`（20 s）、同左 | 见[慢连接与死连接](#慢连接与死连接) |
| `close_timeout` | `close_timeout` | 同左 | websockets 自己的关闭期限；本模块另以 `wait_for` 兜底（见[关闭](#关闭)） |
| `open_timeout` | 缺省（10 s） | 同左 | HTTP 升级的期限；之后的握手期限 `HANDSHAKE_TIMEOUT` 属于协议层 |
| `server_header` | None | None | 不向未认证的对端暴露 Python 与 websockets 版本 |
| 请求路径 | 不检查 | `/ws` | Unix socket 上接受任意路径（TS Client 用 `/`）；TCP 只在 `/ws` 上升级，其他路径的升级请求 404，普通 GET 按 `app_dir` 提供静态文件 |
| `ssl` | — | `listen_tcp(ssl=)` | 见[远端与认证](#远端与认证) |

## 远端与认证

`ello-server serve --profile remote` 读取用户层 `config.toml` 的 `[remote]`（[配置](config.md)），在 `host:port` 上监听：

- **认证**：单一静态 bearer token，`StaticTokenAuthenticator`（`ello.protocol.auth`）。token 来自 `[remote].token_env` 指定的环境变量（缺省 `ELLO_REMOTE_TOKEN`），不写进配置文件；短于 16 个字符时拒绝启动。握手的 `token` 缺失得到 `A0005`，不匹配得到 `A0009`（比较用 `hmac.compare_digest`），之后连接以 1008 关闭。过期与多用户 token 不做，需要时实现另一个 `Authenticator`。
- **TLS**：给出 `tls_cert` 与 `tls_key` 时本进程终止 TLS（WSS）。否则监听明文 WS：只允许 loopback 地址，TLS 由前置反向代理终止；容器内绑定 `0.0.0.0` 并由宿主机反向代理时，必须显式设 `allow_plaintext = true`。
- **workspace**：`ServerContext.default_cwd` 为 `[remote].workspace`。远端 `session.create` 不给 `cwd` 时使用它；给出的 `cwd` 必须在 workspace 之内，否则 `A0006`。文件补全只能浏览 workspace 之内；握手的 `ello_home` 为 null，不暴露 Server 的路径。
- **同源 App**：给出 `app_dir`（App 的 `dist/`）时，普通 GET 由 `transport/static.py` 提供：`/assets/` 下带内容哈希的文件长期缓存，其他没有扩展名的路径返回 `index.html`（不缓存），路径离开 `app_dir` 时 404。Web 版因此不需要另外的静态站点，`location` 推导出的 `/ws` 就是 WebSocket 端点。
- **就绪**：监听后在 stderr 打印 `listening on ws[s]://<host>:<port>/ws`（端口为 0 时是系统分配的端口），启动脚本与测试按这一行等待。
- **退出码**：0 正常停止；2 为配置或监听错误（没有 `[remote]`、workspace 不是目录、没有 token、token 太短、证书无法加载、`app_dir` 没有 `index.html`、非 loopback 的明文监听、端口被占用）；3 为同一 ELLO_HOME 已有实例。远端 profile 与本机 profile 共用实例锁：同一个 ELLO_HOME 只能有一个 Server 写会话文件。

### 帧上限

| 方向 | 上限 | 执行位置 | 超过时 |
| --- | --- | --- | --- |
| 入站 | `MAX_INBOUND_FRAME` = 32 MiB | websockets `max_size` | 以 1009 关闭连接 |
| 出站 | `MAX_OUTBOUND_FRAME` = 129 MiB | `Peer.send` | 抛 `FrameTooLargeError`，什么都不写，连接保持；协议层的处理见[协议的并发、顺序与取消](../protocol/README.md#并发顺序与取消) |

两个常量由协议层定义并导出（[帧大小](../protocol/README.md#帧大小)），本模块只执行：

- **入站 32 MiB**：最大的合法请求是带图片的 `session.input`，单张图片上限 3.75 MB（base64 后约 5 MB），一条输入放得下五六张。入站上限同时决定一个未握手的对端能让 Server 缓冲多少数据（乘以 `MAX_QUEUE`），所以不按出站的需要放大。
- **出站 129 MiB**：`session.export` 的内容最多 64 MiB，JSONL 导出经 JSON 转义（引号、反斜杠）最多翻倍，加 1 MiB 余量；`session.read` 一页最多 16 MiB。TS Client 与 App 桥接的接收上限不小于它。出站数据由 Server 生成，放大它不扩大攻击面。
- **出站在传输层检查**：只有传输层拿到最终编码的字节。Markdown 导出中的控制字符被转义为 `\u00XX`（单字节变 6 字节），极端情况下会超过“最多翻倍”的估计；含多张图片的排队输入也可能让一个快照超限。超限的帧如果发出去，Client 以 1009 关闭连接，重连后再取同一个快照会再次超限，形成重连循环；在 Server 侧拒绝并转为错误，Client 得到确定的失败。

### Peer 的实现

```python
# transport/peer.py
class WebSocketPeer:
    """协议层 Peer 端口的 websockets 实现；每个连接一个。"""

    remote: bool

    async def send(self, frame: str) -> None:
        """编码为 UTF-8；超过 MAX_OUTBOUND_FRAME 时抛 FrameTooLargeError，不写入任何数据。
        否则 ws.send(data, text=True)，最多等待 write_timeout 秒：
        超时记 warning（conn、等待秒数、帧字节数），中止传输（不发关闭帧：发送缓冲已满），抛 PeerClosedError。
        websockets 的 ConnectionClosed 转为 PeerClosedError。"""

    async def close(self, code: int, reason: str) -> None:
        """ws.close(code, reason)，最多等待 close_timeout 秒，超时中止传输。幂等。"""
```

- **编码一次**：`frame.encode()` 的结果既用于长度检查，也直接交给 `ws.send(data, text=True)` 作为文本帧发送，不再由 websockets 编码第二次。
- **有界发送队列**就是 websockets 的发送缓冲：`send` 写入后若缓冲超过 `write_limit` 就等待 drain。没有另一层 `asyncio.Queue`：每个等待中的发送方本来就持有自己的帧，队列只会多一份拷贝。等待中的发送方数目由协议层限定（在途请求不超过 `MAX_INFLIGHT`，加每个订阅一个转发 task、一个广播 task）。
- **顺序**：帧按 `send` 的调用顺序进入缓冲，与完成顺序无关。协议层在响应的 `send` 返回之后才开始转发订阅，所以 `session.create`、`session.subscribe` 的响应先于该订阅的第一条 `session.event`；不需要显式的顺序屏障。
- `PeerClosedError`、`FrameTooLargeError` 由协议层定义（端口的一部分），都不是 `ElloError`：它们是连接内部的控制信号，由协议层的发送方捕获并处理（[协议的并发、顺序与取消](../protocol/README.md#并发顺序与取消)）。

### 连接处理

```python
async def _handle(self, ws: ServerConnection, *, remote: bool) -> None:
    peer = WebSocketPeer(ws, remote=remote, ...)
    with logger.contextualize(conn=<ws.id 的前 8 位>):
        connection = self._protocol.connect(peer)
        try:
            async for frame in ws:
                if isinstance(frame, bytes):
                    await peer.close(1003, "binary frames are not supported")
                    break
                await connection.receive(frame)
        except ConnectionClosedError:
            pass                                  # 对端异常断开、keepalive 超时、被中止
        except Exception:
            logger.exception("connection handler failed")
            await peer.close(1011, "internal error")
        finally:
            await connection.aclose()
```

- `receive` 在在途请求达到 `MAX_INFLIGHT` 时等待，读循环随之停止读取；websockets 在 `MAX_QUEUE` 帧后停止从 socket 读取，背压传到对端的发送方。
- `receive` 只在协议层缺陷时抛出（请求处理的异常已由协议层转为错误响应）：传输层把 traceback 写入 Loguru，以 1011 关闭这一个连接，其他连接不受影响。`aclose` 的异常同样只记日志。
- `logger.contextualize` 让协议层在该连接的请求 task 中写的日志都带 `conn` 字段（task 继承 contextvars）。连接建立记 debug（`conn`、`remote`、TCP 的对端地址），结束记 info（`conn`、关闭码、持续秒数）。
- `aclose` 开始之后才完成升级的连接，在处理函数入口直接以 1001 关闭，不调用 `connect`。

### 关闭码

Server 只使用下表中的关闭码。Client 不按关闭码区分重连策略（[TS Client 的断线与重连](client.md#断线与重连)）：握手被拒时 Client 在 1008 之前已收到错误响应，据此进入不可用、不自动重连；其余关闭一律退避重连。下表“Client 的处理”列是这条规则在各场景下的结果：

| 关闭码 | 发出方 | 场景 | Client 的处理 |
| --- | --- | --- | --- |
| 1001 going away | 传输层 | Server 停止（`aclose`） | 退避重连；自动重连不启动 daemon（[TS Client 的 Launcher 接入](client.md#launcher-接入)） |
| 1003 unsupported data | 传输层 | 收到二进制帧 | 只来自 Client 缺陷；退避重连 |
| 1006（本地合成） | — | 写超时中止、进程崩溃：没有关闭帧 | 退避重连 |
| 1007 invalid data | websockets | 文本帧不是合法 UTF-8 | 只来自 Client 缺陷；退避重连 |
| 1008 policy violation | 协议层 | 握手失败、握手前的请求、握手超时（[握手](../protocol/README.md#握手)） | 握手失败：先收到错误响应，进入不可用并显示错误，不自动重连；Client 不会在握手前发其他请求；握手超时只在 Client 卡住时出现，按断线重连 |
| 1009 message too big | websockets | 入站帧超过 `MAX_INBOUND_FRAME` | Client 在发送前检查（`ClientError("frame_too_large")`），正常不会出现；出现时退避重连 |
| 1011 internal error | websockets | keepalive 超时；连接处理中的未捕获异常 | 退避重连 |
| 1013 try again later | 协议层 | 广播队列溢出（[通知](../protocol/README.md#通知)） | 退避重连 |

## 行为规则

### 慢连接与死连接

| 对端状态 | 现象 | 结果 |
| --- | --- | --- |
| 读得慢但在读 | 发送缓冲时满时空，`send` 间歇等待 | 会话事件留在 Engine 的 `Subscription` 中合并；超过 `SUBSCRIPTION_BUFFER` 时该订阅以 `overflow` 结束，Client 重新订阅取新快照（[Engine 的订阅](engine.md#订阅)）。连接保持 |
| 停止读取（进程被挂起、事件循环卡死、网络中断而 TCP 未断） | 某次 `send` 等待超过 `WRITE_TIMEOUT` | 中止连接，其余等待中的 `send` 立即得到 `PeerClosedError`；Client 看到 1006，重连后重新订阅 |
| 空闲时消失（远端网络中断、NAT 超时） | 没有出站数据，写超时不会触发 | TCP：keepalive 在约 40 s 内以 1011 关闭。Unix socket：对端进程退出时内核关闭 socket，读循环立即结束 |

- **60 s**：慢不等于死。Client 渲染一个大快照、App 窗口被系统节流时，事件循环可能连续阻塞数秒；写超时只用来回收卡死连接的资源，内存上限由发送缓冲和等待中的帧数保证，不依赖它。
- **写超时与 keepalive 都需要**：实测 keepalive 的 ping 排在已满的发送缓冲之后，pong 期限不会触发，所以停止读取的对端只能由写超时发现；而空闲连接没有 `send`，只能由 keepalive 发现。
- **Unix socket 不开 keepalive**：本机没有半开连接，对端退出就是 EOF。被 Ctrl-Z 挂起的 TUI 在没有事件时保持连接，无害；有事件时由写超时处理，`fg` 后重连。
- **限制**：`WRITE_TIMEOUT` 约束一次 `send` 的总等待时间，不是"无进展"的时间。在低于约 2 MB/s 的远端链路上，一次超过 120 MiB 的导出会被当作卡死而断开，Client 重连后可以重试；本机 socket 的吞吐使这种情况不会出现。

### 关闭

`aclose()`：

1. 置关闭标志：之后完成升级的连接在处理函数入口以 1001 关闭。
2. 对已登记的每个连接并发执行 `peer.close(1001, "server shutting down")`。websockets 先发出缓冲中已有的帧，再发关闭帧；健康的 Client 因此收到关闭前已经写出的全部通知。期限 `close_timeout`，到期中止传输。
3. 每个监听 `server.close()` 后 `await server.wait_closed()`：停止 accept、拒绝仍在升级的连接（HTTP 503），等待全部连接处理函数返回（它们在 `finally` 中 `await connection.aclose()`）。

实测 websockets 自己的 `close_timeout` 在发送方卡在 drain 时不生效（关闭耗时十几秒），所以第 2 步以 `wait_for` 加中止兜底。`aclose` 的耗时上限约为 `close_timeout` 加仍在升级的连接的 `open_timeout`；后者只出现在 HTTP 升级卡住的连接上。

Unix socket 文件不由 `aclose` 删除：serve 在关闭传输层之前删除它（[daemon](daemon.md#本机-serve-的启动与收尾)），新的 Launcher 立即看到"未运行"。

### 并发、取消与恢复

- **连接之间**：每个连接有自己的发送缓冲与读循环，一个连接的 `send` 等待不影响其他连接。同一连接上的全部帧共用一个缓冲：一个会话的事件积压会让同一连接上其他会话的帧一起等待，这是单个 WebSocket 连接的固有顺序；会话之间在 Engine 内互不阻塞，慢的只是这个 Client 的接收。
- **取消**：连接结束时请求 task 的取消规则属于协议层（读类取消、写类 shield 到结束）。传输层只保证 `connection.aclose()` 在每个连接上恰好调用一次，且在 `TransportServer.aclose()` 返回之前完成。
- **恢复**：传输层没有持久状态。Server 重启后 Client 重连，握手得到新的 `daemon_id`，丢弃订阅状态并重新订阅。

### `ello-server serve`

```text
ello-server serve --profile local
```

`app.py` 把 `serve` 子命令分派给 `ello.cli.serve_main(argv) -> int`。`--profile` 必填，可选值目前只有 `local`；缺省、未知值或多余参数由 argparse 以退出码 2 结束。必填而不是缺省 `local`：容器里误启动一个本机 daemon（取锁、监听 `run/daemon.sock`）不会报错，却让 claw 的入口全部不可用。

`--profile local` 的启动与收尾顺序、退出码见 [daemon 的本机 serve](daemon.md#本机-serve-的启动与收尾)。它构造的 `ServerContext`：

| 字段 | 来源 |
| --- | --- |
| `engine` | `Engine(assembly.deps, assembly.state, hooks=assembly.hooks)` |
| `state`、`store`、`tools`、`schedules` | `assembly.state`、`assembly.store`、`assembly.tools`、`assembly.schedules` |
| `environment` | `assembly.deps.environment` |
| `config_for` | `assembly.config_for` |
| `user_config_path`、`library` | `paths.config`、`assembly.library` |
| `default_agent`、`default_cwd` | `LOCAL.default_agent`、`LOCAL.default_cwd`（None） |
| `daemon_id` | `lock.identity.daemon_id`（入口传入，传输层不读锁文件） |
| `ello_home` | `paths.home.resolve()`（握手的 `ello_home`，Launcher 用它核对） |
| `shutdown` | `ShutdownController` |
| `authenticator` | None（本机连接不认证） |
| `memory` | `assembly.memory`（随 Memory 的实现加入） |

claw server 入口在同一文件中增加 `claw` 分支，与 `local` 的差异：

| 维度 | `local` | `claw`（claw 部署补齐） |
| --- | --- | --- |
| 实例锁 | `InstanceLock.acquire`，失败退出 3 | 不取：容器内只有一个进程 |
| `daemon_id` | 锁文件身份 | 启动时 `secrets.token_hex(16)` |
| 监听 | `listen_unix(paths.daemon_socket)` | `listen_tcp(host, port, ssl=)`，参数来自 claw 的配置 |
| `authenticator` | None | 远端认证的实现 |
| Channel | 无 | `channel.start(engine)` 在 `engine.start()` 之前，`channel.stop()` 在 Engine 停止之后（[Channel](channel.md#启动与停止)） |
| 收尾 | 删除 socket 文件 → 关闭传输层 → … → 释放锁 | 关闭传输层 → … |

两个分支共用 `ServerContext` 的构造、`ShutdownController`（信号与 `server.shutdown`）、定时任务与 Memory 的启停顺序。停止时间预算：SIGTERM 的 drain 期限 `SIGNAL_DRAIN_TIMEOUT`（5 s）+ `CLOSE_TIMEOUT`（2 s）+ `MEMORY_STOP_TIMEOUT`（5 s）约 12 s，超过 Docker 缺省的 10 s，claw 的 compose 需要 `stop_grace_period: 15s`。

## 测试客户端

`python/tests/protocol_client.py`，只在测试中使用，不进入 `src/`。它直接收发协议 JSON，不做 schema 校验：测试需要观察原始帧（包括非法帧与错误响应）；需要类型时由测试用协议模型的 `TypeAdapter` 自行校验。

```python
class RpcError(Exception):
    """一条 JSON-RPC 错误响应。"""

    code: str
    message: str
    data: Any


class ProtocolClient:
    """一个协议连接：按 id 关联响应，按到达顺序收集通知。"""

    @classmethod
    async def unix(cls, path: Path, *, handshake: bool = True, token: str | None = None) -> Self: ...
    @classmethod
    async def tcp(cls, url: str, *, ssl: SSLContext | None = None,
                  handshake: bool = True, token: str | None = None) -> Self: ...
        # handshake=True 时连接后立即 handshake(protocol_version=1, token=token)，失败抛 RpcError

    handshake_result: dict[str, Any] | None

    async def request(self, method: str, params: dict[str, Any] | None = None, *, timeout: float = 10) -> Any:
        """发送请求并返回 result；错误响应抛 RpcError；连接在响应前关闭抛 ConnectionError。"""

    async def send_raw(self, frame: str | bytes) -> None:
        """原样发送一帧（非法 JSON、二进制帧、超大帧的测试）。"""

    async def notification(self, method: str | None = None, *, timeout: float = 10) -> dict[str, Any]:
        """返回下一条（method 匹配的）通知的 params；不匹配的通知留在队列中供之后读取。"""

    async def events(self, session_id: str, *, until: Callable[[dict[str, Any]], bool],
                     timeout: float = 30) -> list[dict[str, Any]]:
        """收集该会话的 session.event params，直到 until 对某一条返回 True（含该条）。"""

    def pause_reading(self) -> None: ...      # 停止从 socket 读取：模拟慢 Client 与卡死的 Client
    def resume_reading(self) -> None: ...

    async def wait_closed(self, *, timeout: float = 10) -> int | None:
        """等待连接关闭，返回收到的关闭码；没有关闭帧（中止）时为 None。"""

    async def close(self) -> None: ...
```

- 一个后台读 task 把响应按 `id` 交给等待者、把通知放进无界列表；请求 `id` 是连接内递增的整数。
- 连接参数：`max_size = MAX_OUTBOUND_FRAME`（与 TS Client 的接收上限相同，Server 越界的帧在测试中暴露为 1009），`compression=None`，`ping_interval=None`。
- `pause_reading` 暂停底层传输的读取；后台读 task 随之停在 `recv`，内核接收缓冲填满后 Server 的发送缓冲开始积压。

| 消费方 | 用法 |
| --- | --- |
| 传输层集成测试 | 本文件的[测试要点](#测试要点) |
| daemon 集成测试 | 连接真实 `ello-server daemon` 拉起的进程（[daemon 测试要点](daemon.md#测试要点)） |
| 远端认证的集成测试 | `tcp(ssl=, token=)`；`handshake=False` 后手工握手断言 `A0005`/`A0009` 与 1008 |
| claw 部署的验收 | 经 compose 暴露的端口完成一次真实任务 |
| Channel 的集成测试 | 从 App 一侧订阅 Channel 绑定的会话，核对两边看到同一次运行 |

## 对其他模块的需求

| 模块 | 需求 |
| --- | --- |
| 协议层 | `Peer.send` 抛 `PeerClosedError`（连接已关闭或写超时中止）与 `FrameTooLargeError`（出站帧超过上限）；两者与 `MAX_INBOUND_FRAME`、`MAX_OUTBOUND_FRAME` 从 `ello.protocol` 导出；`ProtocolServer.context` 公开，供 `listen_tcp` 检查 `authenticator`。`FrameTooLargeError` 的处理见[协议的并发、顺序与取消](../protocol/README.md#并发顺序与取消) |
| daemon | `ShutdownController.requested()` 与 `run()` 返回最终模式（serve 据此先停定时任务、再选记忆的 drain 期限）；本机 serve 的完整顺序在 [daemon](daemon.md#本机-serve-的启动与收尾) |
| Engine | `stop()` 在已停止的 Engine 上什么也不做（serve 的异常收尾无条件调用它） |
| TS Client | 已由 [TS Client](client.md) 满足：握手被拒进入不可用，其余关闭退避重连；发送前检查编码后的字节数不超过 `MAX_INBOUND_FRAME`，超过时本地报错而不是发出去被 1009 断开；不依赖 Server 的 ping 判断连接存活（Unix socket 上 Server 不发 ping）；接收上限不小于 `MAX_OUTBOUND_FRAME` |
| App 桥接 | 已由 [App 工程](app.md#桥接行为规则)满足：Tauri 主进程原样转发 Unix socket 上的 WebSocket 帧与关闭码，webview 一侧看到的关闭码与直连相同；单帧上限不小于 `MAX_OUTBOUND_FRAME` |
| 远端认证 | 在本文件增加"远端与认证"一节：默认 TLS 模式、`listen_tcp` 的地址与证书配置、`Authenticator` 的 bearer token 实现；测试客户端的 `tcp(ssl=, token=)` 已提供 |
| claw 部署 | 按[上表](#ello-server-serve)补齐 `--profile claw` 分支；compose 的 `stop_grace_period` 不小于 15 s |

## 文件布局

```text
python/
├── packages/ello/pyproject.toml      # dependencies 增加 websockets==17.1
├── packages/ello/src/ello/
│   ├── app.py                        # 分派：exec -> cli.main；daemon -> daemon.main；serve -> cli.serve_main
│   ├── cli/
│   │   ├── __init__.py               # 增加导出 serve_main
│   │   └── serve.py                  # serve_main：参数、本机 serve 的顺序、ServerContext 的构造
│   └── transport/
│       ├── __init__.py               # TransportServer
│       ├── server.py                 # TransportServer、常量、监听参数、连接处理、关闭
│       └── peer.py                   # WebSocketPeer
└── tests/
    ├── protocol_client.py            # ProtocolClient、RpcError
    ├── unit/transport/test_peer.py   # 帧上限、写超时、关闭期限（真实 socketpair 上的 websockets 连接）
    ├── integration/transport/
    │   ├── conftest.py               # 进程内 Server：真实 Engine + ProtocolServer + TransportServer
    │   ├── test_unix.py
    │   ├── test_tcp.py
    │   └── test_serve.py             # 子进程 ello-server serve --profile local
    └── live/test_live_transport.py
```

修改：`errors/` 无改动；`protocol/` 的改动见[对其他模块的需求](#对其他模块的需求)。删除：`app.py` 中 "daemon transport not implemented" 的提示与 `TODO(phase-3)`。

进程内 Server 的 fixture：`Engine` 用 `SessionDeps`（`ScriptedCompletion`、`JsonlSessionStore(tmp)`）与临时目录上的 `FileInputQueue`，`ServerContext` 的其余字段用测试值；socket 放在 `tempfile.mkdtemp(dir="/tmp")` 下（pytest 的 `tmp_path` 可能超过 103 字节的 socket 路径上限），目录 0700。

## 测试要点

集成测试经真实 socket 与 `ProtocolClient` 断言可观察结果；慢连接与关闭场景用 `write_timeout=0.5`、`close_timeout=0.5` 构造 `TransportServer`。全部离线，进入 `make check`。

- 正常：
  - Unix socket：握手返回 `daemon_id`（等于 `ServerContext.daemon_id`）与 `ello_home`；socket 文件为 0600；`listen_unix` 前后进程的 umask 不变。
  - TCP（`listen_tcp("127.0.0.1", 0)`，fake `Authenticator`）：握手的 `ello_home` 为 null；远端 `session.create(agent="/x.md")` 得到 `A0006`（证明 `remote = True` 传到了协议层）。
  - 两个 Client 订阅同一会话，`session.input` 后收到相同的 `session.event` 序列直到 `run.ended`；`session.create` 的响应先于第一条 `session.event`。
  - 一个 Client 在运行中途 `close()`，另一个 Client 的事件序列完整，运行以 `completed` 结束。
  - 并发会话：会话 A 的模型阻塞在一个 `asyncio.Event` 上，会话 B 的运行照常完成；释放后 A 完成。
  - `aclose()`：Client 先收到关闭前写出的通知，再收到 1001；`aclose` 返回时 `ProtocolServer` 中没有残留连接，再次调用立即返回。
- 边界：
  - 慢但在读的 Client：`pause_reading()` 期间发布超过 `SUBSCRIPTION_BUFFER` 个不可合并事件（工具结果每条数 KB），`resume_reading()` 后收到 `session.unsubscribed(overflow)`，连接仍可用；重新 `session.subscribe` 的快照加之后的 `record` 事件，与另一个一直在读的 Client 得到的记录 `seq` 与内容一致。
  - 停止读取的 Client：`pause_reading()` 后持续发布事件，约 `write_timeout` 后连接被中止（`wait_closed()` 为 None）；另一个 Client 不受影响；该 Client 重连后 `session.subscribe` 得到的快照 `seq` 等于另一个 Client 最后收到的 `seq`。
  - 恰为 `MAX_INBOUND_FRAME` 字节的合法 JSON-RPC 帧（`session.input` 的文本填充到上限）得到响应，连接保持；多 1 字节时连接以 1009 关闭。
  - `WebSocketPeer.send` 一帧编码后超过 `MAX_OUTBOUND_FRAME`（单元测试中替换常量为小值）：抛 `FrameTooLargeError`，对端没有收到任何字节，随后的小帧正常送达。
  - 多字节字符：长度按 UTF-8 字节计算，字符数未超而字节数超过上限时同样拒绝。
- 非法输入：二进制帧以 1003 关闭；非 JSON 文本帧得到 `A0002` 且连接保持；`protocol_version = 2` 得到 `A0010` 后以 1008 关闭；握手前的 `session.list` 得到 `A0005` 后以 1008 关闭；`authenticator` 为 None 时 `listen_tcp` 抛 `ValueError` 且没有监听端口；`listen_unix` 的路径已存在时抛 `OSError`。
- 下游失败：fake `ProtocolServer` 的 `connect` 返回一个 `receive` 抛 `RuntimeError` 的连接时，该连接以 1011 关闭，`aclose` 仍被调用一次，另一个连接不受影响；fake `Authenticator` 抛 `TokenInvalidError` 时得到 `A0009` 并以 1008 关闭。
- 取消：`session.input` 发出后立即 `close()`，输入仍在 `InputQueue` 中并被交付；连接关闭时阻塞在 `peer.send` 的转发 task 得到 `PeerClosedError` 并结束，测试结束时没有残留 task；`aclose` 期间有一个停止读取的 Client 时，`aclose` 在约 `close_timeout` 内返回。

`test_serve.py`（子进程 `ello-server serve --profile local`，短路径临时 `ELLO_HOME`，配置只含一个指向不可达地址的 `openai` 档案：测试不提交输入，不发模型请求）：

- 启动后 socket 为 0600、`run/` 为 0700；握手的 `daemon_id` 等于锁文件中的 `daemon_id`，`ello_home` 等于 `realpath(ELLO_HOME)`；`session.create` 返回快照。
- SIGTERM：已连接的 Client 收到 1001，进程退出 0，socket 文件已删除，锁空闲。
- `server.shutdown(drain)`：响应 `{}` 后连接以 1001 关闭，进程退出 0。
- 第二个 `serve --profile local` 退出 3，stderr 含持有者 pid，第一个进程仍可握手。
- `serve` 不带 `--profile`、`--profile claw`（未实现）、多余参数：退出 2。
- socket 路径是一个普通文件：退出 2，文件仍在。

`make test-live`（`tests/live/test_live_transport.py`）：子进程 `serve --profile local`，`ELLO_HOME` 为临时目录、配置复制自用户配置；`ProtocolClient` 在临时 git 仓库中 `session.create`，提交"创建 `hello.txt`，内容为 hi"。断言：事件以 `record(run.ended, completed)` 结束，`record` 的 `seq` 从 `snapshot.seq + 1` 起连续，有 `write` 的 `tool.called` 与 `tool.finished`，`usage.changed` 的 `total.input_tokens > 0`；文件内容正确；运行结束后第二个 Client 订阅并 `session.read`，读出的记录与第一个 Client 的 `session.read(before=snapshot.seq + 1)` 加收到的 `record` 事件按 `seq` 完全一致；SIGTERM 后进程退出 0。

## 不做

- permessage-deflate：本机 socket 不需要；远端 JSON 小帧收益有限，图片是 base64 几乎压不动，而大帧的压缩与解压在事件循环中同步执行，一次导出会阻塞全部会话。需要时以实测带宽为依据再开。
- 自建的发送队列与 writer task：websockets 的发送缓冲加按调用顺序写入已经满足有界、背压与顺序，第二层队列只多一份拷贝和一套关闭逻辑。
- Origin 检查：token 在握手参数中，跨站页面拿不到；本机是 Unix socket，浏览器无法直连。
- HTTP 层的认证（`Authorization` 头、`process_request`）：浏览器的 `WebSocket` 不能设置请求头，所有 Client 走握手参数这一条路径（[协议的握手](../protocol/README.md#握手)）。
- 连接数上限、握手前更小的帧上限：本机只有当前用户；远端是否需要由远端认证按部署暴露面决定。
- 健康检查的 HTTP 端点：没有调用方；claw 部署的健康检查由该设计选择（TCP 探测或测试客户端握手）。
- stdio 传输：没有调用方（`ello -p` 经 daemon 运行）。
- 二进制帧与分片发送：协议没有二进制消息；分片不降低 Server 的内存占用（帧已整体编码）。
- 本机 TCP 监听：daemon 只监听 Unix socket（App 经 Tauri 主进程桥接）。
- 把 websockets 的标准库日志桥接进 Loguru：连接处理中的异常由本模块写入 Loguru，websockets 只在 HTTP 升级失败等少数情况自己写日志（daemon 中落到 `daemon.stderr.log`），与 OpenTelemetry 的处理一致（[可观测性](observability.md)）。
