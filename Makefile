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
help: ## このヘルプを表示する
	@printf 'pvectl — 開発用 make ターゲット\n'
	@printf '\n使い方: make <target> [HOST=1]\n\n'
	@awk 'BEGIN {FS = ":.*?## "} \
		/^##@/ {printf "\n%s\n", substr($$0, 5); next} \
		/^[a-zA-Z0-9_-]+:.*?## / {printf "  $(HELP_COLOR)%-16s$(HELP_RESET) %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@printf '\n変数:\n'
	@printf '  %-16s %s\n' 'HOST=1'    '開発コンテナを使わず、ホストのツールチェーンで実行する'
	@printf '  %-16s %s\n' 'VERSION'   '埋め込むバージョン (既定: git describe / $(VERSION))'
	@printf '  %-16s %s\n' 'PLATFORMS' 'cross-build の対象 (既定: $(PLATFORMS))'
	@printf '  %-16s %s\n' 'DIST'      'cross-build の出力先 (既定: $(DIST))'
	@printf '  %-16s %s\n' 'PREFIX'    'install / update / uninstall の導入先 (既定: $(PREFIX)、バイナリは $$PREFIX/bin)'
	@printf '  %-16s %s\n' 'DESTDIR'   '導入先の前に付ける根 (パッケージ作成用、既定: 空)'
	@printf '  %-16s %s\n' 'GOOS'      'install / update で作る OS (既定: ホストの uname -s / $(GOOS))'
	@printf '  %-16s %s\n' 'GOARCH'    'install / update で作るアーキテクチャ (既定: ホストの uname -m / $(GOARCH))'
	@printf '  %-16s %s\n' 'NO_COLOR'  'このヘルプの色付けを無効化する'

##@ ビルド

build: require-dev ## pvectl をリポジトリ直下にビルドする
	$(RUN) go build -ldflags "$(LDFLAGS)" -o pvectl ./cmd/pvectl

# Cross-compile every supported platform with the same LDFLAGS as `build`.
# CGO is off so a single runner can produce all of them.
cross-build: require-dev ## 全対象プラットフォーム向けにビルドする
	@set -e; \
	for platform in $(PLATFORMS); do \
		goos=$${platform%/*}; goarch=$${platform#*/}; \
		echo "==> $$goos/$$goarch"; \
		$(RUN) env CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch \
			go build -ldflags "$(LDFLAGS)" \
			-o $(DIST)/pvectl_$${goos}_$${goarch} ./cmd/pvectl; \
	done

##@ 手元への導入

# ホスト向けのバイナリを $(DIST)/install/pvectl に作る。ビルドはコンテナ
# （または HOST=1 でホスト）で行い、導入先へのコピーは必ずホストで行う。
install-build: require-dev
	@printf '==> %s/%s 向けにビルドする\n' '$(GOOS)' '$(GOARCH)'
	$(RUN) env CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) \
		go build -ldflags "$(LDFLAGS)" -o $(DIST)/install/pvectl ./cmd/pvectl

install: install-build ## ホスト向けにビルドし PREFIX/bin（既定 ~/.local/bin）に入れる
	install -d '$(BINDIR)'
	install -m 0755 $(DIST)/install/pvectl '$(BINDIR)/pvectl'
	@printf '==> %s に入れた\n' '$(BINDIR)/pvectl'
	@'$(BINDIR)/pvectl' version || true
	@$(warn-path)

# 未導入なら失敗させる。update が何も無い所に入れるのは PREFIX の指定違いを
# 隠すため。旧版は pvectl.bak として 1 世代だけ残し、戻せるようにする。
update: ## 入っている pvectl を今のソースで入れ直す（先に git pull しておく）
	@test -e '$(BINDIR)/pvectl' || { \
		printf 'error: %s が見つかりません。初めて入れるときは make install を使ってください。\n' '$(BINDIR)/pvectl' >&2; \
		printf '  別の場所に入れている場合は PREFIX を指定してください: make update PREFIX=<導入先>\n' >&2; \
		exit 1; }
	@printf '==> 旧版: '; '$(BINDIR)/pvectl' version || true
	@$(MAKE) --no-print-directory install-build
	cp -p '$(BINDIR)/pvectl' '$(BINDIR)/pvectl.bak'
	install -m 0755 $(DIST)/install/pvectl '$(BINDIR)/pvectl'
	@printf '==> 新版: '; '$(BINDIR)/pvectl' version || true
	@printf '旧版は %s に残した（戻すときは mv で上書き）\n' '$(BINDIR)/pvectl.bak'
	@$(warn-path)

uninstall: ## PREFIX/bin の pvectl（と pvectl.bak）を消す。設定は残す
	rm -f '$(BINDIR)/pvectl' '$(BINDIR)/pvectl.bak'
	@test ! -e '$(HOME)/.pvectl' || printf '設定 %s は残してある（不要なら手で消す）\n' '$(HOME)/.pvectl'

# 導入先が PATH に無ければ警告だけ出す（失敗にはしない）。
warn-path = case ":$$PATH:" in *':$(PREFIX)/bin:'*) ;; *) printf 'warning: %s が PATH にありません。シェルの設定で PATH に足してください。\n' '$(PREFIX)/bin' >&2 ;; esac

##@ テスト・検査

test: require-dev ## テストを実行する
	$(RUN) go test ./...

race: require-dev ## データ競合検出付きでテストを実行する
	$(RUN) env CGO_ENABLED=1 go test -race ./...

# CI (.github/workflows/ci.yaml) の test ジョブと同じ計測を手元で再現する。
# 数字が食い違うと CI のカバレッジ低下を手元で追えないため、オプションを揃える。
coverage: require-dev ## カバレッジを取得して合計を表示する (coverage.out)
	$(RUN) env CGO_ENABLED=1 go test -race -coverprofile=coverage.out ./...
	$(RUN) go tool cover -func=coverage.out | tail -1

lint: require-dev ## golangci-lint を実行する
	$(RUN) golangci-lint run ./...

fmt: require-dev ## gofmt でソースを整形する
	$(RUN) gofmt -w cmd/ internal/ test/

vet: require-dev ## go vet を実行する
	$(RUN) go vet ./...

check: vet lint race ## vet / lint / race をまとめて実行する

##@ 後片付け

clean: ## ビルド生成物を削除する
	rm -f pvectl coverage.out
	rm -rf $(DIST)

##@ 開発コンテナ

dev-up: ## 開発コンテナを起動する（イメージのビルドを含む）
	docker compose up -d --build

dev-down: ## 開発コンテナを停止・破棄する
	docker compose down

# 開発コンテナの存在を事前に確認する。素の `docker compose exec` は
# `service "dev" is not running` という原因の分かりにくいエラーを出すため、
# ここで次に打つべきコマンドまで案内する。HOST=1 のときは何もしない。
require-dev:
ifndef HOST
	@command -v docker >/dev/null 2>&1 || { \
		printf 'error: docker が見つかりません。\n' >&2; \
		printf '  Docker を導入するか、ホストのツールチェーンで実行してください: make $(MAKECMDGOALS) HOST=1\n' >&2; \
		exit 1; }
	@docker compose ps --services --status running 2>/dev/null | grep -qx dev || { \
		printf 'error: 開発コンテナ (compose service "dev") が起動していません。\n' >&2; \
		printf '  先に `make dev-up` を実行してください。\n' >&2; \
		printf '  ホストのツールチェーンで実行する場合は: make $(MAKECMDGOALS) HOST=1\n' >&2; \
		exit 1; }
endif
