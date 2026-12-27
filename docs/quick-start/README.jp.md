# クイックスタート

[English](README.md)

このページを上から順に読めば、pvectl のインストール、コンテキストの設定、
マニフェストからの最初の VM 作成までが終わる。

| | |
|---|---|
| [manifests.jp.md](manifests.jp.md) | マニフェストのフィールド、`apply` の挙動、秘密情報、エスケープハッチ |
| [linuxcontainer.jp.md](linuxcontainer.jp.md) | LXC コンテナ: `unprivileged`、OS テンプレート、root の初期認証 |
| [development.md](development.md) | 開発・テスト・インストール（コンテナ完結） |

## 1. インストール

### リリースから取得する

`v*` タグごとに、linux / darwin × amd64 / arm64 の
`pvectl_<version>_<os>_<arch>.tar.gz` と、その 4 つ分をまとめた `SHA256SUMS` を
公開している。各アーカイブには `pvectl` バイナリ・`LICENSE`・`README.md` が
入っている。

```bash
version=v0.1.0
target=linux_amd64        # または linux_arm64, darwin_amd64, darwin_arm64
base=https://github.com/cyokozai/pvectl/releases/download/$version

curl -fsSLO "$base/pvectl_${version}_${target}.tar.gz"
curl -fsSLO "$base/SHA256SUMS"
sha256sum --ignore-missing -c SHA256SUMS   # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS

tar -xzf "pvectl_${version}_${target}.tar.gz"
install -m 0755 "pvectl_${version}_${target}/pvectl" ~/.local/bin/pvectl
```

`--ignore-missing` は、4 つ分が載った `SHA256SUMS` に対して実際に落とした 1 つ
だけを検証するために要る。付けないと、落としていない 3 つが失敗として報告される。

タグに `-rc` / `-beta` / `-alpha` を含むものは prerelease として公開されるため、
`/releases/latest` がそれを指すことはない。

### Go ツールチェインがある場合

```bash
go install github.com/cyokozai/pvectl/cmd/pvectl@latest
```

### どちらも使えない場合

自分のプラットフォーム向けのリリースが無く、ホストに Go ツールチェインも入れたく
ない場合は、dev コンテナ内でクロスビルドする — 手順の全文は
[development.md](development.md) にある。

```bash
make dev-up
docker compose exec dev sh -c 'GOOS=darwin GOARCH=arm64 go build -o pvectl-darwin ./cmd/pvectl'
install -m 0755 pvectl-darwin ~/.local/bin/pvectl && rm pvectl-darwin
```

[Dockerfile](../../Dockerfile) は、pvectl 自身を entrypoint とする distroless
イメージもビルドする。

```bash
docker build -t pvectl .
docker run --rm -v ~/.pvectl/config:/config:ro pvectl --config /config get vm
```

インストールの確認は `pvectl version`。シェル補完スクリプトは
`pvectl completion bash|zsh|fish|powershell` で生成する
（zsh への組み込みは [development.md](development.md) を参照）。

## 2. コンテキストを設定する

pvectl は `~/.pvectl/config` を読む（`--config` または `PVECTL_CONFIG` で上書き
可能）。ファイルは kubeconfig と同じ形で、`users` が認証情報、`nodes` が接続先を
持ち、`context` がその 1 組を対にする。

いちばん手早いのは `pvectl config init` で作る方法である。サーバーの URL、API
トークン（入力は画面に出ない）、TLS 証明書を検証するか、コンテキスト名（既定は
ホスト名）を順に聞き、読み取りだけの API を 1 回呼んで（`GET /version`）トークンを
確かめてから、コンテキスト名と同じ名前の node・user・context を設定ファイルに
追加する。ファイルが無ければ作る。同じ名前が既にあれば、確認してから置き換える。

```bash
pvectl config init
# 質問なしで（スクリプトなど）。トークンは環境変数から渡すか……
PVECTL_TOKEN="$(cat ~/pve-token)" pvectl config init \
  --server https://pve.example.com:8006 --name production
# ……標準入力から渡す（このときは何も聞かない）
pass show pve/token | pvectl config init \
  --server https://pve.example.com:8006 --name production --token-stdin
# ほかのフラグ: --insecure-skip-tls-verify --set-current --overwrite --skip-verify-connection
```

フラグで渡した値は聞き直さない。トークンは `--token`、`--token-stdin`、
`PVECTL_TOKEN` の順に探し、どれも無いときだけ聞く。`--token` も使えるが、
トークンがシェルの履歴に残る。標準入力が端末でないとき（または `--token-stdin`
のとき）は何も聞かず、`--server` とトークンが必須になり、接続の確認に失敗すると
エラーになり、既存の名前を置き換えるには `--overwrite` が要る。

質問・警告・案内は標準エラー出力に出る。次のときは警告する: サーバーが `http://`
のとき（トークンが暗号化されずに流れる）、設定ファイルのディレクトリを他の
ユーザーが読めるとき、置き換える node / user を他のコンテキストも使っているとき。
保存では pvectl が変える項目だけを書き換え、コメント、pvectl の知らないキー、
キーの順序を残す。体裁は完全には残らない: 項目の間の空行、文書の区切り（`---`・
`...`）、`%YAML` の行、BOM、CRLF の改行は落ち、リストの字下げは変わることがあり、
消えるキーの行にあるコメントは一緒に消える。pvectl が読んで書き換えるのは
ファイルの最初の YAML 文書だけで、2 つ目の文書の `---` の行から後ろは 1 バイトも
変えずに残す。最初の文書の終わりがはっきりしないときは、エラーで止まり、ファイルは
元のまま残る。YAML のアンカー・エイリアス・マージキー（`<<`）は、変わらない項目では残る。
変わる項目のエイリアスは値に置き換わることがある。これらを壊さずに書けない変更は、
エラーで止まり、ファイルは元のまま残る。
ファイルは権限 0600 で原子的に置き換える。ファイルが symlink なら、リンク先を
置き換えてリンクは残す。

手で書く場合は次の形にする。

```yaml
apiVersion: v1
kind: Config
users:
  - name: admin@pam
    user:
      token: admin@pam!pvectl=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
nodes:
  - name: prod-pve
    node:
      server: https://pve.example.com:8006
      # insecureSkipTLSVerify: true    # 自己署名証明書の場合
contexts:
  - name: production
    context:
      user: admin@pam
      node: prod-pve
current-context: production
```

各ユーザーは `token`（`user@realm!tokenid=secret`）**または** `username` +
`password` のどちらかを持つ — 両者はちょうど一方のみ。
[examples/config.yaml](../../examples/config.yaml) に両方の形と 2 つのコンテキストが
載っている。pvectl はこのファイルをモード 0600 で書き、`config view` は出力前に
すべての秘密情報を伏せる。

```bash
pvectl config view                    # 秘密情報を REDACTED にした設定
pvectl config get-contexts            # 全コンテキスト（現在のものに印）
pvectl config current-context
pvectl config use-context development # 既定を切り替える
pvectl get vm --context production    # または 1 コマンドだけ上書きする
```

## 3. 最初の VM を apply する

```yaml
# vm.yaml
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web-server
spec:
  targetNode: pve-node1
  resources:
    cpu:
      cores: 2
    memory: 2048
  disks:
    - name: scsi0
      size: 32G
      storage: local-lvm
  networks:
    - name: net0
      bridge: vmbr0
```

```bash
pvectl apply -f vm.yaml --dry-run=client   # マニフェストを検証。API 呼び出しゼロ
pvectl apply -f vm.yaml --dry-run=server   # ライブ状態を読み、行われる操作を報告
pvectl apply -f vm.yaml                    # 収束させる
pvectl get vm web-server
pvectl describe vm web-server
```

`apply` は冪等である。もう一度実行すると、何も書き込まずに `unchanged` を報告
する。何を比較するのか、どのフィールドが immutable なのか、`spec.runStrategy` と
`spec.startOnBoot` が電源状態と `onboot` をどう制御するのかは [manifests.jp.md](manifests.jp.md) にある。

## 4. 動詞

| 動詞 | |
|---|---|
| `get TYPE [NAME\|VMID...]` | リソースの一覧または表示 |
| `describe TYPE NAME\|VMID...` | ライブ状態の詳細 |
| `apply -f FILE` | マニフェストから作成または更新（冪等） |
| `diff -f FILE` | 宣言キーの差分。exit 0 差分なし、1 差分あり、>1 エラー |
| `delete TYPE NAME\|VMID...` / `delete -f FILE` | 名前・vmid・マニフェストで削除 |
| `start TYPE NAME\|VMID...` / `stop TYPE NAME\|VMID...` | ゲストの電源を入れる／切る |
| `exec TYPE NAME\|VMID -- CMD` | QEMU guest agent 経由でゲスト内でコマンドを実行 |
| `migrate TYPE NAME\|VMID --to NODE` | ゲストを別ノードへ移動 |
| `config SUBCOMMAND` | `init` / `view` / `get-contexts` / `current-context` / `use-context` |
| `completion SHELL` | `bash` / `zsh` / `fish` / `powershell` |
| `version` | バージョン、コミット、ビルド日時 |

`TYPE` は kind かその別名である。`vm`、`vms`、`virtualmachine`、
`virtualmachines` はいずれも `VirtualMachine` を指し、`ct`、`lxc`、
`linuxcontainer`、`linuxcontainers` は `LinuxContainer` を指す
（[linuxcontainer.jp.md](linuxcontainer.jp.md)）。`node` / `no` と
`storage` / `sto` は読み取り専用の `Node` と `Storage` を指す。新しい kind はリソース
レジストリを通じて参加するので、新しいコマンドなしに上記すべての動詞を得る。

VM と LXC コンテナは、名前でも vmid でも指せる。Proxmox VE は同じ名前のゲストを
複数許すので、そのときは vmid で区別する。

```console
$ pvectl stop vm web
Error: virtualmachine "web" matches vmids 120 (node pve1), 140 (node pve1); name one by its vmid, for example: pvectl stop vm 120
$ pvectl stop vm 140
virtualmachine/web (vmid 140) stopped
```

名前と vmid は混ぜてよく、同じゲストを 2 回指しても 1 回として扱う。数字だけの引数は
vmid として引く。読み取りだけの `get` と `describe` は、その `TYPE` にその vmid の
ゲストが無いとき、名前として引き直す。ゲストを操作する命令（`delete`・`stop`・`start`・
`migrate`・`exec`）は、引き直さずにエラーで止まり、その数字を名前に持つゲストが
あればその vmid を示す。`0120` のように vmid になり得ない数字も同じである。

```console
$ pvectl delete vm 902
Error: virtualmachine "902": not found (no VirtualMachine has vmid 902; vmid 904 is named "902"); use: pvectl delete vm 904
```

案内されるコマンドは、指定した `--config` と `--context` を含むので、同じクラスターに届く。

`delete`・`stop`・`start` は、すべての引数（`delete -f` ではすべての文書）がそれぞれ
1 台のゲストに決まらなければ、何も操作しない。2 つ目以降のゲストは操作の直前に
引き直し、その vmid が別の名前か別の種類のゲストに変わっていれば、そこで止まる。
マニフェストの `metadata.name` は常に名前である。vmid を固定するには `spec.vmid` を使う。
`spec.vmid` があるとき、`delete -f` は名前と vmid の両方が合うゲストだけを削除し、
その名前のゲストの vmid が違えばエラーで止まる。知らないフィールド（`spec.vmdi` や、
`spec` の外に書いた `vmid`）、不正な値、値の無い `spec.vmid` があるマニフェストは拒否し、
何も削除しない。確かめるのはマニフェストに書いてあることだけである。`passwordFrom` の参照先や
`sshKeysFrom` のファイルは手元に無くてもよく、作成時だけ必要な項目（VM の `cores` と `memory`、
コンテナの `osTemplate`）も無くてよい。マニフェストが拒否されるときは、
`pvectl delete vm 120` のように vmid で削除できる。

すべての動詞が受け付けるグローバルフラグ:

| フラグ | |
|---|---|
| `--config` | 設定ファイルのパス（環境変数 `PVECTL_CONFIG`、既定 `~/.pvectl/config`） |
| `--context` | 使うコンテキスト（環境変数 `PVECTL_CONTEXT`、既定 `current-context`） |
| `-o`, `--output` | `table` \| `wide` \| `yaml` \| `json` \| `name` |
| `--timeout` | Proxmox タスクを待つ長さ。既定 `5m` |

すべての mutation は Proxmox タスク（UPID）の完了を待ち、失敗したタスクを非 0 の
exit code に変える。そのため、パイプラインの中の `apply` が、サーバーに拒否された
作業を成功として報告することはない。

`-f` は繰り返し指定でき、ファイル・ディレクトリ・`-`（標準入力）を受け付ける。

```bash
pvectl get                            # 種類なし: 使える種類と短縮名を出して終了コード 1
pvectl get vms -o wide
pvectl get vm web-server -o yaml      # 往復する: これを apply すると unchanged
pvectl apply -f a.yaml -f b.yaml
pvectl apply -f manifests/            # ディレクトリ内の全 *.yaml / *.yml / *.json
cat vm.yaml | pvectl apply -f -
pvectl delete -f vm.yaml
```

`delete` は動いているゲストを止めない。電源状態を `status/current` から読み、
動いていれば Proxmox の 500 をそのまま出す代わりに、先に止めるよう案内する
エラー（`pvectl stop vm 120`）で終わる。

### `get` が出力の形式ごとに読むもの

| 出力 | 読むもの | 呼び出しの回数 |
|---|---|---|
| 表（既定）、`-o name` | クラスタのリソース一覧、ノードの一覧、online の各ノードのゲスト一覧 | 2 + online のノードごとに 1 |
| `-o wide`、`-o yaml`、`-o json` | 上と同じ一覧と、各ゲストの config、動いているゲストのアドレス | 2 + online のノードごとに 1 + ゲストごとに最大 2 |

クラスタのリソース一覧は、作成・起動・停止から数秒遅れる。ノード自身の一覧は遅れないので、
`get` は名前・電源状態・CPU とメモリの大きさをそちらから取る。5 秒以内に応答しないノードの
ゲストは、クラスタの一覧のまま表示する（`-v=2` でその旨が出る）。名前を指定したとき
（`get vm web-server`）は、そのゲストがいるノードの一覧だけを読む。

ゲストごとの読み取りは同時に 8 本までの並列で行い、行は VMID の順のまま出す。
VM のアドレスは QEMU ゲストエージェントから読む。問い合わせるのは、VM が動いていて
config でエージェントが有効なときだけである。コンテナのアドレスはエージェント不要の
`GET /nodes/{node}/lxc/{vmid}/interfaces` から読む。エージェントへの問い合わせは
1 回きりで再試行せず、6 秒で諦める。応答しないゲストが 1 台あっても、その行が
欠けるだけでコマンドは終わる。

```console
$ pvectl get vm
NAME              VMID   NODE   STATUS    vCPUS   MEMORY
web               120    pve1   running   4       2048Mi

$ pvectl get vm -o wide
NAME   VMID   NODE   STATUS    vCPUS   MEMORY   UPTIME   CPU%   MEM-USED   DISK     NETIN   NETOUT   HA        LOCK   POOL   TEMPLATE   IP                MODEL          MAC                                   BRIDGE        VLAN   FW       TAGS
web    120    pve1   running   4       2048Mi   1h0m     12%    1.0Gi      32.0Gi   3.0Gi   512Mi    started   -      -      -          192.0.2.10 (+2)   virtio,e1000   BC:24:11:00:00:01,BC:24:11:00:00:02   vmbr0,vmbr1   30,-   on,off
off    122    pve2   stopped   4       4096Mi   -        -      -          16.0Gi   -       -        -         -      lab    -          <stopped>         virtio         BC:24:11:00:00:04                     vmbr0         -      off
base   100    pve1   stopped   1       512Mi    -        -      -          8.0Gi    -       -        -         -      -      true       <stopped>         virtio         BC:24:11:00:00:09                     vmbr0         -      off
```

- `TEMPLATE` は、テンプレートに変換した VM（コンテナ）で `true`、そうでなければ `-`。
  テンプレートは `clone` の元になる停止中のゲストで、この列が無いと普通の停止中のゲストと
  見分けが付かない。`-o yaml` と `-o json` は同じ事実を `status.template: true` で出し、
  `describe` は `Template: true` を出す。読み取り専用で、`apply` は `status` を無視する

- `vCPUS` はクラスタが数える仮想 CPU の数（ソケット数 × コア数。`vcpus` を設定していればその値）
- NIC が複数あると、`MODEL` から `FW` までの列は NIC ごとの値を `net0`、`net1`、… の順に
  カンマでつなぐ。値の無い NIC（VLAN タグが無いなど）は `-` で示す
- `IP` は最初のアドレス（IPv4 が先。ループバックとリンクローカルは除く）と、残りの数 `(+N)` を出す。
  末尾の `*` は、エージェントから何も得られず、config の静的な値（VM は `ipconfigN`、
  コンテナは `netN` の `ip=`）で補ったことを示す。アドレスが無いときは理由を出す:
  `<stopped>`、`<no agent>`（VM の config でエージェントが無効）、`<agent not running>`、
  `<timeout>`、`<forbidden>`（トークンに `VM.GuestAgent.Audit`（古い版では `VM.Monitor`）が無い）、`<error>`。
  詳しい理由は `describe` と `-v 2` に出る

`-o yaml` と `-o json` は、同じ値を省略せずに `status` の下に出す: `memoryUsedBytes`、
`diskBytes`、`netInBytes`、`ha`、`lock`、`pool` など、`networks`（全 NIC の `macAddress`、
`bridge`、`vlan`、`firewall`、`rate`、`linkDown` など）、`interfaces`（ゲストが報告する IF）、
`ipAddresses`、`ipAddressesFrom` / `ipAddressesError`。`status` は宣言ではなく観測した値で、
`apply` は無視する。出力をそのまま apply しても `unchanged` になる。

```yaml
status:
    vmid: 200
    node: pve1
    state: running
    vcpus: 2
    maxMemBytes: 1073741824
    memoryUsedBytes: 314572800
    networks:
        - name: net0
          model: virtio
          macAddress: BC:24:11:00:00:20
          bridge: vmbr0
          vlan: 42
          firewall: false
    interfaces:
        - name: eth0
          macAddress: bc:24:11:00:00:20
          ipAddresses:
            - 192.0.2.20/24
    ipAddresses:
        - 192.0.2.20
    ipAddressesFrom: guest
```

### ノードとストレージを調べる

`Node` と `Storage` は読み取り専用の kind で、マニフェストの `spec.targetNode`、
`networks[].bridge`、`rootfs.storage`、`osTemplate.volid` に何を書けばよいかを
答える。`apply`、`diff`、`delete` はこれらを受け付けない。

```bash
pvectl get nodes                  # node、no でもよい
pvectl get node -o wide           # BRIDGES 列が付く。online のノードごとに 1 回読む
pvectl get storage                # storages、sto でもよい。行はノードとストレージの組ごと
pvectl get storage local          # local という名前のストレージを持つ全ノードの行
pvectl describe storage local     # ノードごとに、そこにある vztmpl と iso の volid
```

読めなかったノードは、コマンド全体ではなくそのセルか行だけで済む。
`<offline>`、`<forbidden>`、`<error>` のいずれかを示す。Proxmox VE は、トークンが
監査できない（`Datastore.Audit` が無い）ストレージを一覧から省くので、表に無い
ストレージはトークンから見えていないだけかもしれない。中身の読み取りを拒まれた
ときは `TEMPLATES` / `ISOS` に `<forbidden>` が出る。ストレージの
`-o wide` は `SHARED`、`AVAIL`、`TEMPLATES` / `ISOS` の数を足し、`-o yaml` は
`status.volumes` に volid を並べる。`-o yaml`・`-o json`・`-o name` には理由を
示す行を置く場所が無いので、ストレージの読み取りを拒んだノードがあれば失敗する
（offline のノードは省く）。

ノードの `Sys.Audit` が無いトークンには、名前と状態だけが返る。`get node` は返らな
かった欄を `-` と表示し、`-o yaml`・`-o json` はその欄を省く。0 と出る値は、
ノードが 0 と答えたもの。

## 5. 命令的動詞

`start`、`stop`、`exec`、`migrate` は 1 回限りの操作である。これらはどのマニフェストにも
痕跡を残さない。「一度これを実行した」は収束すべき望ましい状態ではないので、
`spec` に属するものが何もない。電源状態についての宣言的な対応物は
[`spec.runStrategy`](manifests.jp.md#電源状態)、ノード起動時の自動起動については
`spec.startOnBoot` である。

`exec` は SSH を使わず、QEMU guest agent 経由でゲスト内でコマンドを実行し、
ゲスト側の stdout・stderr・exit code を自分のものとして引き受ける。

```bash
pvectl exec vm web-server -- systemctl is-active nginx
pvectl exec vm web-server -- /bin/sh -c "df -h / | tail -1"
pvectl exec vm web-server --exec-timeout 5m -- apt-get -y dist-upgrade
```

`--` の後ろはすべてそのままゲストに届く。ゲストには設定の `agent: 1` と稼働中の
`qemu-guest-agent` が必要。待機は `--exec-timeout`（既定 60s）で上限を切る。これは
グローバルな `--timeout` とは意図的に分けてある。Proxmox タスクを待つことと、
誰かがいま打ったコマンドを待つことは、種類の違う待機である。

`migrate` はゲストをノード間で移動する唯一の動詞で、`--online` は稼働中のゲストを
ライブマイグレーションする。

```bash
pvectl migrate vm web-server --to pve2
pvectl migrate vm web-server --to pve2 --online
```

`apply` は決してマイグレーションしない。`spec.targetNode` がゲストが実際に稼働して
いるノードと食い違う場合は、移動させるのではなくエラーを報告する。

## 次に読むもの

- [manifests.jp.md](manifests.jp.md) — `spec` の全フィールドと `apply` の正確な意味論
- [linuxcontainer.jp.md](linuxcontainer.jp.md) — LXC コンテナ: VM と違う点
- [examples/](../../examples/) — 直接作成・クローン・マルチドキュメントの注釈付きマニフェスト
- [../adr/](../adr/) — pvectl がこう動く理由
