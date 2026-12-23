# 開発とインストール

pvectl の開発環境構築から動作確認、ローカルへのバイナリインストールまでの手順。
**ビルド・テストはすべて Docker コンテナ内で実行する**（ローカル環境を汚さない）。

使い方だけを知りたい場合は [quick-start](README.jp.md) を読むこと。
コンテナ構成・テスト戦略・CI の設計意図は [docs/dev-process.md](../dev-process.md) にある。

## 前提

- Docker（Docker Desktop / OrbStack など、`docker compose` が使えること）
- make
- （ローカルインストール検証のみ）PATH の通ったディレクトリ（例: `~/.local/bin`）

## 1. セットアップ

```bash
git clone https://github.com/cyokozai/pvectl.git
cd pvectl

# 開発コンテナを起動（golang:1.27.4-alpine + goimports + golangci-lint v2.13.2）
make dev-up
```

起動確認:

```bash
docker compose ps                       # pvectl-dev が Up
docker compose exec dev go version      # go1.27.x
```

ソースはバインドマウントされるため、ホストで編集 → コンテナに即反映される
（構成の詳細は [dev-process.md §2](../dev-process.md)）。

## 2. コンテナ内での動作確認

### 2-1. テストスイート（実クラスタ不要）

```bash
make check    # go vet + golangci-lint + go test -race ./...
```

テストは httptest 製のフェイク Proxmox VE API（`test/pvefake`）に対して走るため、
実クラスタは不要。層ごとのテスト道具は [dev-process.md §1](../dev-process.md) にまとめてある。

### 2-2. バイナリのスモークテスト

```bash
make build                              # コンテナ内でビルド → ./pvectl (linux)
docker compose exec dev ./pvectl version
docker compose exec dev ./pvectl --help
```

### 2-3. クラスタ不要のコマンド確認

```bash
# 設定ファイルの表示（examples の設定で確認、シークレットは REDACTED）
docker compose exec dev ./pvectl config view --config examples/config.yaml
docker compose exec dev ./pvectl config get-contexts --config examples/config.yaml

# マニフェストのクライアント検証（API 非接続でバリデーションのみ）
docker compose exec dev ./pvectl apply -f examples/vm.yaml --dry-run=client
docker compose exec dev ./pvectl apply -f examples/multi.yaml -f examples/vm-clone.yaml --dry-run=client

# 注: `-f <ディレクトリ>` はディレクトリ内の全 *.yaml/*.yml/*.json を読む。
#     examples/ には pvectl 設定サンプル（config.yaml）が同居しているため、
#     ディレクトリ apply はマニフェスト専用ディレクトリに対して使うこと。
```

### 2-4. 実クラスタへの接続確認（任意）

`~/.pvectl/config` を用意し（対話式の `pvectl config init` で作るか、形式は
[examples/config.yaml](../../examples/config.yaml) と [quick-start §2](README.md) を見て手で書く）、
コンテナにマウントして読み取り系から確認する:

```bash
docker compose run --rm -v ~/.pvectl:/root/.pvectl:ro dev ./pvectl get vm
docker compose run --rm -v ~/.pvectl:/root/.pvectl:ro dev ./pvectl apply -f examples/vm.yaml --dry-run=server
docker compose run --rm -v ~/.pvectl:/root/.pvectl:ro dev ./pvectl diff -f examples/vm.yaml
```

書き込み系（`apply`／`delete`／`start`／`stop`）は dry-run と diff で内容を確認してから実行すること。

## 3. ローカルへのインストール

### 方法 A: `make install`（ホストに Go 不要・推奨）

ホストの OS とアーキテクチャ（`uname -s` / `uname -m`）を見て、開発コンテナの中で
クロスビルドし、`$PREFIX/bin/pvectl`（既定は `~/.local/bin`）に入れる。
先に `make dev-up` で開発コンテナを起動しておく。コンテナを使わずホストの Go でビルドするときは `HOST=1` を付ける。

```bash
make install                      # ビルドして $PREFIX/bin に入れ、pvectl version を表示
make update                       # 手元のソースで入れ直す。旧版は pvectl.bak に 1 世代残す（git pull は自分で行う）
make uninstall                    # pvectl と pvectl.bak を消す。~/.pvectl は残す
make install PREFIX=$HOME/tools   # 入れる先を変える（$HOME/tools/bin）（update / uninstall も同じ PREFIX を付ける）
```

`make update` は未導入だとエラーになる（`PREFIX` の指定違いを隠さないため）。

### 方法 B: コンテナでクロスビルドして手で配置

```bash
# macOS (Apple Silicon) 向けバイナリをコンテナ内でビルド
docker compose exec dev sh -c 'GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 \
  go build -ldflags "-s -w -X github.com/cyokozai/pvectl/internal/cmd.Version=$(git describe --tags --always 2>/dev/null || echo dev)" \
  -o pvectl-darwin ./cmd/pvectl'

# PATH の通ったディレクトリへ配置
install -m 0755 pvectl-darwin ~/.local/bin/pvectl && rm pvectl-darwin
```

Intel Mac は `GOARCH=amd64`、Linux は `GOOS=linux`。

### 方法 C: ホストの Go でインストール

```bash
go install github.com/cyokozai/pvectl/cmd/pvectl@latest
# または手元のソースから: go install ./cmd/pvectl  (→ $GOPATH/bin)
```

### インストール確認（zsh）

```bash
which pvectl
pvectl version
pvectl config get-contexts        # ~/.pvectl/config を読む
pvectl get vm                     # 実クラスタに接続できる場合
```

### シェル補完（zsh）

```bash
mkdir -p ~/.zsh/completions
pvectl completion zsh > ~/.zsh/completions/_pvectl
# ~/.zshrc に（未設定なら）:
#   fpath=(~/.zsh/completions $fpath)
#   autoload -Uz compinit && compinit
exec zsh
pvectl <TAB>                      # サブコマンドが補完される
```

## 4. アンインストール / 後片付け

```bash
make uninstall                    # `make install` で入れたバイナリ（方法 B・C で入れたものは rm ~/.local/bin/pvectl など）
make dev-down                     # コンテナ停止
docker compose down -v            # キャッシュボリュームも削除する場合
```

## トラブルシュート

| 症状 | 対処 |
|---|---|
| `service "dev" is not running` | `make dev-up` を再実行 |
| `no current context set` | `pvectl config use-context <name>` または `--context` を指定 |
| `context "x" not found (available: ...)` | `pvectl config get-contexts` で名前を確認 |
| 実クラスタに繋がらない | `server:` の URL / ネットワーク到達性（VPN 等）を確認。自己署名証明書は `insecureSkipTLSVerify: true` |
| タスクが終わらない | `--timeout`（既定 5m）を延長。Proxmox 側のタスクログを確認 |
| `zsh: command not found: pvectl` | 配置先が PATH に含まれるか確認（`echo $PATH`）、`hash -r` で再スキャン |
