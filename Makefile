.PHONY: check pre-pr pre-pr-go pre-pr-client go-check client-check storybook-check magpie-check openapi build app-go-e2e app-desktop langfuse-up langfuse-down

check: go-check client-check magpie-check

# 提单前高信噪比聚合预检：
# - 本机原生全并发满速执行：Go 代码格式整理、IDL/OpenAPI 与 TS 客户端契约零漂移校验、前端 TypeScript/ESLint/Prettier 静态门禁；
# - 重型 Go 门禁默认自动路由至 go-test-cloud 云测试机（check_arch.sh、server/cli 双平台 golangci-lint 与 Windows 交叉编译校验）；
#   当未安装 go-test-cloud 或显式设置 ELLO_LOCAL_GATE=1 时平滑回退本机执行。
# - 重型 Go -race 单测与 server/tests/live L1 双二进制真机套件请通过 go-test-cloud 运行。
pre-pr: pre-pr-go pre-pr-client
	@printf '\n[pre-pr] All static, contract-sync, and lint preflight checks passed.\n'
	@printf '[pre-pr] Run Go -race unit tests and L1 compiled-binary live suite on cloud runner via:\n'
	@printf '  (cd server && go-test-cloud -race ./...)\n'
	@printf '  (cd server && go-test-cloud -tags live_l1 -v -count=1 -parallel 4 -timeout 180s ./tests/live/...)\n'

pre-pr-go:
	cd server && golangci-lint fmt ./...
	cd cli && golangci-lint fmt ./...
	bash server/script/gen_idl.sh
	rm -f go.work.sum
	git diff --exit-code -- docs/openapi.json server/biz/model server/biz/router cli/internal/api cli/internal/schemadata/openapi.json.gz
	@if [ "$${ELLO_LOCAL_GATE:-0}" != "1" ] && command -v go-test-cloud >/dev/null 2>&1; then \
		echo "[pre-pr-go] Routing heavy Go gates to go-test-cloud (set ELLO_LOCAL_GATE=1 for local fallback)..."; \
		go-test-cloud --exec bash server/script/check_arch.sh && \
		(cd server && go-test-cloud --exec golangci-lint run --build-tags=live_l1 ./...) && \
		(cd server && go-test-cloud --exec env GOOS=windows CGO_ENABLED=0 golangci-lint run --build-tags=live_l1 ./...) && \
		(cd cli && go-test-cloud --lint) && \
		(cd cli && go-test-cloud --exec env GOOS=windows CGO_ENABLED=0 golangci-lint run ./...) && \
		go-test-cloud --exec bash -c 'tmp="$$(mktemp -d)" && trap '\''rm -rf "$$tmp"'\'' EXIT && bash server/script/build.sh --target windows/amd64 --out-dir "$$tmp"'; \
	else \
		echo "[pre-pr-go] Running Go gates locally..."; \
		bash server/script/check_arch.sh && \
		(cd server && golangci-lint run --build-tags=live_l1 ./...) && \
		(cd server && GOOS=windows CGO_ENABLED=0 golangci-lint run --build-tags=live_l1 ./...) && \
		(cd cli && golangci-lint run ./...) && \
		(cd cli && GOOS=windows CGO_ENABLED=0 golangci-lint run ./...) && \
		tmp_bin="$$(mktemp -d)" && trap 'rm -rf "$$tmp_bin"' EXIT && \
		bash server/script/build.sh --target "$$(go env GOOS)/$$(go env GOARCH)" --target windows/amd64 --out-dir "$$tmp_bin"; \
	fi

pre-pr-client:
	@if [ ! -d client/node_modules ]; then pnpm --dir client install --frozen-lockfile; fi
	pnpm --dir client --filter @ello/desktop-contract build
	pnpm --dir client --filter @ello/app gen:api
	git diff --exit-code -- client/packages/app/src/lib/api/schema.d.ts
	pnpm --dir client typecheck
	pnpm --dir client lint

magpie-check:
	cd integrations/magpie && node --test

# Go 控制面与独立 CLI 检查：边界门禁、双模块 lint、格式化检查与全量单测
go-check:
	bash server/script/check_arch.sh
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

# Web 版对着编译版 Go ello-server + 本地 MockOpenAIServer 的全量 Playwright E2E；零外部模型费用，不纳入 make check
app-go-e2e:
	./scripts/run-smoke.sh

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
