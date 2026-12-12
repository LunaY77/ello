# pyright: strict
"""工作台主动铺场与 PGID 租约清场 Agent CLI 原语：`ello space`。

提供以下子命令（全部默认输出结构化 JSON 并支持 `--json/--no-json` 与单行 `usage_hint` 自纠错）：
- `ello space terminal run`：托管 PTY 运行命令 + 真实端口/HTTP/正则探活 + 4 级租约；
- `ello space browser open`：右分屏/当前栏打开内置浏览器（支持 `http(s)://` 与安全本地 `.html`）；
- `ello space file open`：打开工作区源码/Diff/Markdown/HTML；
- `ello space stage`：一键原子铺场（起服务 -> 探活 -> 右分屏内置浏览器，失败自动按 PGID 回滚）；
- `ello space list`：列举当前 Bot Space 活跃租约与服务；
- `ello space cleanup`：按租约或归属精准清场并输出 `stop_verdict`。
"""

from __future__ import annotations

import json
import sys
from typing import Annotated, Any, cast

import typer
from pydantic import ValidationError

from ello.cli.agent_cli import AgentCliError, InternalBridgeClient, emit_cli_error
from ello.services.workbench import (
    LeaseLevel,
    SpaceBrowserOpenRequest,
    SpaceCleanupRequest,
    SpaceFileMode,
    SpaceFileOpenRequest,
    SpaceSplitTarget,
    SpaceStageRequest,
    SpaceTerminalRunRequest,
)

space_app = typer.Typer(
    name="space",
    help="Bot Space 工作台主动铺场、终端探活、内置浏览器与 PGID 租约清场命令族。",
    no_args_is_help=True,
)
terminal_app = typer.Typer(
    name="terminal",
    help="在当前 Bot Space 托管 PTY 中运行并探活本地服务。",
    no_args_is_help=True,
)
browser_app = typer.Typer(
    name="browser",
    help="在当前 Bot Space 右分屏或当前栏唤起内置浏览器。",
    no_args_is_help=True,
)
file_app = typer.Typer(
    name="file",
    help="在当前 Bot Space 右分屏打开工作区文件（支持行号高亮与预览/源码/Diff 视图）。",
    no_args_is_help=True,
)

space_app.add_typer(terminal_app, name="terminal")
space_app.add_typer(browser_app, name="browser")
space_app.add_typer(file_app, name="file")

_HTTP_TIMEOUT_BUFFER_SECONDS = 15.0


def _emit_json(data: Any, *, as_json: bool) -> None:
    if as_json:
        sys.stdout.write(json.dumps(data, ensure_ascii=False) + "\n")
    else:
        sys.stdout.write(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    sys.stdout.flush()


@terminal_app.command("run")
def space_terminal_run_cmd(
    cmd: Annotated[str, typer.Option("--cmd", help="要在受管 PTY 中执行的 Shell 命令。")],
    name: Annotated[str | None, typer.Option("--name", help="终端标签名称（配合 --reuse 复用）。")] = None,
    reuse: Annotated[bool, typer.Option("--reuse/--no-reuse", help="若同名终端仍在运行则直接复用。")] = False,
    wait_port: Annotated[
        int | None, typer.Option("--wait-port", min=1, max=65535, help="等待本机 TCP 端口就绪。")
    ] = None,
    wait_http: Annotated[
        str | None,
        typer.Option("--wait-http", help="等待 HTTP 2xx/3xx 探活（完整 URL 或配合 --wait-port 的 /path）。"),
    ] = None,
    wait_pattern: Annotated[str | None, typer.Option("--wait-pattern", help="等待 PTY 输出匹配正则表达式。")] = None,
    timeout: Annotated[float, typer.Option("--timeout", min=0.5, max=300.0, help="探活超时时间（秒）。")] = 30.0,
    lease: Annotated[str, typer.Option("--lease", help="租约等级：run|session|acceptance|manual。")] = "run",
    lease_id: Annotated[str | None, typer.Option("--lease-id", help="可选挂载到已有租约 ID。")] = None,
    item_id: Annotated[
        str | None, typer.Option("--item-id", help="可选绑定验收 WorkItem ID（配合 acceptance 租约）。")
    ] = None,
    focus: Annotated[bool, typer.Option("--focus/--no-focus", help="是否聚焦终端标签（默认后台静默启动）。")] = False,
    split: Annotated[str, typer.Option("--split", help="打开位置：right|current。")] = "right",
    cwd: Annotated[str | None, typer.Option("--cwd", help="相对工作区的可选子目录。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """在当前 Bot Space 托管 PTY 中启动命令并执行真实健康探活。"""
    hint = (
        "ello space terminal run --cmd '<shell>' [--name '<label>'] [--reuse] "
        "[--wait-port <port>] [--wait-http <url_or_path>] [--wait-pattern '<regex>'] "
        "[--lease run|session|acceptance|manual] [--focus] --json"
    )
    try:
        req = SpaceTerminalRunRequest(
            cmd=cmd,
            name=name,
            reuse=reuse,
            wait_port=wait_port,
            wait_http=wait_http,
            wait_pattern=wait_pattern,
            timeout=timeout,
            lease=cast(LeaseLevel, lease),
            lease_id=lease_id,
            item_id=item_id,
            focus=focus,
            split=cast(SpaceSplitTarget, split),
            cwd=cwd,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json(
            "/internal/v1/workbench/terminal/run",
            req.model_dump(mode="json", exclude_none=True),
            usage_hint=hint,
            timeout=timeout + _HTTP_TIMEOUT_BUFFER_SECONDS,
        )
    except ValidationError as exc:
        emit_cli_error(error_code="VALIDATION_ERROR", message=str(exc), usage_hint=hint, exit_code=2)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


@browser_app.command("open")
def space_browser_open_cmd(
    target: Annotated[
        str | None, typer.Argument(help="目标 http(s):// URL 或工作区/scratch 内本地 .html 路径。")
    ] = None,
    url: Annotated[str | None, typer.Option("--url", help="目标 URL 或本地 .html 路径（可替代位置参数）。")] = None,
    split: Annotated[str, typer.Option("--split", help="打开位置：right|current。")] = "right",
    reuse_origin: Annotated[
        bool, typer.Option("--reuse-origin/--no-reuse-origin", help="同源标签原地导航复用。")
    ] = True,
    focus: Annotated[bool, typer.Option("--focus/--no-focus", help="是否聚焦浏览器标签。")] = True,
    title: Annotated[str | None, typer.Option("--title", help="可选标签标题。")] = None,
    lease_id: Annotated[str | None, typer.Option("--lease-id", help="可选关联租约 ID。")] = None,
    summary: Annotated[str | None, typer.Option("--summary", help="跨 Space 后台铺场就绪提示摘要。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """在当前 Bot Space 右分屏或当前栏打开内置浏览器标签（支持 http(s) 与受控本地 .html）。"""
    hint = "ello space browser open <url_or_local_html_path> [--split right|current] [--reuse-origin] [--focus] --json"
    effective_url = (url or target or "").strip()
    if not effective_url:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message="Provide a URL or local .html path via positional argument or --url.",
            usage_hint=hint,
            exit_code=2,
        )
    try:
        req = SpaceBrowserOpenRequest(
            url=effective_url,
            split=cast(SpaceSplitTarget, split),
            reuse_origin=reuse_origin,
            focus=focus,
            title=title,
            lease_id=lease_id,
            summary=summary,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json(
            "/internal/v1/workbench/browser/open",
            req.model_dump(mode="json", exclude_none=True),
            usage_hint=hint,
        )
    except ValidationError as exc:
        emit_cli_error(error_code="VALIDATION_ERROR", message=str(exc), usage_hint=hint, exit_code=2)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


@file_app.command("open")
def space_file_open_cmd(
    target: Annotated[str | None, typer.Argument(help="工作区或会话隔离目录内的文件路径。")] = None,
    path: Annotated[str | None, typer.Option("--path", help="目标文件路径（可替代位置参数）。")] = None,
    line: Annotated[int | None, typer.Option("--line", min=1, help="定位并闪烁高亮的行号（自动切源码模式）。")] = None,
    mode: Annotated[str | None, typer.Option("--mode", help="视图模式：preview|source|diff。")] = None,
    split: Annotated[str, typer.Option("--split", help="打开位置：right|current。")] = "right",
    focus: Annotated[bool, typer.Option("--focus/--no-focus", help="是否聚焦打开的标签。")] = True,
    title: Annotated[str | None, typer.Option("--title", help="可选标签标题。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """在当前 Bot Space 打开工作区或会话临时目录内的文件。"""
    hint = "ello space file open <path> [--line <n>] [--mode source|diff|preview] [--split right|current] --json"
    effective_path = (path or target or "").strip()
    if not effective_path:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message="Provide a file path via positional argument or --path.",
            usage_hint=hint,
            exit_code=2,
        )
    try:
        req = SpaceFileOpenRequest(
            path=effective_path,
            line=line,
            mode=cast(SpaceFileMode, mode) if mode is not None else None,
            split=cast(SpaceSplitTarget, split),
            focus=focus,
            title=title,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json(
            "/internal/v1/workbench/file/open",
            req.model_dump(mode="json", exclude_none=True),
            usage_hint=hint,
        )
    except ValidationError as exc:
        emit_cli_error(error_code="VALIDATION_ERROR", message=str(exc), usage_hint=hint, exit_code=2)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


@space_app.command("stage")
def space_stage_cmd(
    cmd: Annotated[str, typer.Option("--cmd", help="启动待预览/验收服务的 Shell 命令。")],
    name: Annotated[str | None, typer.Option("--name", help="托管终端标签名称。")] = None,
    reuse: Annotated[bool, typer.Option("--reuse/--no-reuse", help="若同名活跃终端已存在则复用。")] = False,
    wait_port: Annotated[
        int | None, typer.Option("--wait-port", min=1, max=65535, help="等待本机 TCP 端口监听。")
    ] = None,
    wait_http: Annotated[
        str | None, typer.Option("--wait-http", help="等待 HTTP 2xx/3xx 探活（URL 或 /path）。")
    ] = None,
    wait_pattern: Annotated[str | None, typer.Option("--wait-pattern", help="等待 PTY 输出匹配正则表达式。")] = None,
    url: Annotated[str | None, typer.Option("--url", help="探活成功后在右分屏内置浏览器打开的目标 URL。")] = None,
    timeout: Annotated[float, typer.Option("--timeout", min=0.5, max=300.0, help="探活超时（秒）。")] = 30.0,
    lease: Annotated[
        str, typer.Option("--lease", help="租约等级：run|session|acceptance|manual（默认 run）。")
    ] = "run",
    item_id: Annotated[str | None, typer.Option("--item-id", help="可选绑定验收 WorkItem ID。")] = None,
    split: Annotated[str, typer.Option("--split", help="浏览器分屏位置：right|current。")] = "right",
    reuse_origin: Annotated[
        bool, typer.Option("--reuse-origin/--no-reuse-origin", help="同源浏览器标签原地导航复用。")
    ] = True,
    focus: Annotated[bool, typer.Option("--focus/--no-focus", help="是否聚焦右分屏浏览器标签。")] = True,
    title: Annotated[str | None, typer.Option("--title", help="可选浏览器标签标题。")] = None,
    summary: Annotated[str | None, typer.Option("--summary", help="跨 Space 后台就绪轻提示文案。")] = None,
    cwd: Annotated[str | None, typer.Option("--cwd", help="相对工作区的可选子目录。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """一键原子铺场：起服务 -> 真实探活 -> 右分屏开内置浏览器，任一步失败自动按 PGID 回滚。"""
    hint = (
        "ello space stage --cmd '<shell>' --wait-port <port> [--wait-http <path>] "
        "[--url http://127.0.0.1:<port>] [--lease run|session|acceptance|manual] --json"
    )
    try:
        req = SpaceStageRequest(
            cmd=cmd,
            name=name,
            reuse=reuse,
            wait_port=wait_port,
            wait_http=wait_http,
            wait_pattern=wait_pattern,
            url=url,
            timeout=timeout,
            lease=cast(LeaseLevel, lease),
            item_id=item_id,
            split=cast(SpaceSplitTarget, split),
            reuse_origin=reuse_origin,
            focus=focus,
            title=title,
            summary=summary,
            cwd=cwd,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json(
            "/internal/v1/workbench/stage",
            req.model_dump(mode="json", exclude_none=True),
            usage_hint=hint,
            timeout=timeout + _HTTP_TIMEOUT_BUFFER_SECONDS,
        )
    except ValidationError as exc:
        emit_cli_error(error_code="VALIDATION_ERROR", message=str(exc), usage_hint=hint, exit_code=2)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


@space_app.command("list")
def space_list_cmd(
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """列举当前 Bot Space 下活跃的 PGID 租约与托管服务进程。"""
    hint = "ello space list --json"
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", "/internal/v1/workbench/list", usage_hint=hint)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


@space_app.command("cleanup")
def space_cleanup_cmd(
    lease_id: Annotated[str | None, typer.Option("--lease", help="指定待回收的租约 ID。")] = None,
    all_owned: Annotated[bool, typer.Option("--all-owned", help="回收当前 Bot/Session 归属的全部活跃租约。")] = False,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """按租约或归属精准按 PGID 清场并核验 `stop_verdict`。"""
    hint = "ello space cleanup --lease <lease_id> | --all-owned --json"
    if not lease_id and not all_owned:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message="Specify --lease <lease_id> or --all-owned.",
            usage_hint=hint,
            exit_code=2,
        )
    try:
        req = SpaceCleanupRequest(lease_id=lease_id, all_owned=all_owned)
        client = InternalBridgeClient.from_env()
        data = client.post_json(
            "/internal/v1/workbench/cleanup",
            req.model_dump(mode="json", exclude_none=True),
            usage_hint=hint,
        )
    except ValidationError as exc:
        emit_cli_error(error_code="VALIDATION_ERROR", message=str(exc), usage_hint=hint, exit_code=2)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=hint,
            details=exc.details,
        )
    _emit_json(data, as_json=json_output)


def register_space_cli(root_app: typer.Typer) -> None:
    """将 `ello space` 子命令树注册到根 Typer 应用。"""
    root_app.add_typer(space_app, name="space")


__all__ = ["register_space_cli", "space_app"]
