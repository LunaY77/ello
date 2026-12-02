.PHONY: check python-check client-check storybook-check magpie-check openapi test-live app-smoke app-live app-desktop langfuse-up langfuse-down

check: python-check client-check magpie-check

magpie-check:
	cd integrations/magpie && node --test

# lint、格式、pyright、pytest
python-check:
	cd python && uv run check

# 导出控制面 OpenAPI 3.1 Schema 到 docs/openapi.json
openapi:
	cd python && uv run python scripts/export_openapi.py

# TypeScript 类型检查、ESLint 与 Prettier、单元测试、Electron 壳层与 App 的构建
client-check:
	pnpm --dir client typecheck
	pnpm --dir client lint
	pnpm --dir client test
	pnpm --dir client --filter @ello/desktop-electron build
	pnpm --dir client --filter @ello/app build

# 构建 Storybook 并对全部 story 的 light/dark 渲染与 a11y 执行自动巡检；不纳入 make check
storybook-check:
	pnpm --dir client --filter @ello/app build-storybook
	pnpm --dir client --filter @ello/app verify-storybook

# 调用测试配置中的真实模型（推荐经 scripts/run-live.sh python 加载 .env.live 运行）
test-live:
	cd python && uv run test-live

# Web 版对着 scripts/fake-backend.ts 的冒烟测试（Playwright Chromium）；不调用模型，不纳入 make check
app-smoke:
	pnpm --dir client --filter @ello/app e2e

# Web 版对着真外壳的端到端测试：临时 ELLO_HOME 里起 ello serve，调用真实模型；不读写 ~/.ello，不纳入 make check。
# 端口缺省 4198 和 18798，同时跑几份时用 ELLO_LIVE_APP_PORT、ELLO_LIVE_SHELL_PORT 换掉。
# 需要 ELLO_LIVE_API_KEY；模型服务缺省是本机网关，可用 ELLO_LIVE_BASE_URL、ELLO_LIVE_MODEL 改
app-live:
	pnpm --dir client --filter @ello/app e2e:live

# Electron 桌面壳层开发与构建（本地一键启动可运行 pnpm --dir client desktop:dev）；不纳入 make check
app-desktop:
	pnpm --dir client --filter @ello/desktop-electron build
	pnpm --dir client --filter @ello/app build

# 启动本地 Langfuse v4（仅暴露 127.0.0.1:3000，供本地开发追踪）
langfuse-up:
	docker compose -f deploy/docker/compose.langfuse.yaml up -d

# 停止本地 Langfuse v4 容器（保留本地数据卷）
langfuse-down:
	docker compose -f deploy/docker/compose.langfuse.yaml down
