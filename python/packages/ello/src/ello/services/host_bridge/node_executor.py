# pyright: strict
"""轻量执行节点任务执行器（`NodeExecutor`）：能力门禁、幂等去重、跨平台进程树终止、流式回传与孤儿清场。

安全与可靠性要点：
- 严格校验 `params.capability in enabled_capabilities`，未显式开启的能力一律拒绝；
- 按 `idempotency_key` 去重，防止网络重传导致命令重复执行；
- POSIX 使用 `start_new_session=True` + `os.killpg`（不持锁杀进程组），Windows 使用 `WindowsJobObject`
  原子终止整棵子孙进程树（正常结束时通过 `close_without_kill()` 安全释放句柄）；
- 维护无 SQLite 的轻量 PID 账本 `node-jobs.json`，节点启动时基于 `pid + create_time` 精准清场孤儿进程；
- 产物遵循分层策略：`<= 256 KB` 内联 Base64，`> 256 KB` 走 HTTP `POST /v1/hosts/{host_id}/artifacts` 上传。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import signal
import stat
import subprocess
import sys
import time
from collections.abc import Awaitable, Callable, Iterable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, cast

import httpx
import psutil
from pydantic import JsonValue

from ello.core.logging import log
from ello.services.auth.identity import write_secret_file_atomic
from ello.services.workspace.pty._win_job import WindowsJobObject

from .artifacts import (
    build_inline_artifact_ref,
    normalize_artifact_mime_type,
    should_inline_artifact,
)
from .models import (
    DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    HostCapability,
    HostExecArtifactRef,
    HostExecCancelParams,
    HostExecCancelResult,
    HostExecChunkParams,
    HostExecFinishParams,
    HostExecStartParams,
    HostExecStartResult,
    HostExecStatus,
    HostExecStreamKind,
)

type ChunkEmitter = Callable[[HostExecChunkParams], Awaitable[None]]
type FinishEmitter = Callable[[HostExecFinishParams], Awaitable[None]]
type ArtifactUploader = Callable[[bytes, str, str], Awaitable[HostExecArtifactRef]]

_FILE_ATTRIBUTE_REPARSE_POINT = 0x0400
_STREAM_READ_BYTES = 4096


def _strip_win32_extended_prefix(raw: str) -> str:
    """剥离 Windows 扩展设备前缀（`\\\\?\\` / `\\\\.\\` / `\\\\?\\UNC\\`），防止路径边界校验被绕过。"""
    if raw.startswith("\\\\?\\UNC\\"):
        return "\\\\" + raw[8:]
    if raw.startswith(("\\\\?\\", "\\\\.\\")):
        return raw[4:]
    return raw


def _assert_no_reparse_or_symlink(path: Path, *, raw_path: str) -> None:
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        return
    file_attrs = getattr(st, "st_file_attributes", 0)
    if (file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT) or stat.S_ISLNK(st.st_mode):
        raise ValueError(f"Symlink or NTFS junction is forbidden in local_fs path: {raw_path!r}")


def _validate_path_syntax(raw_path: str) -> str:
    if not raw_path or "\x00" in raw_path:
        raise ValueError("Path must be a non-empty string without null bytes.")
    cleaned = _strip_win32_extended_prefix(raw_path)
    if len(cleaned) >= 2 and cleaned[1] == ":" and cleaned[0].isalpha():
        if len(cleaned) == 2 or cleaned[2] not in ("/", "\\"):
            raise ValueError(f"Drive-relative path is forbidden: {raw_path!r}")
        remainder = cleaned[2:]
    else:
        remainder = cleaned
    if ":" in remainder:
        raise ValueError(f"NTFS Alternate Data Stream path is forbidden: {raw_path!r}")
    for segment in remainder.replace("\\", "/").split("/"):
        if segment not in ("", ".", "..") and segment.endswith((".", " ")):
            raise ValueError(f"Path segment with trailing dot or space is forbidden: {raw_path!r}")
    return cleaned


def _validate_fs_path(raw_path: str, *, workspace_root: Path | None) -> Path:
    """跨平台校验 `local_fs` 路径安全：拒扩展前缀绕过、驱动器相对路径、NTFS ADS、尾部点空格与符号链接/Junction 逃逸。"""
    cleaned = _validate_path_syntax(raw_path)
    candidate = Path(cleaned)
    if workspace_root is None:
        _assert_no_reparse_or_symlink(candidate, raw_path=raw_path)
        return candidate

    if not candidate.is_absolute():
        candidate = workspace_root / candidate
    resolved_root = workspace_root.resolve(strict=True)
    probe = candidate
    while True:
        _assert_no_reparse_or_symlink(probe, raw_path=raw_path)
        if probe == probe.parent or probe == resolved_root:
            break
        probe = probe.parent
    resolved = candidate.resolve(strict=False)
    if not resolved.is_relative_to(resolved_root):
        raise ValueError(f"Path escapes configured workspace root: {raw_path!r}")
    return resolved


def _extract_str_argv(raw: object) -> list[str] | None:
    if not isinstance(raw, list):
        return None
    items = cast(list[object], raw)
    result: list[str] = []
    for item in items:
        if not isinstance(item, str):
            raise TypeError("argv entries must all be strings.")
        result.append(item)
    return result


def _kill_process_tree_sync(
    *,
    pid: int,
    pgid: int | None,
    win_job: WindowsJobObject | None,
) -> None:
    """跨平台终止子进程及其全部后代进程（POSIX `killpg` / Windows `TerminateJobObject` + `psutil` 兜底）。"""
    if sys.platform == "win32":
        if win_job is not None and win_job.is_open:
            win_job.terminate_and_close(exit_code=1)
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            parent = psutil.Process(pid)
            children = parent.children(recursive=True)
            for child in children:
                with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
                    child.kill()
            parent.kill()
        return

    target_pgid = pgid if pgid is not None and pgid > 1 else pid
    if target_pgid > 1 and target_pgid != os.getpid():
        killpg = getattr(os, "killpg", None)
        if callable(killpg):
            with contextlib.suppress(ProcessLookupError, PermissionError, OSError):
                killpg(target_pgid, signal.SIGTERM)
            time.sleep(0.15)
            with contextlib.suppress(ProcessLookupError, PermissionError, OSError):
                killpg(target_pgid, signal.SIGKILL)
            return
    with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
        proc = psutil.Process(pid)
        for child in proc.children(recursive=True):
            with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
                child.kill()
        proc.kill()


@dataclass(slots=True)
class _ManagedNodeJob:
    """节点侧维护的单个执行任务状态（支持幂等取消与去重回放）。"""

    call_id: str
    idempotency_key: str
    lease_epoch: int
    capability: HostCapability
    action: str
    started_mono: float
    pid_group: int | None = None
    process: asyncio.subprocess.Process | None = None
    win_job: WindowsJobObject | None = None
    task: asyncio.Task[None] | None = None
    seq: int = 0
    cancelled: bool = False
    timed_out: bool = False
    finished: bool = False
    final_status: HostExecStatus = "ok"
    exit_code: int | None = None
    final_result: JsonValue = None
    final_artifacts: tuple[HostExecArtifactRef, ...] = field(default_factory=tuple)
    duration_ms: int = 0


def make_http_artifact_uploader(
    *,
    endpoint: str,
    host_id: str,
    device_token: str,
    http_transport: httpx.AsyncBaseTransport | None = None,
    timeout: float = 120.0,
) -> ArtifactUploader:
    """构造默认 HTTP 流式大产物上传器（调用 `POST /v1/hosts/{host_id}/artifacts`）。"""
    base_url = endpoint.rstrip("/")
    path = f"/v1/hosts/{host_id}/artifacts"

    async def _upload(data: bytes, name: str, mime_type: str) -> HostExecArtifactRef:
        normalized_mime = normalize_artifact_mime_type(mime_type)
        headers = {
            "Authorization": f"Bearer {device_token}",
            "Content-Type": normalized_mime,
        }
        async with httpx.AsyncClient(
            base_url=base_url,
            transport=http_transport,
            timeout=timeout,
        ) as client:
            resp = await client.post(path, content=data, headers=headers)
        if resp.status_code not in (200, 201):
            raise RuntimeError(f"Artifact upload failed (HTTP {resp.status_code}): {resp.text[:200]}")
        payload: dict[str, Any] = resp.json()
        return HostExecArtifactRef(
            name=name,
            mime_type=str(payload.get("mime_type") or normalized_mime),
            size_bytes=int(payload["size_bytes"]),
            artifact_id=str(payload["artifact_id"]),
            sha256=str(payload["sha256"]),
        )

    return _upload


class NodeExecutor:
    """执行节点本地任务运行器：支持能力门禁、幂等去重、流式回传、进程树取消与启动孤儿清场。"""

    def __init__(
        self,
        *,
        enabled_capabilities: Iterable[HostCapability],
        workspace_root: Path | None = None,
        ledger_path: Path | None = None,
        artifact_uploader: ArtifactUploader | None = None,
    ) -> None:
        self._enabled_capabilities: frozenset[HostCapability] = frozenset(enabled_capabilities)
        self._workspace_root = workspace_root
        self._ledger_path = ledger_path
        self._artifact_uploader = artifact_uploader
        self._jobs: dict[str, _ManagedNodeJob] = {}
        self._idem_to_call_id: dict[str, str] = {}
        self._ledger_entries: dict[str, dict[str, Any]] = {}
        self._background_tasks: set[asyncio.Task[None]] = set()

    @property
    def enabled_capabilities(self) -> frozenset[HostCapability]:
        """本节点已显式启用的能力集合。"""
        return self._enabled_capabilities

    @property
    def active_job_count(self) -> int:
        """当前仍在运行中的本地任务数量。"""
        return sum(1 for job in self._jobs.values() if not job.finished)

    def _persist_ledger(self) -> None:
        if self._ledger_path is None:
            return
        payload = {"version": 1, "jobs": self._ledger_entries}
        serialized = (json.dumps(payload, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        with contextlib.suppress(OSError, ValueError):
            write_secret_file_atomic(self._ledger_path, serialized)

    def _record_pid_in_ledger(self, call_id: str, pid: int, pgid: int | None) -> None:
        create_time: float | None = None
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            create_time = psutil.Process(pid).create_time()
        self._ledger_entries[call_id] = {
            "pid": pid,
            "pgid": pgid,
            "create_time": create_time,
            "started_at": datetime.now(UTC).isoformat(),
        }
        self._persist_ledger()

    def _remove_pid_from_ledger(self, call_id: str) -> None:
        if call_id in self._ledger_entries:
            self._ledger_entries.pop(call_id, None)
            self._persist_ledger()

    def _read_ledger_jobs(self) -> dict[str, dict[str, Any]]:
        if self._ledger_path is None:
            return {}
        try:
            st = os.lstat(self._ledger_path)
        except FileNotFoundError:
            return {}
        file_attrs = getattr(st, "st_file_attributes", 0)
        if (file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT) or stat.S_ISLNK(st.st_mode) or not stat.S_ISREG(st.st_mode):
            return {}
        try:
            raw_obj: object = json.loads(self._ledger_path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}
        if not isinstance(raw_obj, dict):
            return {}
        raw_dict = cast(dict[str, Any], raw_obj)
        jobs_obj: object = raw_dict.get("jobs")
        if not isinstance(jobs_obj, dict):
            return {}
        return {
            str(k): cast(dict[str, Any], v)
            for k, v in cast(dict[object, object], jobs_obj).items()
            if isinstance(v, dict)
        }

    def _terminate_orphan_entry(self, entry: dict[str, Any], *, own_pid: int) -> bool:
        pid = entry.get("pid")
        pgid = entry.get("pgid")
        recorded_ct = entry.get("create_time")
        if not isinstance(pid, int) or pid <= 1 or pid == own_pid:
            return False
        try:
            proc = psutil.Process(pid)
            if isinstance(recorded_ct, (int, float)) and abs(proc.create_time() - float(recorded_ct)) > 2.0:
                return False
        except (psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            return False
        _kill_process_tree_sync(
            pid=pid,
            pgid=pgid if isinstance(pgid, int) else None,
            win_job=None,
        )
        return True

    def cleanup_orphans(self) -> int:
        """启动时扫描 `node-jobs.json` 账本，校验 PID + `create_time` 防误杀后清理残留孤儿进程树。"""
        jobs_map = self._read_ledger_jobs()
        if not jobs_map:
            return 0
        own_pid = os.getpid()
        cleaned = sum(1 for entry in jobs_map.values() if self._terminate_orphan_entry(entry, own_pid=own_pid))
        self._ledger_entries.clear()
        self._persist_ledger()
        if cleaned > 0:
            log.info("节点启动已完成残留孤儿任务清场", event_name="node_orphans_cleaned", count=cleaned)
        return cleaned

    async def start_exec(
        self,
        params: HostExecStartParams,
        *,
        lease_epoch: int,
        emit_chunk: ChunkEmitter,
        emit_finish: FinishEmitter,
    ) -> HostExecStartResult:
        """受理 `host.exec.start`：校验能力开关与 `idempotency_key` 去重，异步拉起任务并立即回执。"""
        if params.capability not in self._enabled_capabilities:
            raise ValueError(f"Capability '{params.capability}' is not enabled on this execution node.")

        existing_call_id = self._idem_to_call_id.get(params.idempotency_key)
        if existing_call_id is not None and existing_call_id in self._jobs:
            existing_job = self._jobs[existing_call_id]
            if existing_job.finished and params.call_id != existing_call_id:
                # 若调用方携新 call_id + 同 idempotency_key 重放已完成任务，直接回放终态而不重复执行
                replay_finish = HostExecFinishParams(
                    call_id=params.call_id,
                    lease_epoch=lease_epoch,
                    status=existing_job.final_status,
                    exit_code=existing_job.exit_code,
                    result=existing_job.final_result,
                    artifacts=existing_job.final_artifacts,
                    duration_ms=existing_job.duration_ms,
                )

                async def _send_replay(payload: HostExecFinishParams = replay_finish) -> None:
                    await emit_finish(payload)

                replay_task = asyncio.create_task(_send_replay(), name=f"node-replay-{params.call_id}")
                self._background_tasks.add(replay_task)
                replay_task.add_done_callback(self._background_tasks.discard)
            return HostExecStartResult(
                accepted=True,
                pid_group=existing_job.pid_group,
                deduplicated=True,
            )

        job = _ManagedNodeJob(
            call_id=params.call_id,
            idempotency_key=params.idempotency_key,
            lease_epoch=lease_epoch,
            capability=params.capability,
            action=params.action,
            started_mono=time.monotonic(),
        )
        self._jobs[params.call_id] = job
        self._idem_to_call_id[params.idempotency_key] = params.call_id

        if params.capability == "local_fs":
            job.task = asyncio.create_task(
                self._run_local_fs_job(job, params, emit_chunk=emit_chunk, emit_finish=emit_finish),
                name=f"node-exec-{params.call_id}",
            )
            return HostExecStartResult(accepted=True, pid_group=None, deduplicated=False)

        # 子进程类能力（linux_shell / docker_ops / local_git）：同步先创建子进程以获取 pid_group 后立即返回
        proc, win_job, pid_group = await self._spawn_subprocess(params)
        job.process = proc
        job.win_job = win_job
        job.pid_group = pid_group
        self._record_pid_in_ledger(job.call_id, proc.pid, pid_group)

        job.task = asyncio.create_task(
            self._supervise_subprocess_job(job, params, emit_chunk=emit_chunk, emit_finish=emit_finish),
            name=f"node-exec-{params.call_id}",
        )
        return HostExecStartResult(accepted=True, pid_group=pid_group, deduplicated=False)

    async def cancel_exec(self, params: HostExecCancelParams) -> HostExecCancelResult:
        """幂等取消指定 `call_id` 任务：运行中则按进程组/Job Object 终止，已结束则返回终态绝不报错。"""
        job = self._jobs.get(params.call_id)
        if job is None:
            return HostExecCancelResult(call_id=params.call_id, status="not_found", already_finished=True)
        if job.finished:
            return HostExecCancelResult(
                call_id=params.call_id,
                status=job.final_status,
                already_finished=True,
                exit_code=job.exit_code,
            )

        job.cancelled = True
        proc = job.process
        win_job = job.win_job
        if proc is not None and proc.returncode is None:
            await asyncio.to_thread(
                _kill_process_tree_sync,
                pid=proc.pid,
                pgid=job.pid_group,
                win_job=win_job,
            )
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(proc.wait(), timeout=2.0)
        return HostExecCancelResult(
            call_id=params.call_id,
            status="cancelled",
            already_finished=False,
            exit_code=proc.returncode if proc is not None else None,
        )

    async def cancel_all(self, *, reason: str = "node_shutdown") -> None:
        """节点关闭时终止全部仍在运行的本地子进程任务。"""
        active_ids = [cid for cid, job in list(self._jobs.items()) if not job.finished]
        for cid in active_ids:
            with contextlib.suppress(Exception):
                await self.cancel_exec(HostExecCancelParams(call_id=cid, reason=reason))
        tasks = [job.task for job in self._jobs.values() if job.task is not None and not job.task.done()]
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def _package_artifact(
        self,
        *,
        name: str,
        data: bytes,
        mime_type: str,
        max_inline_bytes: int,
    ) -> HostExecArtifactRef:
        """按 256 KB 分层策略封装产物：小产物内联 Base64，大产物通过 HTTP 上传端点换取 `artifact_id`。"""
        effective_inline_cap = min(max_inline_bytes, DEFAULT_MAX_INLINE_ARTIFACT_BYTES)
        if should_inline_artifact(len(data), max_inline_bytes=effective_inline_cap):
            return build_inline_artifact_ref(
                name=name,
                data=data,
                mime_type=mime_type,
                max_inline_bytes=effective_inline_cap,
            )
        if self._artifact_uploader is None:
            raise RuntimeError(
                f"Artifact '{name}' ({len(data)} bytes) exceeds inline cap ({effective_inline_cap} bytes) "
                "and no HTTP artifact uploader is configured."
            )
        return await self._artifact_uploader(data, name, mime_type)

    async def _execute_local_fs_action(
        self,
        params: HostExecStartParams,
    ) -> tuple[JsonValue, tuple[HostExecArtifactRef, ...]]:
        raw_path = params.args.get("path")
        if not isinstance(raw_path, str) or not raw_path.strip():
            raise ValueError("local_fs requires non-empty string args.path.")
        target = _validate_fs_path(raw_path, workspace_root=self._workspace_root)

        if params.action == "stat":
            st = os.lstat(target)
            return (
                {
                    "path": str(target),
                    "is_file": stat.S_ISREG(st.st_mode),
                    "is_dir": stat.S_ISDIR(st.st_mode),
                    "size_bytes": st.st_size,
                },
                (),
            )
        if params.action == "list":
            entries: list[JsonValue] = [p.name for p in sorted(target.iterdir(), key=lambda item: item.name)]
            return {"path": str(target), "entries": entries}, ()
        if params.action == "read":
            raw_bytes = await asyncio.to_thread(target.read_bytes)
            mime_type = str(params.args.get("mime_type") or "application/octet-stream")
            artifact_ref = await self._package_artifact(
                name=target.name,
                data=raw_bytes,
                mime_type=mime_type,
                max_inline_bytes=params.max_inline_bytes,
            )
            return {"path": str(target), "size_bytes": len(raw_bytes)}, (artifact_ref,)
        raise ValueError(f"Unsupported local_fs action: {params.action!r}")

    async def _run_local_fs_job(
        self,
        job: _ManagedNodeJob,
        params: HostExecStartParams,
        *,
        emit_chunk: ChunkEmitter,
        emit_finish: FinishEmitter,
    ) -> None:
        try:
            result_payload, artifacts = await self._execute_local_fs_action(params)
            if params.stream:
                job.seq += 1
                await emit_chunk(
                    HostExecChunkParams(
                        call_id=job.call_id,
                        lease_epoch=job.lease_epoch,
                        seq=job.seq,
                        stream="progress",
                        data=f"local_fs.{params.action} completed",
                    )
                )
            job.final_status = "ok"
            job.exit_code = 0
            job.final_result = result_payload
            job.final_artifacts = artifacts
        except Exception as exc:  # noqa: BLE001  # 捕获本地文件系统执行异常并结构化回传 error 终态
            job.final_status = "error"
            job.exit_code = 1
            job.final_result = {"error": str(exc)}
        finally:
            job.duration_ms = max(0, int((time.monotonic() - job.started_mono) * 1000))
            job.finished = True
            await emit_finish(
                HostExecFinishParams(
                    call_id=job.call_id,
                    lease_epoch=job.lease_epoch,
                    status=job.final_status,
                    exit_code=job.exit_code,
                    result=job.final_result,
                    artifacts=job.final_artifacts,
                    duration_ms=job.duration_ms,
                )
            )

    def _build_prefixed_tool_argv(
        self,
        binary: str,
        allowed_actions: frozenset[str],
        params: HostExecStartParams,
        argv: list[str] | None,
    ) -> list[str]:
        if argv is not None and argv:
            prefix = [] if argv[0].lower() == binary else [binary]
            return [*prefix, *argv]
        if params.action in allowed_actions:
            extra = _extract_str_argv(params.args.get("extra_args")) or []
            return [binary, params.action, *extra]
        raise ValueError(f"{params.capability} requires args.argv or supported action, got {params.action!r}.")

    def _build_command_spec(self, params: HostExecStartParams) -> tuple[list[str] | None, str | None]:
        """根据能力类型构造 `(argv, shell_command)`，非 `linux_shell` 严禁走 shell 字符串执行。"""
        argv = _extract_str_argv(params.args.get("argv"))
        if params.capability == "linux_shell":
            if argv is not None:
                if not argv:
                    raise ValueError("linux_shell args.argv must not be empty.")
                return argv, None
            cmd = params.args.get("command")
            if isinstance(cmd, str) and cmd.strip():
                return None, cmd
            raise ValueError("linux_shell requires non-empty args.command or args.argv.")
        if params.capability == "docker_ops":
            return (
                self._build_prefixed_tool_argv(
                    "docker",
                    frozenset({"ps", "images", "logs", "inspect", "compose", "exec", "version"}),
                    params,
                    argv,
                ),
                None,
            )
        if params.capability == "local_git":
            return (
                self._build_prefixed_tool_argv(
                    "git",
                    frozenset({"status", "diff", "log", "branch", "rev-parse", "show"}),
                    params,
                    argv,
                ),
                None,
            )
        raise ValueError(f"Subprocess execution is not supported for capability '{params.capability}'.")

    async def _spawn_subprocess(
        self,
        params: HostExecStartParams,
    ) -> tuple[asyncio.subprocess.Process, WindowsJobObject | None, int | None]:
        argv, shell_cmd = self._build_command_spec(params)
        cwd: str | None = params.cwd
        if cwd is None and self._workspace_root is not None:
            cwd = str(self._workspace_root)
        elif cwd is not None and self._workspace_root is not None:
            cwd = str(_validate_fs_path(cwd, workspace_root=self._workspace_root))

        env: dict[str, str] | None = None
        if params.env_overrides:
            env = dict(os.environ)
            env.update(params.env_overrides)

        spawn_kwargs: dict[str, Any] = {
            "stdout": asyncio.subprocess.PIPE,
            "stderr": asyncio.subprocess.PIPE,
            "cwd": cwd,
            "env": env,
        }
        if sys.platform == "win32":
            create_no_window = getattr(subprocess, "CREATE_NO_WINDOW", 0)
            spawn_kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP | create_no_window
        else:
            spawn_kwargs["start_new_session"] = True

        if argv is not None:
            proc = await asyncio.create_subprocess_exec(*argv, **spawn_kwargs)
        elif shell_cmd is not None:
            proc = await asyncio.create_subprocess_shell(shell_cmd, **spawn_kwargs)
        else:
            raise ValueError("Either argv or shell command must be specified.")

        win_job: WindowsJobObject | None = None
        if sys.platform == "win32":
            win_job = WindowsJobObject.create()
            if win_job is not None and not win_job.assign_pid(proc.pid):
                win_job.close_without_kill()
                win_job = None

        return proc, win_job, proc.pid

    async def _pump_stream(
        self,
        job: _ManagedNodeJob,
        stream: asyncio.StreamReader | None,
        kind: HostExecStreamKind,
        *,
        emit_chunk: ChunkEmitter,
        should_stream: bool,
    ) -> None:
        if stream is None:
            return
        while True:
            data = await stream.read(_STREAM_READ_BYTES)
            if not data:
                break
            text = data.decode("utf-8", errors="replace")
            if should_stream:
                job.seq += 1
                with contextlib.suppress(Exception):
                    await emit_chunk(
                        HostExecChunkParams(
                            call_id=job.call_id,
                            lease_epoch=job.lease_epoch,
                            seq=job.seq,
                            stream=kind,
                            data=text,
                        )
                    )

    async def _supervise_subprocess_job(
        self,
        job: _ManagedNodeJob,
        params: HostExecStartParams,
        *,
        emit_chunk: ChunkEmitter,
        emit_finish: FinishEmitter,
    ) -> None:
        proc = job.process
        if proc is None:
            return
        stdout_task = asyncio.create_task(
            self._pump_stream(job, proc.stdout, "stdout", emit_chunk=emit_chunk, should_stream=params.stream),
            name=f"node-stdout-{job.call_id}",
        )
        stderr_task = asyncio.create_task(
            self._pump_stream(job, proc.stderr, "stderr", emit_chunk=emit_chunk, should_stream=params.stream),
            name=f"node-stderr-{job.call_id}",
        )
        try:
            try:
                await asyncio.wait_for(proc.wait(), timeout=params.timeout_sec)
            except TimeoutError:
                job.timed_out = True
                await asyncio.to_thread(
                    _kill_process_tree_sync,
                    pid=proc.pid,
                    pgid=job.pid_group,
                    win_job=job.win_job,
                )
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(proc.wait(), timeout=2.0)

            await asyncio.gather(stdout_task, stderr_task, return_exceptions=True)

            exit_code = proc.returncode
            if job.cancelled:
                status: HostExecStatus = "cancelled"
            elif job.timed_out:
                status = "timeout"
            elif exit_code == 0:
                status = "ok"
            else:
                status = "error"
            job.final_status = status
            job.exit_code = exit_code
        finally:
            if not stdout_task.done():
                stdout_task.cancel()
            if not stderr_task.done():
                stderr_task.cancel()
            if job.win_job is not None and job.win_job.is_open:
                # 正常退出时通过 close_without_kill() 释放 Job Object 句柄，严禁误杀任何外部进程
                job.win_job.close_without_kill()
            self._remove_pid_from_ledger(job.call_id)
            job.duration_ms = max(0, int((time.monotonic() - job.started_mono) * 1000))
            job.finished = True
            with contextlib.suppress(Exception):
                await emit_finish(
                    HostExecFinishParams(
                        call_id=job.call_id,
                        lease_epoch=job.lease_epoch,
                        status=job.final_status,
                        exit_code=job.exit_code,
                        result=job.final_result,
                        artifacts=job.final_artifacts,
                        duration_ms=job.duration_ms,
                    )
                )


__all__ = [
    "ArtifactUploader",
    "ChunkEmitter",
    "FinishEmitter",
    "NodeExecutor",
    "make_http_artifact_uploader",
]
