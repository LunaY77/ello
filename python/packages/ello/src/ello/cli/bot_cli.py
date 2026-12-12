# pyright: strict
"""Bot 提案创建 Agent CLI 原语：`ello bot create --offer`。

约束：
- Agent 只能通过 `--offer` 在当前会话流中发起待确认 Bot 创建提议卡片，绝不允许静默建库；
- 经当前 Run 的 0600 凭据调用本机 Internal Bridge `POST /internal/v1/bots/offer`。
"""

from __future__ import annotations

import json
import sys
from typing import Annotated, Any, cast

import typer
from pydantic import ValidationError

from ello.cli.agent_cli import AgentCliError, InternalBridgeClient, emit_cli_error
from ello.core.errors import DomainError
from ello.models.enums import BotPermissionMode
from ello.services.bots.models import ReasoningEffortLevel
from ello.services.realtime.session_models import HarnessId
from ello.services.sessions.bot_offers import BotCreateOfferRequest, BotOfferToolsConfig

bot_app = typer.Typer(
    name="bot",
    help="向用户提议创建新专职 Bot（必须携带 --offer，绝不静默建 Bot）。",
    no_args_is_help=True,
)

_USAGE_HINT = (
    "ello bot create --offer --name '<name>' [--role '<role>'] [--soul '<markdown>'] "
    "[--engine native|claude|codex|agy] [--model '<model>'] [--effort low|medium|high|xhigh] "
    "[--perm inherit|ask|accept_edits|smart_auto|full_access] [--project '<project_id>'] "
    "[--no-web|--no-browser|--no-terminal] --json"
)


def _emit_json(data: Any, *, as_json: bool) -> None:
    if as_json:
        sys.stdout.write(json.dumps(data, ensure_ascii=False) + "\n")
    else:
        sys.stdout.write(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    sys.stdout.flush()


def _resolve_tools_config(
    *,
    tools: list[str] | None,
    no_web: bool,
    no_browser: bool,
    no_terminal: bool,
) -> BotOfferToolsConfig:
    """合并 `--tool` 白名单与 `--no-*` 关闭开关为规范化的 `BotOfferToolsConfig`。"""
    if tools:
        normalized = {item.strip().lower() for item in tools if item.strip()}
        unknown = normalized - {"web", "browser", "terminal"}
        if unknown:
            bad = ", ".join(sorted(unknown))
            raise ValueError(f"Unsupported --tool value(s): {bad}. Allowed: web, browser, terminal.")
        web = "web" in normalized
        browser = "browser" in normalized
        terminal = "terminal" in normalized
    else:
        web = True
        browser = True
        terminal = True

    if no_web:
        web = False
    if no_browser:
        browser = False
    if no_terminal:
        terminal = False
    return BotOfferToolsConfig(web=web, browser=browser, terminal=terminal)


@bot_app.command("create")
def bot_create_cmd(
    offer: Annotated[
        bool,
        typer.Option("--offer", help="以对话内待确认提议卡片形式发起创建（必须开启，禁止静默创建）。"),
    ] = False,
    name: Annotated[str, typer.Option("--name", help="建议的新 Bot 唯一名称（不含 @）。")] = "",
    role: Annotated[str, typer.Option("--role", help="一句话职责说明。")] = "",
    soul: Annotated[str, typer.Option("--soul", help="初始人设与指令（SOUL.md 正文）。")] = "",
    avatar: Annotated[str | None, typer.Option("--avatar", help="预设头像键（如 preset:shiba）。")] = None,
    engine: Annotated[str | None, typer.Option("--engine", help="执行引擎：native|claude|codex|agy。")] = None,
    model: Annotated[str | None, typer.Option("--model", help="默认模型标识。")] = None,
    effort: Annotated[str, typer.Option("--effort", help="思考强度：low|medium|high|xhigh|max。")] = "medium",
    fast: Annotated[bool, typer.Option("--fast", help="是否默认开启快速模式。")] = False,
    perm: Annotated[
        str,
        typer.Option("--perm", help="执行权限：inherit|ask|accept_edits|smart_auto|full_access。"),
    ] = "accept_edits",
    project: Annotated[
        list[str] | None,
        typer.Option("--project", help="建议关联的项目 ID 或名称，可重复传参。"),
    ] = None,
    tool: Annotated[
        list[str] | None,
        typer.Option("--tool", help="显式启用指定工具（web|browser|terminal），可重复传参。"),
    ] = None,
    no_web: Annotated[bool, typer.Option("--no-web", help="关闭联网搜索能力。")] = False,
    no_browser: Annotated[bool, typer.Option("--no-browser", help="关闭内嵌浏览器能力。")] = False,
    no_terminal: Annotated[bool, typer.Option("--no-terminal", help="关闭终端命令能力。")] = False,
    connector: Annotated[
        list[str] | None,
        typer.Option("--connector", help="建议授权的连接器 ID，可重复传参。"),
    ] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """向当前对话流推送一张待确认的 Bot 创建提议卡片，绝不绕过用户直接建库。"""
    if not offer:
        emit_cli_error(
            error_code="OFFER_REQUIRED",
            message=(
                "Direct bot creation is not permitted from agent CLI. "
                "Pass --offer to propose a bot for user confirmation."
            ),
            usage_hint=_USAGE_HINT,
            exit_code=2,
        )
    if not name.strip():
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message="Option '--name' is required and must not be empty.",
            usage_hint=_USAGE_HINT,
            exit_code=2,
        )
    try:
        tools_config = _resolve_tools_config(
            tools=tool,
            no_web=no_web,
            no_browser=no_browser,
            no_terminal=no_terminal,
        )
        req = BotCreateOfferRequest(
            name=name,
            role=role,
            avatar_ref=avatar,
            initial_soul=soul,
            default_harness_id=cast(HarnessId | None, engine),
            default_model=model,
            default_effort=cast(ReasoningEffortLevel, effort),
            default_fast=fast,
            default_permission_mode=cast(BotPermissionMode, perm),
            project_ids=tuple(project or ()),
            tools_config=tools_config,
            connector_ids=tuple(connector or ()),
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/bots/offer", req.model_dump(mode="json"))
    except DomainError as exc:
        emit_cli_error(
            error_code=exc.public_code,
            message=exc.message,
            usage_hint=_USAGE_HINT,
            exit_code=2,
        )
    except (ValidationError, ValueError) as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint=_USAGE_HINT,
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=_USAGE_HINT,
        )
    _emit_json(data, as_json=json_output)


def register_bot_cli(root_app: typer.Typer) -> None:
    """将 `ello bot` 子命令树注册到根 Typer 应用。"""
    root_app.add_typer(bot_app, name="bot")


__all__ = ["bot_app", "register_bot_cli"]
