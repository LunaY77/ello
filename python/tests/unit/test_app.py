import pytest

from ello import __version__, app


def test_version_exits_zero(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.setattr("sys.argv", ["ello-server", "--version"])
    with pytest.raises(SystemExit) as exc:
        app.main()
    assert exc.value.code == 0 and capsys.readouterr().out == f"ello-server {__version__}\n"


def test_unknown_command_prints_usage(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.setattr("sys.argv", ["ello-server", "bogus"])
    with pytest.raises(SystemExit) as exc:
        app.main()
    assert exc.value.code == 2 and "usage: ello-server serve|daemon" in capsys.readouterr().err
