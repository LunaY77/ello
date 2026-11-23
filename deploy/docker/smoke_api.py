"""在 smoke.sh 新建的容器上验收 API、数据卷和进程生命周期。"""

import json
import os
import subprocess
import sys
import time
import uuid
from datetime import datetime, timedelta
from urllib.error import URLError
from urllib.request import ProxyHandler, Request, build_opener
from zoneinfo import ZoneInfo

cid = sys.argv[1]
headers = {"Authorization": "Bearer " + os.environ["ELLO_API_TOKEN"]}
http = build_opener(ProxyHandler({}))


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=55).strip()


def api(path, data=None):
    # 请求报文中只有测试消息；凭据通过 stdin 给 curl，不出现在命令行。
    args = ["curl", "-qfsS", "--noproxy", "*", "--max-time", "6", "-H", "@-"]
    if data is not None:
        args += ["-H", "Content-Type: application/json", "--data-binary", json.dumps(data)]
    output = subprocess.check_output(
        args + [base + path], text=True, input="Authorization: " + headers["Authorization"] + "\n"
    )
    return json.loads(output)


def until(label, probe, seconds=100):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if value := probe():
            return value
        time.sleep(0.5)
    raise RuntimeError(label + "超时")


def ready():
    global base
    address = docker("port", cid, "8765/tcp")
    assert address.startswith("127.0.0.1:")
    base = "http://" + address + "/v1"

    def health():
        try:
            with http.open(Request(base + "/health", headers=headers), timeout=3) as r:
                return json.load(r)
        except (OSError, URLError):
            return None

    h = until("健康检查", health, 45)
    assert h["status"] == "ok" and h["timezone"] == "Asia/Shanghai" and not h["channels"]["feishu"]["enabled"]


def message(text):
    return api(session + "/messages", {"text": text, "client_id": str(uuid.uuid4())})["event_id"]


def settled(eid):
    def check():
        event = api(f"/events/{eid}")
        return event if event["status"] in ("done", "failed") else None

    return until(f"事件 {eid} 落定", check)


def reply(eid):
    event = settled(eid)
    assert event["status"] == "done", event["error"]
    return next(
        item["text"]
        for item in api(session + "/outbox")["items"]
        if item["kind"] == "reply" and item["run_id"] == event["run_id"] and item["text"].strip()
    )


def streaming(text, crash=False):
    # 先订阅，再发消息。收到模型可见文本的第一个增量才允许 SIGKILL。
    deadline = time.monotonic() + 100
    with http.open(Request(base + session + "/stream", headers=headers), timeout=20) as stream:
        eid = message(text)
        rid = None
        for line in stream:
            if time.monotonic() > deadline:
                break
            if not line.startswith(b"data: "):
                continue
            frame = json.loads(line[6:])
            if frame["event"] == "delta" and frame["text"]:
                rid = frame["run_id"]
                if crash:
                    docker("kill", cid)
                    return eid, rid
            if frame["event"] == "end":
                assert frame["run_id"] == rid, "未见同一运行的 delta"
                return eid, rid
    raise RuntimeError("未收到预期的逐字流")


ready()
assert docker("exec", cid, "id", "-u") == "10001"
assert docker("exec", cid, "stat", "-c", "%a", "/data/run/api.token") == "600"
docker(
    "exec", cid, "sh", "-ec", "test -s /data/logs/ello.log; git --version; bash --version; curl --version; rg --version"
)
assert "准备监听" in docker("logs", cid)
print("健康、时区、飞书关闭、非 root、token 权限、卷与标准输出日志均正常", flush=True)
sid = api("/sessions", {"title": "部署验收"})["id"]
session = "/sessions/" + sid
eid, _ = streaming("请只用一句话介绍春天，不使用工具。")
answer = reply(eid)
history = api(session + "/records")["records"]
assert any(r["data"].get("item", {}).get("role") == "assistant" for r in history)
print("已收到 delta、end 和最终回复", flush=True)
begin = time.monotonic()
docker("stop", "-t", "40", cid)
code = docker("inspect", "-f", "{{.State.ExitCode}}", cid)
print(f"SIGTERM: {code=}，用时 {time.monotonic() - begin:.2f} 秒", flush=True)
assert code == "0"
docker("start", cid)
ready()
assert api(session + "/records")["records"] == history and reply(eid) == answer
print("重启后历史与回复一致", flush=True)


def identity():
    return json.loads(docker("exec", cid, "cat", "/data/run/serve.lock"))


old = identity()
eid, rid = streaming("不用工具，直接写一篇八百字的春游记，分六段描写不同景色。", crash=True)
assert docker("inspect", "-f", "{{.State.ExitCode}}", cid) == "137"
docker("start", cid)
ready()
new = identity()
assert old["instance_id"] != new["instance_id"] and old["started_at"] != new["started_at"]
terminal = settled(eid)
old_status = next(r["status"] for r in api("/runs?session=" + sid)["items"] if r["id"] == rid)
assert old_status in ("interrupted", "failed"), "未在运行中打断，请重试"
assert reply(message("只回答：我在。不要使用工具。"))
print(
    f"SIGKILL: PID {old['pid']} → {new['pid']}，旧运行 {old_status}，事件 {terminal['status']}，同会话新消息收到回复",
    flush=True,
)

zone = ZoneInfo("Asia/Shanghai")
# 契约严格要求创建时距离触发超过 60 秒，为模型调用预留时间。
due = (datetime.now(zone) + timedelta(seconds=90)).replace(microsecond=0)
marker = "部署跟进-" + uuid.uuid4().hex[:8]
message(f"现在调用 schedule 创建一个 followup，at 精确填 {due.isoformat()}，prompt 精确填 {marker}。")


def timer(status):
    return next(
        (
            t
            for t in api("/timers?kind=followup&status=" + status)["items"]
            if t["session_id"] == sid and t["prompt"] == marker
        ),
        None,
    )


active = until("建立跟进", lambda: timer("active"), 60)
assert active["next_fire_local"] == due.isoformat()
fired = until("触发跟进", lambda: timer("done"), 120)
assert fired["id"] == active["id"] and fired["last_fired_at"]
print("跟进已触发，next_fire_local=" + active["next_fire_local"], flush=True)
