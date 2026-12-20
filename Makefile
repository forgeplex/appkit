# appkit 框架本体的验证入口。AGENTS.md「验证」一节引用这些目标。
# 域仓库的 Makefile 由脚手架生成，与本文件无关。

GO ?= go
# go 和 gofmt 均按 go.mod 声明的精确版本运行，避免较新宿主工具造成格式漂移。
# 工具链以 toolchain 指令为准（缺省回落 go 指令）：go.mod 钉了 toolchain 时，
# Makefile 固定它而不是 go 指令版本，否则验证入口会停在带已知漏洞的旧工具链上。
GO_VERSION ?= $(shell sed -n 's/^go //p' go.mod)
GO_TOOLCHAIN_LINE ?= $(shell sed -n 's/^toolchain //p' go.mod)
GO_TOOLCHAIN ?= $(if $(GO_TOOLCHAIN_LINE),$(GO_TOOLCHAIN_LINE),go$(GO_VERSION))
GO_CMD = GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO)
GOFMT ?= $(shell GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) env GOROOT)/bin/gofmt
GO_TEST_FLAGS ?=

.PHONY: check ci fmt vet build test test-db test-db-local test-downstream-local test-acceptance test-lint test-cache-redis test-cache-redis-local test-rules changelog tag all

# 完成的定义（AGENTS.md）：这条全绿，公开 API 需对最近 tag 运行 apidiff。破坏性 minor 须逐项说明迁移路径。
check: fmt vet build test

# gofmt 只报不改：这里要的是"有没有未格式化的文件"这个答案，而不是顺手改掉。
# 覆盖整棵树（含嵌套的 lint/ module）——gofmt 纯语法，不关心 module 边界。
# 就地格式化用 gofmt -w .（或编辑器保存时自动跑）。
fmt:
	@out=$$($(GOFMT) -l .); \
	if [ -n "$$out" ]; then echo "以下文件未格式化："; echo "$$out"; exit 1; fi

vet:
	$(GO_CMD) vet ./...

build:
	$(GO_CMD) build ./...

# 不带 TEST_DATABASE_URL 时数据库集成测试自动 skip。
# skip 是静默的（go test 不汇总），所以这里显性列出受影响的包——
# 「make check 全绿」不等于这些数据层包被验证过，缺口要摆在明面上。
test:
	$(GO_CMD) test $(GO_TEST_FLAGS) -count=1 ./...
	@if [ -z "$(TEST_DATABASE_URL)" ]; then \
	  echo ""; \
	  echo "⚠ 以下包含需要 Postgres 的测试（未设置 TEST_DATABASE_URL，已被 skip，上面的结果未覆盖它们）："; \
	  grep -rl "TEST_DATABASE_URL" --include="*_test.go" . | xargs -n1 dirname | sort -u | sed 's|^\./|  - |'; \
	  echo "  本地跑法：make test-db-local（一次性集群）或 make test-db TEST_DATABASE_URL=..."; \
	fi

# 含数据库集成测试。用法：
#   make test-db TEST_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db?sslmode=disable
test-db:
	@test -n "$(TEST_DATABASE_URL)" || { echo "需要 TEST_DATABASE_URL"; exit 1; }
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' $(GO_CMD) test -race -count=1 ./...

# 隔离的临时 PostgreSQL 集群；不读取现有 TEST_DATABASE_URL，也不启动系统服务。
# 需要完整的本地 server 安装：APPKIT_POSTGRES_BIN=/path/to/bin make test-db-local
test-db-local:
	bash scripts/test-db-local.sh

# 只在复制的现有项目源码中验收，不修改业务仓库。项目测试须先人工审查，非执行沙箱。
# APPKIT_APPS_ROOT 默认 ../apps；TOOLS 及依赖须已就绪；失败保留副本和日志。
test-downstream-local:
	bash scripts/test-downstream-local.sh

# 完整参考项目验收，始终创建一次性 PostgreSQL，缺少依赖或跳过必测场景即失败。
test-acceptance:
	GOTOOLCHAIN=$(GO_TOOLCHAIN) GO="$(GO)" bash scripts/test-db-local.sh bash scripts/test-acceptance.sh

# lint/ 是独立嵌套 module（自带 go.mod），不在 ./... 覆盖范围内。
test-lint:
	cd lint && $(GO_CMD) build ./...
	cd lint && $(GO_CMD) test -count=1 ./...

# cache/redis/ 是第二个嵌套 module（ADR-0049 §一致性与 L2 启动）：go-redis
# 依赖只落在消费方依赖图里。与 lint/ 同规但独立目标——两个嵌套 module 的
# 构建/测试边界不同，合并目标会让「哪个 module 挂了」变模糊。
# 集成测试需要真实 redis-server（env 门控，缺省 skip 不阻断）。
test-cache-redis:
	cd cache/redis && $(GO_CMD) build ./...
	cd cache/redis && $(GO_CMD) vet ./...
	cd cache/redis && $(GO_CMD) test -count=1 ./...

test-cache-redis-local:
	cd cache/redis && APPKIT_CACHE_REDIS_TEST=1 $(GO_CMD) test -count=1 -race -v ./...

# 规则集端到端：生成一个「每个组件都有子包」的域仓库，用钉版本的
# golangci-lint 与 go-arch-lint 真跑一遍，再植入已知违规确认它们会红。
# appkit 只生产规则集、自己不消费，这是唯一的消费点——golden 测试锁的是
# 「模板文本没变」，防不住「规则从写下来那天就是错的」。
# 慢（要拉两个检查器）且需要网络，故 opt-in；CI 每次都跑。
test-rules:
	APPKIT_RULES_E2E=1 $(GO_CMD) test -count=1 -v -run TestMaterializedRules ./internal/scaffold/

# GitHub AppKit CI 的唯一框架检查入口。TEST_DATABASE_URL 必须指向一次性 PostgreSQL；
# check 的全仓测试以 race 运行，且会执行需要数据库的集成测试。
ci:
	@test -n "$(TEST_DATABASE_URL)" || { echo "make ci 需要 TEST_DATABASE_URL（必须是一次性数据库）"; exit 1; }
	$(MAKE) check GO_TEST_FLAGS=-race
	$(MAKE) test-lint
	$(MAKE) test-cache-redis
	$(MAKE) test-rules

# 发版三件套第 1 步：打 tag。主 tag 是 annotated，正文即事实源；
# lint/ 与 cache/redis/ 是嵌套 module，Go 要求各自的 <前缀>/vX.Y.Z tag 才能
# 被 @version 解析（缺了它，域仓库按主版本号装 lint 工具或 require cache/redis
# 会报 unknown revision / 落到 pseudo-version）——三个 tag 绑在同一目标里，
# 一个 Git 引用事务创建三个同提交、同正文的附注标签。主 tag 正文是事实源。
# 用法：make tag VERSION=vX.Y.Z MSG=/tmp/msg
tag: export VERSION := $(VERSION)
tag: export MSG := $(MSG)
tag:
	@test -n "$$VERSION" && test -n "$$MSG" || { echo "用法：make tag VERSION=vX.Y.Z MSG=/tmp/msg"; exit 1; }
	bash scripts/release-tags.sh "$$VERSION" "$$MSG"

# 重生成 CHANGELOG.md：内容 = 各版本 annotated tag message 的镜像，按版本倒序。
# tag 是事实源，本文件禁手改——发版三件套之一（顺序见 AGENTS.md「发版」：
# 打 tag → make changelog 并提交 → gh release create）。
# 只读取主标签，忽略嵌套模块的附注副本以及历史轻量标签。
changelog:
	@{ printf '%s\n\n' '# Changelog'; \
	   printf '%s\n\n' '按版本倒序；每条是其 annotated tag message 的镜像，事实源是 tag，本文件禁手改（发版后跑 `make changelog` 重新生成）。网页版见 [Releases](https://github.com/forgeplex/appkit/releases)。'; \
	   for t in $$(git tag --list 'v[0-9]*' --sort=-v:refname); do \
	     printf '## %s（%s）\n\n' "$${t}" "$$(git log -1 --format=%cs "$${t}^{}")"; \
	     git cat-file tag "$${t}" | sed '1,/^$$/d'; printf '\n'; \
	   done; \
	 } > CHANGELOG.md

all: check test-lint test-rules
