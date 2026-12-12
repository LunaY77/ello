"""AgentDefinition 的校验、默认值补全与 Markdown 加载。"""

import re
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_agent import AgentDefaults, AgentDefinition, AgentSpec, load_agent_definition, load_agent_spec


def test_limits_default_to_unlimited() -> None:
    definition = AgentDefinition(name="a")
    assert definition.max_turns == 60
    assert definition.max_runtime == -1
    unlimited = AgentDefinition(name="u", max_turns=-1)
    assert unlimited.max_turns == -1


@pytest.mark.parametrize("field", ["max_turns", "max_runtime"])
@pytest.mark.parametrize("value", [0, -2])
def test_limits_reject_zero_and_other_negatives(field: str, value: int) -> None:
    with pytest.raises(ValidationError):
        AgentDefinition.model_validate({"name": "a", field: value})


def test_unknown_fields_and_duplicate_tools_are_rejected() -> None:
    with pytest.raises(ValidationError):
        AgentDefinition.model_validate({"name": "a", "extends": "base"})
    with pytest.raises(ValidationError):
        AgentDefinition(name="a", tools=("echo", "echo"))


def test_defaults_fill_only_unset_fields() -> None:
    defaults = AgentDefaults(model="auxiliary", tools=("echo",))
    assert AgentDefinition(name="a").with_defaults(defaults).model_dump(include={"model", "tools"}) == {
        "model": "auxiliary",
        "tools": ("echo",),
    }
    explicit = AgentDefinition(name="a", model="anthropic:claude-sonnet-4-5", tools=()).with_defaults(defaults)
    assert (explicit.model, explicit.tools) == ("anthropic:claude-sonnet-4-5", ())


def test_markdown_frontmatter_and_body(tmp_path: Path) -> None:
    path = tmp_path / "reviewer.md"
    path.write_text(
        "---\nname: reviewer\ndescription: Review changes\nmodel: auxiliary\n"
        "model_settings: {temperature: 0.2}\ntools: [task_status]\nmax_turns: 30\n---\n\n你负责审查实现。\n",
        encoding="utf-8",
    )
    definition = load_agent_definition(path)
    assert definition.name == "reviewer"
    assert definition.model == "auxiliary"
    assert definition.model_settings == {"temperature": 0.2}
    assert definition.tools == ("task_status",)
    assert definition.max_turns == 30
    assert definition.prompt == "你负责审查实现。"


@pytest.mark.parametrize(
    ("text", "message"),
    [
        ("no frontmatter", "missing YAML frontmatter"),
        ("---\n- a list\n---\nbody", "frontmatter must be a mapping"),
        ("---\nname: [a\n---\nbody", "invalid YAML frontmatter: "),
        ("---\nname: a\nprompt: inline\n---\nbody", "the prompt is the Markdown body"),
    ],
)
def test_markdown_rejects_invalid_files(tmp_path: Path, text: str, message: str) -> None:
    path = tmp_path / "agent.md"
    path.write_text(text, encoding="utf-8")
    with pytest.raises(ValueError, match=f"^{re.escape(f'{path}: {message}')}") as exc_info:
        load_agent_definition(path)
    assert exc_info.value.__cause__ is not None


def test_agent_defaults_rejects_empty_and_duplicate_tools() -> None:
    with pytest.raises(ValidationError):
        AgentDefaults(tools=("bash", "bash"))
    with pytest.raises(ValidationError):
        AgentDefaults(tools=("",))
    with pytest.raises(ValidationError):
        AgentDefaults(allowed_skills=("review", "review"))


@pytest.mark.parametrize(
    ("host_field", "value"),
    [
        ("harness", "native"),
        ("boundary", "workspace"),
        ("grants", ()),
        ("delegable", True),
    ],
)
def test_agent_spec_rejects_all_host_fields(host_field: str, value: object) -> None:
    with pytest.raises(ValidationError):
        AgentSpec.model_validate({"name": "pure", host_field: value})


def test_agent_spec_defaults_loader_and_conversion(tmp_path: Path) -> None:
    defaults = AgentDefaults(model="primary", tools=("read",), allowed_skills=("commit-message",))
    spec = AgentSpec(name="pure", fast=True).with_defaults(defaults)
    assert spec.model == "primary"
    assert spec.tools == ("read",)
    assert spec.allowed_skills == ("commit-message",)
    assert spec.fast is True

    path = tmp_path / "planner.md"
    path.write_text(
        "---\nname: planner\ndescription: Plan tasks\nmodel: primary\nfast: true\n"
        "tools: [read, grep]\nallowed_skills: [plan-review]\nmax_turns: 12\n---\n\n规划任务。\n",
        encoding="utf-8",
    )
    loaded = load_agent_spec(path)
    assert loaded.name == "planner"
    assert loaded.fast is True
    assert loaded.allowed_skills == ("plan-review",)
    assert loaded.prompt == "规划任务。"

    bad_path = tmp_path / "hosty.md"
    bad_path.write_text("---\nname: hosty\nharness: native\n---\n\nbody\n", encoding="utf-8")
    with pytest.raises(ValueError, match="Extra inputs are not permitted"):
        load_agent_spec(bad_path)

    pure = AgentDefinition(name="coder", harness="native", boundary="full", tools=("read",)).to_spec()
    assert type(pure) is AgentSpec
    assert pure.name == "coder" and pure.tools == ("read",)
