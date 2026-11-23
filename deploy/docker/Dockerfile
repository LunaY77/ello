FROM python:3.12-slim-bookworm AS build
WORKDIR /src
RUN pip install --no-cache-dir uv==0.11.16
ENV UV_PROJECT_ENVIRONMENT=/opt/venv UV_PYTHON_DOWNLOADS=never
COPY python/ ./
RUN uv sync --locked --no-dev --no-editable --python /usr/local/bin/python

FROM python:3.12-slim-bookworm
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash curl git tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 ello && useradd --uid 10001 --gid ello --create-home ello \
    && install -d -m 0700 -o ello -g ello /data
# rg 由锁定的 ripgrep-bin 随虚拟环境安装，不重复装系统包。
COPY --from=build /opt/venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH" ELLO_HOME=/data PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
USER ello:ello
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8765
ENTRYPOINT ["ello", "serve"]
