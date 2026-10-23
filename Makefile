.PHONY: check python-check client-check schema schema-check test-live

check: python-check client-check

# lint、格式、pyright、pytest，以及 Python 侧协议生成物漂移检查
python-check:
	cd python && uv run check

# TypeScript 生成物漂移、类型检查、ESLint 与 Prettier、单元测试，以及 App 的 Web 构建
client-check:
	pnpm --dir client codegen:check
	pnpm --dir client typecheck
	pnpm --dir client lint
	pnpm --dir client test
	pnpm --dir client --filter @ello/app build

schema:
	cd python && uv run codegen
	pnpm --dir client codegen

schema-check:
	cd python && uv run codegen --check
	pnpm --dir client codegen:check

# 调用 ~/.ello/config.toml 中配置的真实模型；需要内网与 API key
test-live:
	pnpm --dir client --filter @ello/tui build
	cd python && uv run test-live
	ELLO_LIVE_TESTS=1 pnpm --dir client --filter @ello/client exec vitest run test/live.test.ts
	pnpm --dir client --filter @ello/app build
	ELLO_LIVE_TESTS=1 pnpm --dir client --filter @ello/app e2e
