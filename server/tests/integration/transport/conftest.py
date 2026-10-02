"""进程内 Server：真实 Engine、ProtocolServer 与 TransportServer，Unix socket 放在短路径的临时目录下。"""

import shutil
import tempfile
from collections.abc import AsyncIterator, Callable
from dataclasses import dataclass
from pathlib import Path

import pytest

from ello_server.devtools.scenarios import Rig, rig
from ello_server.transport import TransportServer
from tests.protocol_client import ProtocolClient
from tests.unit.protocol.conftest import Models


@dataclass
class Served:
    rig: Rig
    transport: TransportServer
    socket: Path

    async def client(self, *, handshake: bool = True) -> ProtocolClient:
        return await ProtocolClient.unix(self.socket, handshake=handshake)


@pytest.fixture
def models() -> Models:
    return Models()


@pytest.fixture
def short_dir() -> AsyncIterator[Path] | object:
    # pytest 的 tmp_path 可能超过 Unix socket 路径 103 字节的上限。
    path = Path(tempfile.mkdtemp(dir="/tmp", prefix="ello-t-"))
    path.chmod(0o700)
    yield path
    shutil.rmtree(path, ignore_errors=True)


@pytest.fixture
def serve(tmp_path: Path, short_dir: Path, models: Models) -> Callable[..., object]:
    def factory(**options: float):  # noqa: ANN202
        return _served(tmp_path, short_dir, models, **options)

    return factory


@pytest.fixture
async def served(serve: Callable[..., object]) -> AsyncIterator[Served]:
    async with serve() as built:  # type: ignore[attr-defined]
        yield built


from contextlib import asynccontextmanager  # noqa: E402


@asynccontextmanager
async def _served(tmp_path: Path, short_dir: Path, models: Models, **options: float) -> AsyncIterator[Served]:
    async with rig(tmp_path, models) as built:
        transport = TransportServer(built.server, **options)
        socket = short_dir / "daemon.sock"
        await transport.listen_unix(socket)
        try:
            yield Served(built, transport, socket)
        finally:
            await transport.aclose()
