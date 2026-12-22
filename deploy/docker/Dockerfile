# syntax=docker/dockerfile:1

FROM golang:1.25-bookworm AS build
ARG ELLO_VERSION=0.1.0
WORKDIR /src

# 先复制模块声明以最大化 Go 依赖层缓存
COPY go.work ./
COPY server/go.mod server/go.sum ./server/
COPY cli/go.mod cli/go.sum ./cli/
RUN cd /src/server && go mod download \
    && cd /src/cli && go mod download

COPY idl/ ./idl/
COPY server/ ./server/
COPY cli/ ./cli/

# 编译静态 Go 二进制（CGO_ENABLED=0，-trimpath，禁用 UPX）
RUN cd /src/server \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.Version=${ELLO_VERSION}" -o /out/ello-server ./cmd/ello-server \
    && cd /src/cli \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/LunaY77/ello/cli/internal/commands.Version=${ELLO_VERSION}" -o /out/ello ./cmd/ello

FROM debian:bookworm-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        bash ca-certificates curl git ripgrep tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 ello \
    && useradd --uid 10001 --gid ello --create-home ello \
    && install -d -m 0700 -o ello -g ello /data

COPY --from=build /out/ello-server /usr/local/bin/ello-server
COPY --from=build /out/ello /usr/local/bin/ello

ENV ELLO_HOME=/data ELLO_DATA_DIR=/data
USER ello:ello
WORKDIR /data
VOLUME ["/data"]
EXPOSE 18421
ENTRYPOINT ["ello-server", "serve"]
