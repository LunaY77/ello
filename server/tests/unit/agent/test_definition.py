"""AgentDefinition 的校验、默认值补全与 Markdown 加载。"""

import re
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_server.agent import AgentDefaults, AgentDefinition, load_agent_definition


def test_limits_default_to_unlimited() -> None:
    definition = AgentDefinition(name="a")
    assert definition.max_turns == -1
    assert definition.max_runtime == -1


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
    "text",
    [
        "no frontmatter",
        "---\n- a list\n---\nbody",
        "---\nname: a\nprompt: inline\n---\nbody",
        "---\nname: [unclosed\n---\nbody",
    ],
)
def test_markdown_rejects_invalid_files(tmp_path: Path, text: str) -> None:
    path = tmp_path / "agent.md"
    path.write_text(text, encoding="utf-8")
    with pytest.raises(ValueError, match=re.escape(str(path))):
        load_agent_definition(path)


def test_yaml_syntax_error_names_the_file(tmp_path: Path) -> None:
    path = tmp_path / "bad.md"
    path.write_text("---\nname: a\ntools: [read\n---\nbody", encoding="utf-8")
    with pytest.raises(ValueError, match=f"^{re.escape(str(path))}: invalid YAML: "):
        load_agent_definition(path)
