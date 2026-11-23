#!/usr/bin/env bash
# 只在新卷和随机回环端口运行；不复用生产容器、配置或渠道。
set -euo pipefail
cd "$(dirname "$0")"
: "${MAGPIE_KEY:?请从环境传入网关 key}"
export GATEWAY_URL="${GATEWAY_URL:-http://host.docker.internal:3425/v1}"
export MODEL="${MODEL:-fastai-deepseek/deepseek-v4.1-flash}"
image=${IMAGE:-ello:local}
docker image inspect --format '镜像 {{.Size}} 字节' "$image"
volume=$(docker volume create)
cid=
cleanup() {
    if [[ -n "$cid" ]]; then docker rm -f "$cid" >/dev/null; fi
    docker volume rm "$volume" >/dev/null
}
trap cleanup EXIT
trap 'exit 130' INT TERM
ELLO_API_TOKEN=$(python3 -I -c 'import secrets; print(secrets.token_urlsafe(32))')
export ELLO_API_TOKEN
# 样例只含公开设置。验证渠道为空再启动，不向配置文件写认证信息。
docker run --rm -i -v "$volume:/data" -e GATEWAY_URL -e MODEL --entrypoint python "$image" -c '
import json, os, sys, tomllib
from pathlib import Path
text = sys.stdin.read().replace("\"http://host.docker.internal:3425/v1\"", json.dumps(os.environ["GATEWAY_URL"])).replace("\"fastai-deepseek/deepseek-v4.1-flash\"", json.dumps(os.environ["MODEL"]))
text += "\n[memory]\nenabled = false\n[timers]\npoll_seconds = 1\n"
assert not tomllib.loads(text).get("channels")
os.umask(0o077)
Path("/data/config.toml").write_text(text)
' < config.example.toml
cid=$(docker create --init --add-host host.docker.internal:host-gateway -v "$volume:/data" \
    -p 127.0.0.1::8765 -e MAGPIE_KEY -e ELLO_API_TOKEN "$image")
docker start "$cid" >/dev/null
python3 -I smoke_api.py "$cid"
# 在同一临时卷上实测轮转；先停服务，仅让一个进程写日志。
docker stop -t 40 "$cid" >/dev/null
docker run --rm -i -v "$volume:/data" --entrypoint python "$image" - <<'PY'
import os, shutil, tempfile
from pathlib import Path
from loguru import logger
from ello.observability import configure_logging
from ello.timezone import owner_zone

log = Path('/data/logs/ello.log')
logger.enable('ello')
configure_logging(log)
os.environ.pop('TZ', None)
with tempfile.TemporaryDirectory() as d:
    etc = Path(d)
    shutil.copyfile('/usr/share/zoneinfo/Asia/Shanghai', etc / 'localtime')
    assert owner_zone('', etc).key == 'Asia/Shanghai'
    (etc / 'localtime').unlink()
    assert owner_zone('', etc).key == 'UTC'
logger.remove()
assert '无法识别系统时区' in log.read_text()
# 合成的压力日志不刷验收终端；实际 sink、轮转阈值和压缩策略不变。
with open(os.devnull, 'w') as sink:
    from contextlib import redirect_stdout
    with redirect_stdout(sink):
        configure_logging(log)
        for _ in range(110):
            logger.info('x' * 100000)
        logger.remove()
assert any(log.parent.glob('ello.*.log.gz')) and log.stat().st_size < 10000000
print('普通 localtime、缺失时 UTC 告警和卷内压缩轮转均正常')
PY
