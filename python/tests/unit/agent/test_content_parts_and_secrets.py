"""扩展结构化 ContentPart、未知前向类型保真降级、快照单行裁剪与 SecretRef 安全边界测试。"""

import json

import pytest
from pydantic import BaseModel, ValidationError

from ello_agent import AgentRuntime, AgentSpec, ResolvedSecret, SecretRef, create_agent
from ello_agent.context import ContextManager, estimate_tokens
from ello_agent.context.pruning import prunable, prune_message
from ello_agent.context.tokens import IMAGE_TOKENS
from ello_agent.errors import ImageInputUnsupportedError, InvalidInputError
from ello_agent.images import IMAGE_OMITTED, image_part, validate_user_input
from ello_agent.messages import (
    RESERVED_V3_CONTENT_PART_TYPES,
    AssistantMessageItem,
    BrowserPageRefPart,
    CodeCommentBatchPart,
    ComputerSnapshotRefPart,
    DesignAnnotationBatchPart,
    InputImagePart,
    InputTextPart,
    ItemMeta,
    Message,
    OutputTextPart,
    UnknownContentPart,
    coerce_part,
    fenced_block,
    project,
    render_message_parts,
    text_part,
)
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.secrets import EnvSecretResolver, MappingSecretResolver, contains_secret_ref, parse_secret_ref
from tests.support import png

PNG_URL = image_part(png(), "image/png").image_url


def test_fenced_block_expands_backticks_against_escape() -> None:
    payload = "before\n```python\nprint('escape')\n````\nafter"
    block = fenced_block(payload, "markdown")
    lines = block.splitlines()
    assert lines[0] == "`````markdown"
    assert lines[-1] == "`````"
    assert payload in block


@pytest.mark.parametrize("kind", [*sorted(RESERVED_V3_CONTENT_PART_TYPES), "future_custom_widget"])
def test_unknown_content_parts_preserve_raw_json_and_degrade_gracefully(kind: str) -> None:
    raw = {
        "type": kind,
        "uri": "ello://kb/personal/notes.md",
        "level": "L1",
        "anchor": {"quote": "```danger```", "page": 3},
        "nested": [1, {"k": "v"}],
    }
    msg = Message.user([text_part("context:"), raw])
    dumped = msg.model_dump_json()
    reloaded = Message.model_validate_json(dumped)

    assert isinstance(reloaded.content, list)
    unknown = reloaded.content[1]
    assert isinstance(unknown, UnknownContentPart)
    assert unknown.type == kind
    assert unknown.raw_payload() == raw

    rendered = render_message_parts(reloaded)
    assert isinstance(rendered.content, list)
    part = rendered.content[1]
    assert isinstance(part, InputTextPart)
    assert f"[Context block: {kind}]" in part.text
    assert "````json" in part.text
    assert "ello://kb/personal/notes.md" in part.text


async def test_context_manager_renders_all_structured_parts_safely() -> None:
    design = DesignAnnotationBatchPart(
        page_url="http://localhost:5173/dashboard",
        page_title="Dashboard",
        browser_tab_id="btab_01",
        annotations=[{"kind": "change", "comment": "Fix ```header``` spacing", "anchor": {"selector": "header.nav"}}],
        images=[PNG_URL],
    )
    comments = CodeCommentBatchPart(
        worktree_id="wt_01",
        commit_sha="abc1234",
        comments=[
            {
                "file_path": "src/app.py",
                "start_line": 10,
                "end_line": 14,
                "body": "Avoid nested ```fences```",
                "code_snippet": "```raw```\nreturn 1",
            }
        ],
    )
    browser = BrowserPageRefPart(
        browser_tab_id="btab_02",
        url="http://localhost:5173/settings",
        title="Settings",
        snapshot_id="snap_b1",
        snapshot_text="button 'Save' ```code```",
        summary="Settings page",
        image_url=PNG_URL,
    )
    computer = ComputerSnapshotRefPart(
        snapshot_id="snap_c1",
        app_bundle_id="com.apple.Safari",
        window_title="Docs",
        ax_tree="AXWindow > AXButton ```ok```",
        summary="Docs window",
        image_url=PNG_URL,
    )
    history = [Message.user([design, comments, browser, computer])]

    view = await ContextManager(history=history, image_input=True).build()
    assert len(view) == 1
    assert isinstance(view[0].content, list)
    texts = [p.text for p in view[0].content if isinstance(p, InputTextPart)]
    images = [p for p in view[0].content if isinstance(p, InputImagePart)]
    combined = "\n".join(texts)

    assert "Design Annotations (1)" in combined
    assert "btab_01" in combined
    assert "Code Review Comments (1)" in combined
    assert "src/app.py:10-14" in combined
    assert "Browser Page Reference (`btab_02`)" in combined
    assert "Computer Snapshot Reference (`snap_c1`)" in combined
    assert "````text" in combined or "````\n" in combined
    assert len(images) == 3

    # 历史原样保留，未发生原地改写
    assert history[0].content == [design, comments, browser, computer]

    # 模型不接受图片时，所有关联图片一并降级为占位文本
    no_img_view = await ContextManager(history=history, image_input=False).build()
    assert isinstance(no_img_view[0].content, list)
    assert not any(isinstance(p, InputImagePart) for p in no_img_view[0].content)
    assert sum(1 for p in no_img_view[0].content if isinstance(p, InputTextPart) and p.text == IMAGE_OMITTED) == 3


async def test_context_manager_and_pruning_collapse_old_snapshots_to_one_line() -> None:
    old_browser = BrowserPageRefPart(
        browser_tab_id="btab_1",
        url="http://localhost:3000/a",
        title="Page\nOne",
        snapshot_id="snap_1",
        snapshot_text="huge DOM " * 400,
        summary="old summary\nline2",
        image_url=PNG_URL,
    )
    new_browser = BrowserPageRefPart(
        browser_tab_id="btab_1",
        url="http://localhost:3000/b",
        title="Page Two",
        snapshot_id="snap_2",
        snapshot_text="fresh DOM",
        summary="new summary",
    )
    old_comp = ComputerSnapshotRefPart(
        snapshot_id="comp_1",
        app_bundle_id="com.example.App",
        window_title="Win 1",
        ax_tree="AXGroup " * 400,
        image_url=PNG_URL,
    )
    new_comp = ComputerSnapshotRefPart(
        snapshot_id="comp_2",
        app_bundle_id="com.example.App",
        window_title="Win 2",
        ax_tree="AXButton Submit",
    )
    history = [
        Message.tool("c1", [old_browser]),
        Message.tool("c2", [old_comp]),
        Message.tool("c3", [new_browser]),
        Message.tool("c4", [new_comp]),
    ]

    # 即使未前移 pruned_before，被新快照取代的旧快照也自动折叠为单行摘要，最新快照完整保留
    view = await ContextManager(history=history).build()
    old_b_text = view[0].text
    old_c_text = view[1].text
    assert "\n" not in old_b_text and "Earlier browser snapshot pruned" in old_b_text and "snap_1" in old_b_text
    assert "\n" not in old_c_text and "Earlier computer snapshot pruned" in old_c_text and "comp_1" in old_c_text
    assert "fresh DOM" in view[2].text
    assert "AXButton Submit" in view[3].text

    # pruned_before 覆盖最新快照后，最新快照也经 prune_message 压缩为单行摘要
    assert prunable(history[2]) and prunable(history[3])
    pruned_b = prune_message(history[2])
    assert "\n" not in pruned_b.text and "Earlier browser snapshot pruned" in pruned_b.text

    # token 估算计入结构化块内嵌图片
    assert estimate_tokens([Message.tool("c1", [old_browser])]) > IMAGE_TOKENS


def test_structured_input_validation_and_project_defense_in_depth() -> None:
    valid_batch = DesignAnnotationBatchPart(page_url="http://localhost:5173", images=[PNG_URL])
    validate_user_input([valid_batch], image_input=True)
    with pytest.raises(ImageInputUnsupportedError):
        validate_user_input([valid_batch], image_input=False)
    with pytest.raises(InvalidInputError, match="inline data URL"):
        validate_user_input(
            [BrowserPageRefPart(browser_tab_id="btab_1", url="http://localhost", image_url="https://x/a.png")],
            image_input=True,
        )

    # project() 兜底渲染结构化与未知块，确保不会将非标准 type 裸传给 OpenAI Responses API
    msg = Message.user([coerce_part({"type": "kb_context_ref", "uri": "ello://kb/personal/doc.md"})])
    projected = project([msg])
    assert projected[0]["content"][0]["type"] == "input_text"
    assert "kb_context_ref" in projected[0]["content"][0]["text"]


async def test_secret_ref_never_serializes_plaintext() -> None:
    ref = SecretRef.parse("keyring:cred_123")
    assert ref.scheme == "keyring" and ref.key == "cred_123"
    assert ref.model_dump() == {"secret_ref": "keyring:cred_123"}
    assert parse_secret_ref({"secret_ref": "keyring:cred_123"}) == ref
    assert contains_secret_ref({"nested": [{"auth": {"secret_ref": "keyring:cred_123"}}]})
    assert not contains_secret_ref({"nested": ["plain"]})

    with pytest.raises(ValidationError):
        SecretRef.parse("plaintext-without-scheme")
    with pytest.raises(ValidationError):
        SecretRef.model_validate({"secret_ref": "keyring:ok", "extra": "nope"})

    plaintext = "super-secret-token-xyz-987654"
    resolver = MappingSecretResolver({"keyring:cred_123": plaintext})
    resolved = await resolver.resolve(ref)

    assert isinstance(resolved, ResolvedSecret)
    assert resolved.reveal() == plaintext
    assert plaintext not in str(resolved)
    assert plaintext not in repr(resolved)
    with pytest.raises(TypeError):
        json.dumps(resolved)

    class _AuditEnvelope(BaseModel):
        secret: ResolvedSecret

    dumped = _AuditEnvelope(secret=resolved).model_dump_json()
    assert plaintext not in dumped
    assert json.loads(dumped) == {"secret": {"secret_ref": "keyring:cred_123"}}


async def test_env_secret_resolver_enforces_allowlist_and_scheme() -> None:
    resolver = EnvSecretResolver(allowed_vars=("ALLOWED_KEY",), environ={"ALLOWED_KEY": "val1", "OTHER_KEY": "val2"})
    resolved = await resolver.resolve(SecretRef.parse("env:ALLOWED_KEY"))
    assert resolved.reveal() == "val1"

    with pytest.raises(KeyError, match="not allowed"):
        await resolver.resolve(SecretRef.parse("env:OTHER_KEY"))
    with pytest.raises(KeyError, match="Unsupported secret scheme"):
        await resolver.resolve(SecretRef.parse("keyring:ALLOWED_KEY"))


async def test_agent_fast_spec_maps_to_priority_service_tier() -> None:
    seen_params: list[dict[str, object]] = []

    async def scripted(messages: list[dict[str, object]], info: ScriptInfo):
        seen_params.append(dict(info.params))
        yield "ok"

    runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(scripted).resolved()))
    spec = AgentSpec(name="fast-bot", fast=True, tools=())
    agent = create_agent(spec, runtime)
    await agent.run("hi")
    assert seen_params[-1].get("service_tier") == "priority"
    assert "fast" not in seen_params[-1]
    await runtime.aclose()


async def test_assistant_unknown_content_part_projects_as_output_text() -> None:
    assistant_msg = Message(
        item=AssistantMessageItem(
            content=[
                OutputTextPart(text="Answer"),
                coerce_part({"type": "kb_context_ref", "uri": "ello://kb/personal/doc.md", "level": "L1"}),
            ]
        ),
        meta=ItemMeta(run_id="r1"),
    )
    view = await ContextManager(history=[assistant_msg]).build()
    assert isinstance(view[0].content, list)
    assert all(isinstance(part, OutputTextPart) for part in view[0].content)

    projected = project([assistant_msg])
    assert projected[0]["role"] == "assistant"
    parts = projected[0]["content"]
    assert [part["type"] for part in parts] == ["output_text", "output_text"]
    assert "kb_context_ref" in parts[1]["text"]
    assert "ello://kb/personal/doc.md" in parts[1]["text"]


async def test_code_comment_multiline_body_without_backticks_is_fenced() -> None:
    comments = CodeCommentBatchPart(
        comments=[
            {
                "file_path": "src/service.py",
                "start_line": 42,
                "body": "# Injected Markdown Heading\n---\nPlease guard empty list",
            }
        ]
    )
    view = await ContextManager(history=[Message.user([comments])]).build()
    rendered = view[0].text
    assert "```text\n# Injected Markdown Heading\n---\nPlease guard empty list\n```" in rendered
