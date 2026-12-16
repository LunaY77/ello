.PHONY: check go-check client-check storybook-check magpie-check openapi build app-smoke app-go-e2e app-live app-desktop langfuse-up langfuse-down

check: go-check client-check magpie-check

magpie-check:
	cd integrations/magpie && node --test

# Go 控制面与独立 CLI 检查：边界门禁、双模块 lint、格式化检查与全量单测
go-check:
	bash server/script/check_parity.sh
	cd cli && golangci-lint run ./...
	cd server && golangci-lint run ./...
	cd cli && CGO_ENABLED=0 go test -count=1 ./...
	cd server && CGO_ENABLED=0 go test -count=1 ./...

# 从 top-level idl/ 生成 Go router/model、规范 docs/openapi.json 与独立 cli/internal/api 客户端
openapi:
	bash server/script/gen_idl.sh

# 编译三二进制产物（ello-server、ello、ello-node；CGO_ENABLED=0，禁用 UPX）
build:
	bash server/script/build.sh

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

# Web 版对着 scripts/fake-backend.ts 的冒烟测试（Playwright Chromium）；不调用模型，不纳入 make check
app-smoke:
	pnpm --dir client --filter @ello/app e2e

# Web 版对着编译版 Go ello-server 的全栈 Playwright E2E；零外部模型费用，不纳入 make check
app-go-e2e:
	pnpm --dir client --filter @ello/app exec playwright test --config playwright.go-server.config.ts

# Web 版对着编译版 Go ello-server 的真模型端到端测试：临时 ELLO_HOME、不读写 ~/.ello，不纳入 make check。
# 端口缺省 4198 和 18798，同时跑几份时用 ELLO_LIVE_APP_PORT、ELLO_LIVE_SHELL_PORT 换掉。
# 需要 ELLO_LIVE_API_KEY；模型服务可用 ELLO_LIVE_BASE_URL、ELLO_LIVE_MODEL 改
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
