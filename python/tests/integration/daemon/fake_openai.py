"""线程内的假 OpenAI chat completions 服务：按脚本流式返回文本或工具调用，可以挂起某次请求。"""

import json
import threading
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any


@dataclass
class Reply:
    """一次回复：文本，或一个工具调用；hold 为真时先挂起，直到 release()。"""

    text: str = "ok"
    tool: tuple[str, dict[str, Any]] | None = None
    hold: bool = False


@dataclass
class FakeOpenAI:
    """脚本按请求顺序取用；用完后一律回答 ok。"""

    script: list[Reply] = field(default_factory=list)
    requests: list[dict[str, Any]] = field(default_factory=list)
    held: threading.Event = field(default_factory=threading.Event)
    _release: threading.Event = field(default_factory=threading.Event)
    port: int = 0

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}/v1"

    def release(self) -> None:
        self._release.set()

    def next(self, body: dict[str, Any]) -> Reply:
        self.requests.append(body)
        return self.script.pop(0) if self.script else Reply()

    def config(self) -> str:
        """只含一个指向本服务的 openai/chat 档案的用户配置。"""
        return (
            'primary_model = "fake"\n\n[models.fake]\nprotocol = "openai"\nendpoint = "chat"\n'
            f'api_model = "fake-model"\nbase_url = "{self.base_url}"\napi_key = "sk-test"\n'
        )


def _chunks(reply: Reply) -> Iterator[dict[str, Any]]:
    base = {"id": "chatcmpl-1", "object": "chat.completion.chunk", "created": 0, "model": "fake-model"}
    if reply.tool is None:
        yield {
            **base,
            "choices": [{"index": 0, "delta": {"role": "assistant", "content": reply.text}, "finish_reason": None}],
        }
        finish = "stop"
    else:
        name, args = reply.tool
        call = {
            "index": 0,
            "id": "call-1",
            "type": "function",
            "function": {"name": name, "arguments": json.dumps(args)},
        }
        yield {
            **base,
            "choices": [{"index": 0, "delta": {"role": "assistant", "tool_calls": [call]}, "finish_reason": None}],
        }
        finish = "tool_calls"
    yield {
        **base,
        "choices": [{"index": 0, "delta": {}, "finish_reason": finish}],
        "usage": {"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12},
    }


@contextmanager
def fake_openai() -> Iterator[FakeOpenAI]:
    fake = FakeOpenAI()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: object) -> None:
            pass

        def do_POST(self) -> None:
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            reply = fake.next(body)
            if reply.hold:
                fake.held.set()
                fake._release.wait(60)
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            try:
                for chunk in _chunks(reply):
                    self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
                self.wfile.write(b"data: [DONE]\n\n")
                self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError):
                pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    fake.port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield fake
    finally:
        fake.release()
        server.shutdown()
        server.server_close()
