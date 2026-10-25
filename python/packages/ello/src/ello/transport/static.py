"""远端监听上与 WebSocket 端点同源提供 App 的 Web 构建产物。"""

import mimetypes
from pathlib import Path

from websockets.datastructures import Headers
from websockets.http11 import Request, Response

WS_PATH = "/ws"
"""远端 WebSocket 端点的固定路径（App 的 Web 版按同源 `/ws` 连接）。"""

_IMMUTABLE = "public, max-age=31536000, immutable"
_TYPES = {
    ".js": "text/javascript",
    ".mjs": "text/javascript",
    ".css": "text/css",
    ".svg": "image/svg+xml",
    ".wasm": "application/wasm",
}


def route(root: Path | None, request: Request) -> Response | None:
    """远端监听的请求路由：`/ws` 上的 WebSocket 升级返回 None（继续握手）；其他路径的升级请求 404；
    其余 GET 在给出 root 时提供静态文件，否则 404。"""
    path = request.path.split("?", 1)[0]
    upgrade = request.headers.get("Upgrade", "").lower() == "websocket"
    if upgrade:
        return None if path == WS_PATH else _response(404, b"Not found", "text/plain; charset=utf-8", "no-store")
    if root is None:
        return _response(404, b"Not found", "text/plain; charset=utf-8", "no-store")
    return static_response(root, request)


def static_response(root: Path, request: Request) -> Response:
    """从 root 读取请求路径对应的文件。

    `/assets/` 下带内容哈希的文件长期缓存；其他路径（含 hash 路由的 `/`）返回 `index.html` 且不缓存。
    路径离开 root（`..`、符号链接）时返回 404。
    """
    relative = request.path.split("?", 1)[0].lstrip("/")
    target = (root / relative).resolve() if relative else root / "index.html"
    base = root.resolve()
    if not target.is_relative_to(base) or not target.is_file():
        # 没有扩展名的路径按前端路由处理；带扩展名的缺失文件是 404。
        if Path(relative).suffix:
            return _response(404, b"Not found", "text/plain; charset=utf-8", "no-store")
        target = base / "index.html"
        if not target.is_file():
            return _response(404, b"Not found", "text/plain; charset=utf-8", "no-store")
    content_type = _TYPES.get(target.suffix) or mimetypes.guess_type(target.name)[0] or "application/octet-stream"
    if content_type.startswith("text/") or content_type in ("application/json", "text/javascript"):
        content_type += "; charset=utf-8"
    cache = _IMMUTABLE if relative.startswith("assets/") else "no-cache"
    return _response(200, target.read_bytes(), content_type, cache)


def _response(status: int, body: bytes, content_type: str, cache: str) -> Response:
    headers = Headers(
        {
            "Content-Type": content_type,
            "Content-Length": str(len(body)),
            "Cache-Control": cache,
            "X-Content-Type-Options": "nosniff",
            "Referrer-Policy": "no-referrer",
        }
    )
    return Response(status, "OK" if status == 200 else "Not Found", headers, body)
