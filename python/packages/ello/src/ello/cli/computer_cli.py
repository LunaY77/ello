# pyright: strict
"""跨全引擎统一的 `ello computer` CLI 原语（对接 MIT `trycua/cua-driver` + Ello Computer Safety Shim）。

子命令一览：
- `ello computer status --json`：查询总开关、桌面宿主在线态、MIT `cua-driver` 版本与 macOS TCC 权限；
- `ello computer enable|disable --json`：显式开关 `$ELLO_HOME/computer-use.json`（默认关闭）；
- `ello computer apps --json`：列举宿主机运行中的可操作应用与窗口（自动过滤 L3 禁区）；
- `ello computer snapshot --app '<App>' [--window-id '<wid>'] --json`：后台采集无障碍树快照；
- `ello computer action --app '<App>' --action click|set_value|type|press|hotkey|scroll|drag ... --json`：
  默认真后台无抢焦投递，敏感文本支持 `--secret-ref` 或 `--text-stdin` 绝不进命令行参数；
- `ello computer screenshot --app '<App>' [--window-id '<wid>'] --json`：原生 `ScreenCaptureKit` 后台单窗截图。
"""

from __future__ import annotations

import json
import os
import sys
from typing import Annotated, Any

import typer
from pydantic import BaseModel, ValidationError

from ello.api.internal.computer_routes import (
    InternalComputerActionRequest,
    InternalComputerAppsRequest,
    InternalComputerScreenshotRequest,
    InternalComputerSnapshotRequest,
    InternalComputerStatusRequest,
)
from ello.assembly.paths import Paths
from ello.cli.agent_cli import (
    AgentCliError,
    InternalBridgeClient,
    emit_cli_error,
)
from ello.services.computer import ComputerToggleStore

computer_app = typer.Typer(
    name="computer",
    help="受控桌面 Computer Use 原语（MIT trycua/cua-driver + 四层安全护栏）。",
    no_args_is_help=True,
)

_COMPUTER_HINTS: dict[str, str] = {
    "status": "ello computer status [--host-id '<hid>'] --json",
    "enable": "ello computer enable --json",
    "disable": "ello computer disable --json",
    "apps": "ello computer apps [--all] [--no-windows] --json",
    "snapshot": (
        "ello computer snapshot --app '<App>' [--window-id '<wid>'] [--query '<text>'] [--max-elements 200] --json"
    ),
    "action": (
        "ello computer action --app '<App>' --action click|set_value|type|press|hotkey|scroll|drag "
        "[--ref '<token>'] [--x <n> --y <n>] [--text-stdin | --secret-ref '<sec>'] "
        "[--delivery-mode background|foreground] --json"
    ),
    "screenshot": "ello computer screenshot --app '<App>' [--window-id '<wid>'] [--scope window|desktop] --json",
}


def _emit_output(payload: Any, *, json_output: bool) -> None:
    if json_output:
        typer.echo(json.dumps(payload, ensure_ascii=False))
    else:
        typer.echo(json.dumps(payload, ensure_ascii=False, indent=2))


def _format_validation_error(exc: ValidationError) -> str:
    parts: list[str] = []
    for err in exc.errors():
        loc = ".".join(str(seg) for seg in err.get("loc", ()))
        msg = str(err.get("msg", "invalid value"))
        parts.append(f"{loc}: {msg}" if loc else msg)
    return "; ".join(parts) if parts else str(exc)


def _has_bridge_env() -> bool:
    return bool(
        (os.environ.get("ELLO_BRIDGE_URL", "").strip() and os.environ.get("ELLO_RUN_TOKEN", "").strip())
        or os.environ.get("ELLO_RUN_AUTH_FILE", "").strip()
    )


def _call_computer_bridge(
    *,
    action: str,
    model_cls: type[BaseModel] | None,
    raw_payload: dict[str, Any],
    usage_hint: str,
    json_output: bool,
    timeout: float = 35.0,
) -> None:
    if model_cls is not None:
        try:
            validated = model_cls.model_validate(raw_payload)
        except ValidationError as exc:
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_validation_error(exc),
                usage_hint=usage_hint,
                exit_code=2,
            )
        wire_payload = validated.model_dump(mode="json", exclude_none=True)
    else:
        wire_payload = raw_payload

    try:
        client = InternalBridgeClient.from_env()
        resp = client.post(
            f"/computer/{action}",
            wire_payload,
            usage_hint=usage_hint,
            timeout=timeout,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=exc.usage_hint,
            exit_code=exc.exit_code,
            details=exc.details,
        )
    _emit_output(resp, json_output=json_output)


@computer_app.command("status")
def computer_status_cmd(
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """查看 Computer Use 总开关、桌面宿主在线态、MIT `cua-driver` 版本与 macOS TCC 权限。"""
    payload: dict[str, Any] = {}
    if host_id is not None:
        payload["preferred_host_id"] = host_id
    _call_computer_bridge(
        action="status",
        model_cls=InternalComputerStatusRequest,
        raw_payload=payload,
        usage_hint=_COMPUTER_HINTS["status"],
        json_output=json_output,
    )


@computer_app.command("enable")
def computer_enable_cmd(
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """仅限本机 Owner 显式启用 Computer Use 总开关（持久化至 `$ELLO_HOME/computer-use.json`，严禁 Agent 自启）。"""
    if _has_bridge_env():
        emit_cli_error(
            error_code="COMPUTER_TOGGLE_OWNER_ONLY",
            message=(
                "Agents cannot self-enable Computer Use. "
                "The local owner must explicitly run `ello computer enable` outside an agent run "
                "or set ELLO_ALLOW_COMPUTER_USE=1."
            ),
            usage_hint=_COMPUTER_HINTS["enable"],
            exit_code=1,
        )
    store = ComputerToggleStore(Paths.from_env().home.resolve())
    state = store.write_enabled(True)
    _emit_output({"ok": True, "action": "enable", "data": state.model_dump(mode="json")}, json_output=json_output)


@computer_app.command("disable")
def computer_disable_cmd(
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """仅限本机 Owner 停用 Computer Use 总开关（持久化至 `$ELLO_HOME/computer-use.json`，不经 Agent Bridge）。"""
    if _has_bridge_env():
        emit_cli_error(
            error_code="COMPUTER_TOGGLE_OWNER_ONLY",
            message=("Global Computer Use toggle can only be modified by the local owner outside an agent run."),
            usage_hint=_COMPUTER_HINTS["disable"],
            exit_code=1,
        )
    store = ComputerToggleStore(Paths.from_env().home.resolve())
    state = store.write_enabled(False)
    _emit_output({"ok": True, "action": "disable", "data": state.model_dump(mode="json")}, json_output=json_output)


@computer_app.command("apps")
def computer_apps_cmd(
    running_only: Annotated[bool, typer.Option("--running-only/--all", help="仅列举运行中的应用。")] = True,
    include_windows: Annotated[bool, typer.Option("--windows/--no-windows", help="是否附带各应用窗口列表。")] = True,
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """列举宿主机运行中的可操作桌面应用与窗口（自动剔除 L3 禁区应用）。"""
    payload: dict[str, Any] = {
        "running_only": running_only,
        "include_windows": include_windows,
    }
    if host_id is not None:
        payload["preferred_host_id"] = host_id
    _call_computer_bridge(
        action="apps",
        model_cls=InternalComputerAppsRequest,
        raw_payload=payload,
        usage_hint=_COMPUTER_HINTS["apps"],
        json_output=json_output,
    )


@computer_app.command("snapshot")
def computer_snapshot_cmd(
    app_name: Annotated[str | None, typer.Option("--app", help="目标应用名称（如 Finder）。")] = None,
    bundle_id: Annotated[str | None, typer.Option("--bundle-id", help="目标应用 Bundle ID。")] = None,
    pid: Annotated[int | None, typer.Option("--pid", help="目标应用 PID。")] = None,
    window_id: Annotated[str | None, typer.Option("--window-id", help="目标窗口 ID 字符串。")] = None,
    query: Annotated[str | None, typer.Option("--query", help="可选元素筛选关键词。")] = None,
    max_elements: Annotated[int, typer.Option("--max-elements", help="最大返回元素数（1-1000）。")] = 200,
    max_depth: Annotated[int | None, typer.Option("--max-depth", help="可选最大无障碍树遍历深度。")] = None,
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """后台采集目标桌面窗口的无障碍语义树快照（不抢前台焦点）。"""
    optional: dict[str, Any] = {
        "app": app_name,
        "bundle_id": bundle_id,
        "pid": pid,
        "window_id": window_id,
        "query": query,
        "max_depth": max_depth,
        "preferred_host_id": host_id,
    }
    payload: dict[str, Any] = {
        "max_elements": max_elements,
        **{k: v for k, v in optional.items() if v is not None},
    }
    _call_computer_bridge(
        action="snapshot",
        model_cls=InternalComputerSnapshotRequest,
        raw_payload=payload,
        usage_hint=_COMPUTER_HINTS["snapshot"],
        json_output=json_output,
    )


@computer_app.command("action")
def computer_action_cmd(
    action: Annotated[
        str,
        typer.Option(
            "--action",
            help="动作类型：click|double_click|right_click|set_value|type|press|hotkey|scroll|drag。",
        ),
    ],
    app_name: Annotated[str | None, typer.Option("--app", help="目标应用名称。")] = None,
    bundle_id: Annotated[str | None, typer.Option("--bundle-id", help="目标应用 Bundle ID。")] = None,
    pid: Annotated[int | None, typer.Option("--pid", help="目标应用 PID。")] = None,
    window_id: Annotated[str | None, typer.Option("--window-id", help="目标窗口 ID 字符串。")] = None,
    scope: Annotated[str, typer.Option("--scope", help="作用范围：window（默认）| desktop（需 L2 审批）。")] = "window",
    delivery_mode: Annotated[
        str,
        typer.Option("--delivery-mode", help="投递通道：background（默认真后台）| foreground（需 L2 审批）。"),
    ] = "background",
    ref: Annotated[str | None, typer.Option("--ref", help="快照元素令牌（如 s00000001:12）。")] = None,
    x: Annotated[float | None, typer.Option("--x", help="目标或起点 X 坐标。")] = None,
    y: Annotated[float | None, typer.Option("--y", help="目标或起点 Y 坐标。")] = None,
    to_x: Annotated[float | None, typer.Option("--to-x", help="拖拽终点 X 坐标。")] = None,
    to_y: Annotated[float | None, typer.Option("--to-y", help="拖拽终点 Y 坐标。")] = None,
    text: Annotated[
        str | None,
        typer.Option("--text", help="非敏感输入文本（敏感内容请用 --text-stdin 或 --secret-ref）。"),
    ] = None,
    value: Annotated[str | None, typer.Option("--value", help="非敏感 set_value 值。")] = None,
    text_stdin: Annotated[
        bool,
        typer.Option("--text-stdin", help="从 stdin 读取敏感输入文本，绝不暴露于命令行参数。"),
    ] = False,
    secret_ref: Annotated[str | None, typer.Option("--secret-ref", help="凭据引用句柄（执行边界实时解引用）。")] = None,
    key: Annotated[str | None, typer.Option("--key", help="按键名（press 使用）。")] = None,
    modifier: Annotated[list[str] | None, typer.Option("--modifier", help="可选修饰键（可重复）。")] = None,
    keys: Annotated[list[str] | None, typer.Option("--key-combo", help="组合键列表（可重复或用 + 连接）。")] = None,
    direction: Annotated[str, typer.Option("--direction", help="滚动方向：up|down|left|right。")] = "down",
    amount: Annotated[int, typer.Option("--amount", help="滚动步数（1-50）。")] = 3,
    expected_value: Annotated[str | None, typer.Option("--expected-value", help="可选读回期望值用于矛盾校验。")] = None,
    wait_for_approval: Annotated[bool, typer.Option("--wait", help="命中 L2 审批时阻塞等待用户决议。")] = False,
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """在指定桌面应用窗口上执行受控动作（四层安全护栏 + 诚实三态校验）。"""
    hint = _COMPUTER_HINTS["action"]
    stdin_text: str | None = None
    if text_stdin:
        if text is not None or value is not None or secret_ref is not None:
            emit_cli_error(
                error_code="INVALID_ARGS",
                message="Cannot combine --text-stdin with --text, --value, or --secret-ref.",
                usage_hint=hint,
                exit_code=2,
            )
        stdin_text = sys.stdin.read()

    normalized_keys: list[str] = []
    if keys:
        for entry in keys:
            normalized_keys.extend(part.strip() for part in entry.split("+") if part.strip())

    payload: dict[str, Any] = {
        "action": action,
        "scope": scope,
        "delivery_mode": delivery_mode,
        "direction": direction,
        "amount": amount,
        "wait_for_approval": wait_for_approval,
        "sensitive_input": bool(text_stdin or secret_ref is not None),
    }
    effective_text = stdin_text if (text_stdin and action == "type") else text
    effective_value = stdin_text if (text_stdin and action == "set_value") else value
    optional_action: dict[str, Any] = {
        "app": app_name,
        "bundle_id": bundle_id,
        "pid": pid,
        "window_id": window_id,
        "ref": ref,
        "x": x,
        "y": y,
        "to_x": to_x,
        "to_y": to_y,
        "text": effective_text,
        "value": effective_value,
        "key": key,
        "expected_value": expected_value,
        "preferred_host_id": host_id,
    }
    payload.update({k: v for k, v in optional_action.items() if v is not None})
    if modifier:
        payload["modifiers"] = modifier
    if normalized_keys:
        payload["keys"] = normalized_keys
    if secret_ref is not None:
        payload["secret_ref"] = {"secret_ref": secret_ref}

    _call_computer_bridge(
        action="action",
        model_cls=InternalComputerActionRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
        timeout=315.0 if wait_for_approval else 35.0,
    )


@computer_app.command("screenshot")
def computer_screenshot_cmd(
    app_name: Annotated[str | None, typer.Option("--app", help="目标应用名称。")] = None,
    bundle_id: Annotated[str | None, typer.Option("--bundle-id", help="目标应用 Bundle ID。")] = None,
    pid: Annotated[int | None, typer.Option("--pid", help="目标应用 PID。")] = None,
    window_id: Annotated[str | None, typer.Option("--window-id", help="目标窗口 ID 字符串。")] = None,
    scope: Annotated[
        str,
        typer.Option("--scope", help="截图范围：window（默认单窗）| desktop（需 L2 审批）。"),
    ] = "window",
    max_image_dimension: Annotated[int, typer.Option("--max-dim", help="长边最大像素上限（128-8192）。")] = 1600,
    wait_for_approval: Annotated[bool, typer.Option("--wait", help="命中 L2 审批时阻塞等待用户决议。")] = False,
    host_id: Annotated[str | None, typer.Option("--host-id", help="可选指定桌面宿主 ID。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """通过原生 `ScreenCaptureKit` 后台采集窗口截图（不抢前台焦点）。"""
    optional_shot: dict[str, Any] = {
        "app": app_name,
        "bundle_id": bundle_id,
        "pid": pid,
        "window_id": window_id,
        "preferred_host_id": host_id,
    }
    payload: dict[str, Any] = {
        "scope": scope,
        "max_image_dimension": max_image_dimension,
        "wait_for_approval": wait_for_approval,
        **{k: v for k, v in optional_shot.items() if v is not None},
    }
    _call_computer_bridge(
        action="screenshot",
        model_cls=InternalComputerScreenshotRequest,
        raw_payload=payload,
        usage_hint=_COMPUTER_HINTS["screenshot"],
        json_output=json_output,
        timeout=315.0 if wait_for_approval else 35.0,
    )


def register_computer_cli(root_app: typer.Typer) -> None:
    """将 `ello computer` 子命令族注册到主 `ello` Typer 应用。"""
    root_app.add_typer(computer_app, name="computer")


__all__ = ["computer_app", "register_computer_cli"]
