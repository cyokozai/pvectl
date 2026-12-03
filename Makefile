VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w \
	-X github.com/cyokozai/pvectl/internal/cmd.Version=$(VERSION) \
	-X github.com/cyokozai/pvectl/internal/cmd.GitCommit=$(GIT_COMMIT) \
	-X github.com/cyokozai/pvectl/internal/cmd.BuildDate=$(BUILD_DATE)

# Targets that the release artifacts and CI cross-build must both cover.
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
DIST      ?= dist

# 手元（ホスト）への導入先。既定は sudo 不要な ~/.local/bin。
# DESTDIR はパッケージ作成などで別の根の下に置くときに使う。
PREFIX  ?= $(HOME)/.local
DESTDIR ?=
BINDIR  := $(DESTDIR)$(PREFIX)/bin

# 開発コンテナは Linux なので、ホストが macOS でもそのまま go build すると
# Linux のバイナリになる。install / update はホストの uname から
# GOOS / GOARCH を決めてクロスビルドする（変数で上書きできる）。
GOOS   ?= $(shell uname -s | tr '[:upper:]' '[:lower:]')
GOARCH ?= $(shell uname -m | sed -e 's/^x86_64$$/amd64/' -e 's/^aarch64$$/arm64/')

# All targets run inside the dev container (compose service "dev") so
# the host stays clean. Use HOST=1 to run on the host toolchain instead.
ifdef HOST
RUN :=
else
RUN := docker compose exec dev
endif

# help の色付け。NO_COLOR が設定されていれば無効化する（https://no-color.org/）
ifeq ($(origin NO_COLOR), undefined)
HELP_COLOR := \033[36m
HELP_RESET := \033[0m
else
HELP_COLOR :=
HELP_RESET :=
endif

# 引数なしの `make` はヘルプを出す。何ができるか分からないことが
# make の最大の弱点なので、既定動作をその解消に充てる。
.DEFAULT_GOAL := help

.PHONY: help build cross-build install update uninstall install-build test race coverage lint fmt vet check clean dev-up dev-down require-dev

# ターゲット名はハードコードせず、`## 説明` が付いた行を走査して一覧にする。
# 新しいターゲットは `## 説明` を書けば自動で載る（書き忘れると載らない）。
# `##@ 見出し` の行はセクション見出しになる。
help: ## Show this help
	@printf 'pvectl - make targets for development\n'
	@printf '\nUsage: make <target> [HOST=1]\n\n'
	@awk 'BEGIN {FS = ":.*?## "} \
		/^##@/ {printf "\n%s\n", substr($$0, 5); next} \
		/^[a-zA-Z0-9_-]+:.*?## / {printf "  $(HELP_COLOR)%-16s$(HELP_RESET) %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@printf '\nVariables:\n'
	@printf '  %-16s %s\n' 'HOST=1'    'Run on the host toolchain instead of the dev container'
	@printf '  %-16s %s\n' 'VERSION'   'Version to embed (default: git describe / $(VERSION))'
	@printf '  %-16s %s\n' 'PLATFORMS' 'Targets of cross-build (default: $(PLATFORMS))'
	@printf '  %-16s %s\n' 'DIST'      'Output directory of cross-build (default: $(DIST))'
	@printf '  %-16s %s\n' 'PREFIX'    'Install location for install / update / uninstall (default: $(PREFIX), binary in $$PREFIX/bin)'
	@printf '  %-16s %s\n' 'DESTDIR'   'Root prepended to the install location (for packaging, default: empty)'
	@printf '  %-16s %s\n' 'GOOS'      'OS built by install / update (default: host uname -s / $(GOOS))'
	@printf '  %-16s %s\n' 'GOARCH'    'Architecture built by install / update (default: host uname -m / $(GOARCH))'
	@printf '  %-16s %s\n' 'NO_COLOR'  'Disable colors in this help'

##@ Build

build: require-dev ## Build pvectl in the repository root
	$(RUN) go build -ldflags "$(LDFLAGS)" -o pvectl ./cmd/pvectl

# Cross-compile every supported platform with the same LDFLAGS as `build`.
# CGO is off so a single runner can produce all of them.
cross-build: require-dev ## Build for all target platforms
	@set -e; \
	for platform in $(PLATFORMS); do \
		goos=$${platform%/*}; goarch=$${platform#*/}; \
		echo "==> $$goos/$$goarch"; \
		$(RUN) env CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch \
			go build -ldflags "$(LDFLAGS)" \
			-o $(DIST)/pvectl_$${goos}_$${goarch} ./cmd/pvectl; \
	done

##@ Install on this machine

# ホスト向けのバイナリを $(DIST)/install/pvectl に作る。ビルドはコンテナ
# （または HOST=1 でホスト）で行い、導入先へのコピーは必ずホストで行う。
install-build: require-dev
	@printf '==> Building for %s/%s\n' '$(GOOS)' '$(GOARCH)'
	$(RUN) env CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) \
		go build -ldflags "$(LDFLAGS)" -o $(DIST)/install/pvectl ./cmd/pvectl

install: install-build ## Build for this host and install to PREFIX/bin (default ~/.local/bin)
	install -d '$(BINDIR)'
	install -m 0755 $(DIST)/install/pvectl '$(BINDIR)/pvectl'
	@printf '==> Installed to %s\n' '$(BINDIR)/pvectl'
	@'$(BINDIR)/pvectl' version || true
	@$(warn-path)

# 未導入なら失敗させる。update が何も無い所に入れるのは PREFIX の指定違いを
# 隠すため。旧版は pvectl.bak として 1 世代だけ残し、戻せるようにする。
update: require-dev ## Rebuild and replace the installed pvectl (git pull first)
	@test -e '$(BINDIR)/pvectl' || { \
		printf 'error: %s not found. Use make install for the first install.\n' '$(BINDIR)/pvectl' >&2; \
		printf '  If it is installed elsewhere, set PREFIX: make update PREFIX=<install-prefix>\n' >&2; \
		exit 1; }
	@printf '==> Old version: '; '$(BINDIR)/pvectl' version || true
	@$(MAKE) --no-print-directory install-build
	cp -p '$(BINDIR)/pvectl' '$(BINDIR)/pvectl.bak'
	install -m 0755 $(DIST)/install/pvectl '$(BINDIR)/pvectl'
	@printf '==> New version: '; '$(BINDIR)/pvectl' version || true
	@printf 'The old version is kept as %s (to roll back, mv it over the binary)\n' '$(BINDIR)/pvectl.bak'
	@$(warn-path)

uninstall: ## Remove pvectl (and pvectl.bak) from PREFIX/bin; keep the config
	rm -f '$(BINDIR)/pvectl' '$(BINDIR)/pvectl.bak'
	@test ! -e '$(HOME)/.pvectl' || printf 'Config %s was kept (remove it by hand if not needed)\n' '$(HOME)/.pvectl'

# 導入先が PATH に無ければ警告だけ出す（失敗にはしない）。
warn-path = case ":$$PATH:" in *':$(PREFIX)/bin:'*) ;; *) printf 'warning: %s is not in PATH. Add it to PATH in your shell config.\n' '$(PREFIX)/bin' >&2 ;; esac

##@ Test and check

test: require-dev ## Run tests
	$(RUN) go test ./...

race: require-dev ## Run tests with the race detector
	$(RUN) env CGO_ENABLED=1 go test -race ./...

# CI (.github/workflows/ci.yaml) の test ジョブと同じ計測を手元で再現する。
# 数字が食い違うと CI のカバレッジ低下を手元で追えないため、オプションを揃える。
coverage: require-dev ## Measure coverage and show the total (coverage.out)
	$(RUN) env CGO_ENABLED=1 go test -race -coverprofile=coverage.out ./...
	$(RUN) go tool cover -func=coverage.out | tail -1

lint: require-dev ## Run golangci-lint
	$(RUN) golangci-lint run ./...

fmt: require-dev ## Format sources with gofmt
	$(RUN) gofmt -w cmd/ internal/ test/

vet: require-dev ## Run go vet
	$(RUN) go vet ./...

check: vet lint race ## Run vet, lint and race together

##@ Cleanup

clean: ## Remove build outputs
	rm -f pvectl coverage.out
	rm -rf $(DIST)

##@ Dev container

dev-up: ## Start the dev container (builds the image)
	docker compose up -d --build

dev-down: ## Stop and remove the dev container
	docker compose down

# 開発コンテナの存在を事前に確認する。素の `docker compose exec` は
# `service "dev" is not running` という原因の分かりにくいエラーを出すため、
# ここで次に打つべきコマンドまで案内する。HOST=1 のときは何もしない。
require-dev:
ifndef HOST
	@command -v docker >/dev/null 2>&1 || { \
		printf 'error: docker not found.\n' >&2; \
		printf '  Install Docker, or use the host toolchain: make $(MAKECMDGOALS) HOST=1\n' >&2; \
		exit 1; }
	@docker compose ps --services --status running 2>/dev/null | grep -qx dev || { \
		printf 'error: dev container (compose service "dev") is not running.\n' >&2; \
		printf '  Run `make dev-up` first.\n' >&2; \
		printf '  Or use the host toolchain: make $(MAKECMDGOALS) HOST=1\n' >&2; \
		exit 1; }
endif
