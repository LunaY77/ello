# pyright: strict
"""轻量无状态执行节点客户端（`NodeAgent`）：反向长连主脑、15s 心跳、退避重连与 `4401` 吊销即停。"""

from __future__ import annotations

import asyncio
import contextlib
import json
from collections.abc import Awaitable, Callable, Mapping
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, cast

from pydantic import ValidationError

from ello import __version__
from ello.core.logging import log
from ello.services.realtime.ws import (
    JSONRPC_INTERNAL_ERROR,
    JSONRPC_INVALID_PARAMS,
    JSONRPC_METHOD_NOT_FOUND,
    WS_CLOSE_NORMAL,
    WS_CLOSE_UNAUTHORIZED,
)

from .models import (
    DEFAULT_HEARTBEAT_INTERVAL_SEC,
    HostExecCancelParams,
    HostExecChunkParams,
    HostExecFinishParams,
    HostExecStartParams,
)
from .node_config import NodeConfig, detect_node_os_arch
from .node_executor import NodeExecutor, make_http_artifact_uploader
from .transport import BridgeCloseError, BridgeTransport, DirectWsTransport

type TransportFactory = Callable[[NodeConfig], BridgeTransport]
type SleepFn = Callable[[float], Awaitable[None]]


def _default_transport_factory(cfg: NodeConfig) -> BridgeTransport:
    return DirectWsTransport(cfg.endpoint, device_token=cfg.device_token)


class NodeAgent:
    """无状态执行节点常驻运行时（`ello node start` 核心引擎）。"""

    def __init__(
        self,
        config: NodeConfig,
        *,
        executor: NodeExecutor | None = None,
        transport_factory: TransportFactory | None = None,
        heartbeat_interval_sec: float = DEFAULT_HEARTBEAT_INTERVAL_SEC,
        reconnect_base_delay_sec: float = 1.0,
        reconnect_max_delay_sec: float = 15.0,
        workspace_root: Path | None = None,
        ledger_path: Path | None = None,
        sleep_fn: SleepFn = asyncio.sleep,
    ) -> None:
        self._config = config
        if executor is not None:
            self._executor = executor
        else:
            uploader = make_http_artifact_uploader(
                endpoint=config.endpoint,
                host_id=config.host_id,
                device_token=config.device_token,
            )
            self._executor = NodeExecutor(
                enabled_capabilities=config.capabilities,
                workspace_root=workspace_root,
                ledger_path=ledger_path,
                artifact_uploader=uploader,
            )
        self._transport_factory: TransportFactory = (
            transport_factory if transport_factory is not None else _default_transport_factory
        )
        self._heartbeat_interval_sec = heartbeat_interval_sec
        self._reconnect_base_delay_sec = reconnect_base_delay_sec
        self._reconnect_max_delay_sec = reconnect_max_delay_sec
        self._sleep = sleep_fn

        self._stop_event = asyncio.Event()
        self._send_lock = asyncio.Lock()
        self._rpc_seq = 0
        self._pending_rpc: dict[str, asyncio.Future[Any]] = {}
        self._active_transport: BridgeTransport | None = None
        self._lease_epoch: int | None = None
        self._revoked = False
        self._revoked_reason: str | None = None
        self._connect_attempts = 0
        self._reconnect_delays: list[float] = []

    @property
    def config(self) -> NodeConfig:
        """当前节点配置。"""
        return self._config

    @property
    def executor(self) -> NodeExecutor:
        """节点任务执行器。"""
        return self._executor

    @property
    def lease_epoch(self) -> int | None:
        """主脑在最近一次 `host.register` 签发的租约代际。"""
        return self._lease_epoch

    @property
    def is_revoked(self) -> bool:
        """是否收到主脑 `4401` 吊销码而永久停止重连。"""
        return self._revoked

    @property
    def revoked_reason(self) -> str | None:
        """服务端在 `4401` 关闭帧附带的吊销原因。"""
        return self._revoked_reason

    @property
    def connect_attempts(self) -> int:
        """累计尝试连接主脑的次数（供监控与单测断言）。"""
        return self._connect_attempts

    @property
    def reconnect_delays(self) -> tuple[float, ...]:
        """历次指数退避重连等待时长快照（秒）。"""
        return tuple(self._reconnect_delays)

    def request_stop(self) -> None:
        """请求优雅停止节点运行循环。"""
        self._stop_event.set()

    async def _send_json(self, transport: BridgeTransport, payload: Mapping[str, Any]) -> None:
        encoded = json.dumps(dict(payload), ensure_ascii=False, separators=(",", ":"))
        async with self._send_lock:
            await transport.send_text(encoded)

    async def _send_rpc_request(
        self,
        transport: BridgeTransport,
        method: str,
        params: Mapping[str, Any],
        *,
        timeout: float = 15.0,
    ) -> Any:
        self._rpc_seq += 1
        req_id = f"{self._config.host_id}:{self._rpc_seq}"
        loop = asyncio.get_running_loop()
        future: asyncio.Future[Any] = loop.create_future()
        self._pending_rpc[req_id] = future
        try:
            await self._send_json(
                transport,
                {"jsonrpc": "2.0", "id": req_id, "method": method, "params": dict(params)},
            )
            return await asyncio.wait_for(future, timeout=timeout)
        finally:
            self._pending_rpc.pop(req_id, None)

    def _fail_all_pending_rpc(self, exc: Exception) -> None:
        for future in list(self._pending_rpc.values()):
            if not future.done():
                future.set_exception(exc)
        self._pending_rpc.clear()

    async def _register_with_brain(self, transport: BridgeTransport) -> int:
        node_os, node_arch = detect_node_os_arch()
        result = await self._send_rpc_request(
            transport,
            "host.register",
            {
                "host_id": self._config.host_id,
                "display_name": self._config.display_name,
                "capabilities": list(self._config.capabilities),
                "node_kind": "headless_node",
                "os": node_os,
                "arch": node_arch,
                "platform": node_os,
                "shell_version": __version__,
                "transport": transport.transport_kind,
            },
        )
        if isinstance(result, dict):
            result_map = cast(dict[str, Any], result)
            raw_epoch = result_map.get("lease_epoch", 1)
            epoch = int(raw_epoch) if isinstance(raw_epoch, int) else 1
        else:
            epoch = 1
        self._lease_epoch = epoch
        log.info(
            "执行节点已注册到主脑",
            event_name="node_registered",
            host_id=self._config.host_id,
            lease_epoch=epoch,
            capabilities=list(self._config.capabilities),
        )
        return epoch

    async def _heartbeat_loop(self, transport: BridgeTransport) -> None:
        while not self._stop_event.is_set() and transport.is_connected:
            await self._sleep(self._heartbeat_interval_sec)
            if self._stop_event.is_set() or not transport.is_connected:
                return
            payload: dict[str, Any] = {
                "host_id": self._config.host_id,
                "capabilities": list(self._config.capabilities),
                "active_jobs": self._executor.active_job_count,
                "at": datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            }
            if self._lease_epoch is not None:
                payload["lease_epoch"] = self._lease_epoch
            await self._send_json(
                transport,
                {"jsonrpc": "2.0", "method": "host.heartbeat", "params": payload},
            )

    def _resolve_rpc_response(self, msg: dict[str, Any]) -> None:
        key = str(msg["id"])
        pending = self._pending_rpc.get(key)
        if pending is None or pending.done():
            return
        raw_error = msg.get("error")
        if isinstance(raw_error, dict):
            err_map = cast(dict[str, Any], raw_error)
            err_msg = str(err_map.get("message") or "Remote JSON-RPC error")
            pending.set_exception(RuntimeError(err_msg))
            return
        pending.set_result(msg.get("result"))

    async def _send_rpc_error(
        self,
        transport: BridgeTransport,
        req_id: str | int | None,
        code: int,
        message: str,
    ) -> None:
        if req_id is None:
            return
        await self._send_json(
            transport,
            {"jsonrpc": "2.0", "id": req_id, "error": {"code": code, "message": message}},
        )

    async def _handle_rpc_request(
        self,
        transport: BridgeTransport,
        method: str,
        params_dict: dict[str, Any],
        req_id: str | int | None,
    ) -> None:
        try:
            result = await self._dispatch_method(transport, method, params_dict)
            if req_id is not None:
                await self._send_json(transport, {"jsonrpc": "2.0", "id": req_id, "result": result})
        except _MethodNotFoundError as exc:
            await self._send_rpc_error(transport, req_id, JSONRPC_METHOD_NOT_FOUND, str(exc))
        except (ValidationError, ValueError) as exc:
            await self._send_rpc_error(transport, req_id, JSONRPC_INVALID_PARAMS, str(exc))
        except Exception as exc:  # noqa: BLE001  # 隔离单个入站 RPC 异常并回复标准 JSON-RPC 错误帧
            await self._send_rpc_error(transport, req_id, JSONRPC_INTERNAL_ERROR, str(exc))

    async def _handle_inbound_frame(self, transport: BridgeTransport, raw_text: str) -> None:
        try:
            parsed_obj: object = json.loads(raw_text)
        except ValueError:
            return
        if not isinstance(parsed_obj, dict):
            return
        msg = cast(dict[str, Any], parsed_obj)

        # 响应主脑应用层 ping/pong 心跳
        msg_type = msg.get("type")
        if msg_type == "ping":
            await self._send_json(transport, {"type": "pong"})
            return
        if msg_type == "pong" or msg.get("jsonrpc") != "2.0":
            return

        raw_method = msg.get("method")
        raw_id = msg.get("id")
        req_id: str | int | None = raw_id if isinstance(raw_id, (str, int)) and not isinstance(raw_id, bool) else None

        if not isinstance(raw_method, str):
            if req_id is not None:
                self._resolve_rpc_response(msg)
            return

        raw_params = msg.get("params")
        params_dict: dict[str, Any] = dict(cast(dict[str, Any], raw_params)) if isinstance(raw_params, dict) else {}
        await self._handle_rpc_request(transport, raw_method, params_dict, req_id)

    async def _dispatch_method(
        self,
        transport: BridgeTransport,
        method: str,
        params: dict[str, Any],
    ) -> dict[str, Any]:
        if method == "host.exec.start":
            parsed = HostExecStartParams.model_validate(params)
            epoch = self._lease_epoch or 1

            async def _emit_chunk(chunk: HostExecChunkParams) -> None:
                await self._send_json(
                    transport,
                    {
                        "jsonrpc": "2.0",
                        "method": "host.exec.chunk",
                        "params": chunk.model_dump(mode="json"),
                    },
                )

            async def _emit_finish(finish: HostExecFinishParams) -> None:
                await self._send_json(
                    transport,
                    {
                        "jsonrpc": "2.0",
                        "method": "host.exec.finish",
                        "params": finish.model_dump(mode="json", exclude_none=True),
                    },
                )

            start_res = await self._executor.start_exec(
                parsed,
                lease_epoch=epoch,
                emit_chunk=_emit_chunk,
                emit_finish=_emit_finish,
            )
            return start_res.model_dump(mode="json", exclude_none=True)

        if method == "host.exec.cancel":
            cancel_params = HostExecCancelParams.model_validate(params)
            cancel_res = await self._executor.cancel_exec(cancel_params)
            return cancel_res.model_dump(mode="json", exclude_none=True)

        raise _MethodNotFoundError(f"Unknown node RPC method: {method!r}")

    async def _send_unregister_best_effort(self, transport: BridgeTransport) -> None:
        if not transport.is_connected:
            return
        with contextlib.suppress(Exception):
            await self._send_json(
                transport,
                {
                    "jsonrpc": "2.0",
                    "method": "host.unregister",
                    "params": {
                        "host_id": self._config.host_id,
                        "lease_epoch": self._lease_epoch,
                        "reason": "node_shutdown",
                    },
                },
            )

    async def _read_transport_loop(self, transport: BridgeTransport) -> None:
        try:
            while not self._stop_event.is_set():
                frame = await transport.receive_text()
                await self._handle_inbound_frame(transport, frame)
        except BaseException as reader_exc:
            if isinstance(reader_exc, Exception):
                self._fail_all_pending_rpc(reader_exc)
            raise

    async def _wait_for_stop(self) -> None:
        await self._stop_event.wait()

    @staticmethod
    async def _cancel_session_tasks(tasks: list[asyncio.Task[None]]) -> None:
        for task in tasks:
            if not task.done():
                task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    @staticmethod
    def _raise_first_session_error(
        done: set[asyncio.Task[None]],
        *,
        stop_wait_task: asyncio.Task[None],
    ) -> None:
        for task in done:
            if task is not stop_wait_task and not task.cancelled():
                exc = task.exception()
                if exc is not None:
                    raise exc

    async def _drive_connected_session(self, transport: BridgeTransport) -> bool:
        reader_task = asyncio.create_task(
            self._read_transport_loop(transport),
            name=f"node-reader-{self._config.host_id}",
        )
        stop_wait_task = asyncio.create_task(self._wait_for_stop(), name="node-stop-wait")
        heartbeat_task: asyncio.Task[None] | None = None
        registered_ok = False
        try:
            await self._register_with_brain(transport)
            registered_ok = True
            heartbeat_task = asyncio.create_task(
                self._heartbeat_loop(transport),
                name=f"node-heartbeat-{self._config.host_id}",
            )
            done, _ = await asyncio.wait(
                {reader_task, heartbeat_task, stop_wait_task},
                return_when=asyncio.FIRST_COMPLETED,
            )
            if stop_wait_task in done:
                await self._send_unregister_best_effort(transport)
            self._raise_first_session_error(done, stop_wait_task=stop_wait_task)
        finally:
            pending_tasks = [task for task in (reader_task, heartbeat_task, stop_wait_task) if task is not None]
            await self._cancel_session_tasks(pending_tasks)
        return registered_ok

    async def _run_single_session(self) -> tuple[bool, int | None, str]:
        """运行单次连接到断开会话，返回 `(registered_ok, close_code, close_reason)`。"""
        transport = self._transport_factory(self._config)
        self._active_transport = transport
        self._connect_attempts += 1
        registered_ok = False
        close_code: int | None = None
        close_reason = ""

        try:
            await transport.connect()
            registered_ok = await self._drive_connected_session(transport)
        except BridgeCloseError as exc:
            close_code = exc.code
            close_reason = exc.reason
        except Exception as exc:  # noqa: BLE001  # 网络抖动或握手失败走指数退避重连
            close_code = 1006
            close_reason = str(exc)
        finally:
            self._fail_all_pending_rpc(RuntimeError("Node transport disconnected"))
            self._lease_epoch = None
            self._active_transport = None
            await transport.close(code=WS_CLOSE_NORMAL, reason="session_end")

        return registered_ok, close_code, close_reason

    async def run(self, *, max_attempts: int | None = None) -> int:
        """启动执行节点主循环（启动清理孤儿 -> 直连注册 -> 15s 心跳 -> 1s~15s 指数退避 -> `4401` 立即停机）。

        返回值：正常停止返回 `0`；因设备被主脑 `4401` 吊销而停止返回 `44`（非零退出码）。
        """
        self._executor.cleanup_orphans()
        attempt_backoff = 0

        try:
            while not self._stop_event.is_set():
                if max_attempts is not None and self._connect_attempts >= max_attempts:
                    break
                registered_ok, close_code, close_reason = await self._run_single_session()
                if self._stop_event.is_set():
                    break
                if close_code == WS_CLOSE_UNAUTHORIZED:
                    self._revoked = True
                    self._revoked_reason = close_reason or "Device revoked"
                    log.warning(
                        "设备凭据已被主脑吊销（WS 4401），立即停止退避重连",
                        event_name="node_revoked_stop",
                        host_id=self._config.host_id,
                        device_id=self._config.device_id,
                        reason=self._revoked_reason,
                    )
                    return 44

                if registered_ok:
                    attempt_backoff = 0
                if max_attempts is not None and self._connect_attempts >= max_attempts:
                    break

                delay = min(
                    self._reconnect_base_delay_sec * (2**attempt_backoff),
                    self._reconnect_max_delay_sec,
                )
                attempt_backoff += 1
                self._reconnect_delays.append(delay)
                log.info(
                    "执行节点断开，准备指数退避重连",
                    event_name="node_reconnect_scheduled",
                    host_id=self._config.host_id,
                    delay_sec=delay,
                    close_code=close_code,
                )
                await self._sleep(delay)
        finally:
            await self._executor.cancel_all(reason="node_shutdown")

        return 0


class _MethodNotFoundError(Exception):
    """内部标记未知 JSON-RPC 方法以便回复 `-32601`。"""


__all__ = ["NodeAgent", "SleepFn", "TransportFactory"]
