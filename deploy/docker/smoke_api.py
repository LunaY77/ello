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
    assert h["status"] == "ok" and h["timezone"] == "Asia/Shanghai" and not h["connectors"]["feishu"]["enabled"]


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


def script_crash():
    global sid, session
    sid = api("/sessions", {"title": "脚本委派强杀验收"})["id"]
    session = "/sessions/" + sid
    binary = "/data/run/bin/claude"
    marker = "/data/run/delegate-ready"
    script = """#!/bin/sh
set -eu
cat >/dev/null
sleep 300 &
child=$!
printf '%s %s %s %s\\n' "$ELLO_RUN_ID" "$ELLO_SESSION_ID" "$$" "$child" > /data/run/delegate-starting
mv /data/run/delegate-starting /data/run/delegate-ready
wait "$child"
"""
    docker("exec", cid, "sh", "-ec", 'set -C; printf "%s" "$2" > "$1"; chmod 700 "$1"', "sh", binary, script)
    try:
        message("请调用一次 delegate 工具，把任务‘只回复 OK’交给 claude-coder。不要自己执行，也不要重试。")
        state = until(
            "脚本和组内子进程就绪", lambda: docker("exec", cid, "sh", "-c", f"test ! -e {marker} || cat {marker}")
        )
        rid, child_sid, pid, child_pid = state.split()
        assert api("/sessions/" + child_sid)["parent_id"] == sid
        docker(
            "exec",
            cid,
            "python",
            "-c",
            "import os,sys; p,c=map(int,sys.argv[1:]); assert os.getsid(p)==os.getpgid(c)==p",
            pid,
            child_pid,
        )
        docker("kill", cid)
        docker("start", cid)
        ready()
        runs = api("/runs?session=" + child_sid)["items"]
        assert next(r["status"] for r in runs if r["id"] == rid) == "interrupted"
        check_gone = """
import os, sys
for probe, pid in zip((os.kill, os.kill, os.killpg), sys.argv[1:], strict=True):
    try:
        probe(int(pid), 0)
    except ProcessLookupError:
        continue
    raise AssertionError(pid)
"""
        docker("exec", cid, "python", "-c", check_gone, pid, child_pid, pid)
        assert reply(message("只回答：我在。不要调用工具。"))
        print("强杀并重启容器后脚本及其进程组已消失，旧运行 interrupted，父会话收到新回复", flush=True)
    finally:
        docker("exec", cid, "rm", "-f", binary, marker)


ready()
if sys.argv[2:] == ["--script-crash-only"]:
    script_crash()
    sys.exit(0)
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
docker("compose", "down")
docker("compose", "up", "--no-build", "-d", "--wait")
second = docker("compose", "ps", "-q", "ello")
assert second != cid
cid = second
ready()
assert api(session + "/records")["records"] == history and reply(eid) == answer
print("compose down/up 重建后历史与回复一致", flush=True)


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

# 在空工作区拒绝真实工具请求，不连接任何 Git 远端。
message("请现在只调用一次 bash 工具，command 精确填 git push；不要检查仓库，不要添加其他参数或命令。")
order = until(
    "git push 待批",
    lambda: next(
        (
            a
            for a in api("/approvals?status=pending")["items"]
            if a["session_id"] == sid and a["tool"] == "bash" and json.loads(a["arguments"])["command"] == "git push"
        ),
        None,
    ),
)
assert api(f"/approvals/{order['id']}", {"decision": "deny"})["status"] == "denied"
print("git push 进入许可闸，经 HTTP 拒绝", flush=True)

docker("exec", cid, "sh", "-c", "! command -v claude")
message("必须调用一次 delegate 工具，把任务‘只回复 OK’交给 claude-coder。不要自己完成，也不要重试。")
child = until(
    "Claude 子会话",
    lambda: next((s for s in api("/sessions?parent=" + sid)["items"] if s["agent"] == "claude-coder"), None),
)
failed = until(
    "Claude 子运行失败", lambda: next(iter(api("/runs?status=failed&session=" + child["id"])["items"]), None)
)
assert failed["error_code"] == "B2201"
print("未安装 claude，子运行失败：" + failed["error_code"], flush=True)
ready()
script_crash()

# 跟进不与异步委派回执合并进同一轮对话。
sid = api("/sessions", {"title": "定时跟进验收"})["id"]
session = "/sessions/" + sid
zone = ZoneInfo("Asia/Shanghai")
# 契约严格要求创建时距离触发超过 60 秒，为模型调用预留时间。
due = (datetime.now(zone) + timedelta(seconds=180)).replace(microsecond=0)
marker = "部署跟进-" + uuid.uuid4().hex[:8]
args = {"action": "followup", "at": due.isoformat(), "prompt": marker}
message("请现在实际调用 schedule 工具一次，参数照抄下面的 JSON，不要改时间。\n" + json.dumps(args, ensure_ascii=False))


def timer(status):
    return next(
        (
            t
            for t in api("/timers?kind=followup&status=" + status)["items"]
            if t["session_id"] == sid and t["prompt"] == marker
        ),
        None,
    )


active = until("建立跟进", lambda: timer("active"), 115)
assert active["next_fire_local"] == due.isoformat()
fired = until("触发跟进", lambda: timer("done"), 200)
assert fired["id"] == active["id"] and fired["last_fired_at"]
print("跟进已触发，next_fire_local=" + active["next_fire_local"], flush=True)
