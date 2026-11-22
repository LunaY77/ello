"""只允许用户配置选择模型来源。"""

from pathlib import Path

import pytest

from ello.config import ElloConfig


@pytest.mark.parametrize("key", ["primary_model", "auxiliary_model"])
def test_removed_role_gives_replacement(tmp_path: Path, key: str):
    path = tmp_path / "config.toml"
    path.write_text(f'{key}="m"')
    with pytest.raises(ValueError, match=r"models.roles") as exc:
        ElloConfig.load(path)
    assert str(exc.value).startswith(str(path))
