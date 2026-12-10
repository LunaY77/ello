"""全部测试共用的 fixture：启用库日志、以 bundled rg 构造的工具 PATH。"""

import asyncio
import faulthandler
import gc
import os
import threading
from collections.abc import Generator, Iterator
from time import monotonic

import pytest
from loguru import logger

from ello_agent.environment import link_bundled_tools
from tests.runtime_helpers import make_test_runtime, mount_test_runtime

__all__ = ["make_test_runtime", "mount_test_runtime"]


@pytest.hookimpl(wrapper=True)
def pytest_runtest_protocol(item: pytest.Item) -> Generator[None, object, object]:
    """在 faulthandler 打印线程栈并退出之前，补上用例名和未结束的异步任务栈。"""
    timeout = float(item.config.getini("faulthandler_timeout"))
    if timeout <= 0:
        return (yield)

    # 用例内的 stderr 可能已被 pytest 捕获；硬退出不会回放捕获的内容。
    with os.fdopen(os.dup(2), "w") as stream:
        finished = threading.Event()
        deadline = monotonic() + timeout

        def dump_tasks() -> None:
            try:
                print(f"用例即将超时：{item.nodeid}", file=stream, flush=True)
                for task in gc.get_objects():
                    if issubclass(type(task), asyncio.Task) and not task.done():
                        task.print_stack(file=stream)
                stream.flush()
            finally:
                # pytest 在断言失败时会撤掉原生超时；夹具清理仍共用原期限。
                if not finished.wait(deadline - monotonic()):
                    faulthandler.dump_traceback(file=stream)
                    os._exit(1)

        timer = threading.Timer(timeout * 0.9, dump_tasks)
        timer.daemon = True
        timer.start()
        try:
            return (yield)
        finally:
            finished.set()
            timer.cancel()
            timer.join()


@pytest.fixture(autouse=True)
def _enable_library_logging() -> Iterator[None]:
    """库在 import 时禁用自己的日志（只有装配根启用）；测试中启用，以便捕获 warning。"""
    for name in ("ello_agent", "ello"):
        logger.enable(name)
    yield


@pytest.fixture(scope="session")
def tool_env(tmp_path_factory: pytest.TempPathFactory) -> dict[str, str]:
    """只含系统目录与 bundled rg 链接的 PATH：工具测试的结果不受开发者 shell 的 PATH 影响。"""
    bin_dir = link_bundled_tools(tmp_path_factory.mktemp("run") / "bin")
    return {"PATH": f"/usr/bin:/bin:{bin_dir}", "HOME": str(tmp_path_factory.mktemp("home"))}
