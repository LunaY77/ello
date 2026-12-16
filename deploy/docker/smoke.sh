#!/usr/bin/env bash
# 只在新卷和随机回环端口运行；不复用生产容器、配置或渠道。
set -euo pipefail
cd "$(dirname "$0")"

image="${IMAGE:-ello:local}"
docker image inspect --format '镜像 {{.Size}} 字节' "$image"

project_suffix="$(node -e "const { randomBytes } = require('node:crypto'); process.stdout.write(randomBytes(6).toString('hex'));")"
export COMPOSE_PROJECT_NAME="ello-smoke-${project_suffix}"
export COMPOSE_FILE="compose.yaml:compose.smoke.yaml"
trap 'docker compose down -v' EXIT
trap 'exit 130' INT TERM

ELLO_API_TOKEN="$(node -e "const { randomBytes } = require('node:crypto'); process.stdout.write(randomBytes(32).toString('base64url'));")"
export ELLO_API_TOKEN

# 仅向临时卷写入公开示例配置，不向 config.yaml 写入任何密钥。
docker compose run --rm --no-deps -T --entrypoint sh ello -ec \
  'umask 077; set -C; cat > /data/config.yaml' < config.example.yaml

docker compose up --no-build -d --wait --wait-timeout 55
cid="$(docker compose ps -q ello)"
node ./smoke_api.mjs "$cid"

# 停机后执行离线 goose 迁移与外键完整性自检。
docker compose stop ello
docker compose run --rm --no-deps -T --entrypoint ello-server ello \
  --config /data/config.yaml --data-dir /data db migrate --json
