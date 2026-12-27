# マニフェストと apply の意味論

[English](manifests.md)

`VirtualMachine` のマニフェストと、`apply` がそれに対して実際に行うことの参照
資料。まだ VM を作ったことがない場合は
[クイックスタート](README.jp.md) から読むこと。LXC コンテナ（`LinuxContainer`）も
同じ規則に従い、違う点は [linuxcontainer.jp.md](linuxcontainer.jp.md) にある。

## 形

すべてのマニフェストは `{apiVersion, kind, metadata, spec}` であり、kubectl と
同じ形である。YAML が使えるところでは JSON も使え、1 つのファイルに `---` で
区切った複数のドキュメントを置ける。

```yaml
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web-server          # spec.vmid でピンしない限り、apply が解決に使う同一性
  labels:
    app: nginx
spec:
  targetNode: pve-node1     # 必須、immutable
  ...
```

[examples/vm-full.yaml](../../examples/vm-full.yaml) に `spec` の全フィールドが
注釈付きで並んでいる。ほかの [examples](../../examples/) は典型的な形（直接作成、
クローン、マルチドキュメント）を示す。`pvectl get vm NAME -o yaml` は同じ形を出力し、
その出力を apply すると `unchanged` を報告する。出力に付く `status` は無視される。
それ以外の知らないキーは、`spec` の中だけでなく、最上位でも `metadata` でもエラーになる。

## ほかのすべてを説明する規則

**マニフェストに書いていないフィールドは、pvectl にとって存在しない。** 比較と
更新の対象は、マニフェストが宣言したキーちょうどそれだけである。サーバー側の
既定値と生成値（`vmgenid`、`digest`、`smbios1`、`boot`、…）は恒久的に無視される。
state ファイルが要らないのも、クローン由来のマニフェストの再 apply が差分ノイズ
だらけの計画ではなく no-op になるのも、この規則のためである。

### フィールドを消しても元の値は戻らない

これは 2-way merge である。pvectl は kubectl の `last-applied-configuration` を
持たないため、「利用者がこのフィールドを消した」と「利用者が最初から設定して
いない」を区別できない。

> マニフェストからフィールドを消すことは **管理をやめる** ことを意味する。
> ライブ値はそのまま残る。

**これは不具合ではなく仕様である**（[ADR-005
§2](../adr/ADR-005-purpose-and-non-goals.md)）。設定を取り消したいときは、行を
消すのではなく望む値に書き換えること。あるいは Web UI や `qm` で、pvectl の外から
変更すること。

### NIC の VLAN タグを外す

`spec.networks[].tag` も同じ規則に従うので、「タグなし」を表す値を明示的に持つ。

| `tag` | 意味 |
|---|---|
| 未記入 | 管理外 — 比較せず、更新時もライブの tag（あれば）をそのまま残す |
| `0` | タグなしを宣言する — ライブに tag があれば `diff` に出て、apply が取り除く |
| `1`〜`4094` | VLAN タグ |

```yaml
spec:
  networks:
    - name: net0
      bridge: vmbr0
      tag: 0          # タグを外す。行を消すだけではライブの tag が残る
```

どちらの場合も NIC の MAC と、マニフェストに書いていないサブキーは保たれる。
`get -o yaml` は、ライブの NIC に tag があるときだけ `tag` を出力する。

## apply の動き

`apply` は `spec.vmid`（ピンされている場合）または `metadata.name` で VM を解決する。
`spec.vmid` の行があって値が無いとき（テンプレートの変数が空だった場合など）は、
`apply` はその文書を拒否して残りの文書を続け、`diff` はそこで止まる。そのうえで:

- **見つからない** → 作成する。直接作成するか、`spec.clone` の後にクローン後の
  設定パスを走らせて、宣言した resources・networks・cloud-init・tags が
  テンプレートの値に優先するようにする。直接作成には `spec.resources.cpu.cores` と
  `spec.resources.memory` が要る。クローンはクローン元から受け継ぐ
- **見つかった** → マニフェストが宣言したフィールドだけをライブ設定と比較し、
  サーバー由来のノイズ（ディスクのボリューム名、生成された MAC、tag の順序、
  ssh 鍵のエンコード、`cputype` の flags）を正規化して、変わったキーだけを `PUT`
  する。ディスクの拡大は resize 呼び出しになる。既存の VM 向けのマニフェストは、
  管理したいもの（たとえば `targetNode` と `disks`）だけを書けばよく、`cores` や
  `memory` は要らない
- **変化なし** → `unchanged`、書き込みゼロ

dry run は手前で止まる。`--dry-run=client` は API に触らずにデコードと
バリデーションだけを行い `validated` を報告する。`--dry-run=server` はライブ状態を
読み、書き込まずに `created` / `configured` / `unchanged` のいずれになるかを報告
する。サーバーに問い合わせないと作成か更新かが分からないので、クライアント dry-run は
`spec.clone` が無ければ引き続き `cores` と `memory` を求める。作成になる場合の
サーバー dry-run は、`spec.targetNode` がクラスタのノードにあるか、`spec.clone` が
VM として見つかるかを確かめ、無ければ通常の apply と同じく失敗する。API から
答えが得られなかった確認（ノード一覧が読めない、など）は警告に出し、確かめた
項目は `-v=3` に出す。`pvectl diff -f` は変わることになる宣言キーを表示し、0（差分なし）・
1（差分あり）・>1（エラー）で終了する。

### 電源状態

VM の電源にかかわることは、独立した 2 つのフィールドで書く。
`spec.startOnBoot` は設定の一部で、Proxmox の `onboot` フラグを決める。

| `startOnBoot` | `onboot` |
|---|---|
| 省略（既定） | 非管理 — キーを生成せず、比較もしない |
| `true` | `1` |
| `false` | `0`（ライブの設定にキーが無いときも `0` として扱う） |

設定のパスの後、apply は電源状態を `spec.runStrategy` へ収束させる。
`runStrategy` は `onboot` に触らない。

| `runStrategy` | apply |
|---|---|
| `Manual`（既定） | 電源状態に一切触らない |
| `Always` | 停止していれば VM を起動する |
| `Halted` | 起動していれば VM を停止する |

2 つは自由に組み合わせられる。`runStrategy: Always` と `startOnBoot: false` を
書けば、VM をいま動かしたまま、ノードの起動時には起動させない。

電源の遷移も変化として数えるので、ほかが同一のマニフェストでも VM を動かすときは
`configured` を報告する。`unchanged` は設定 *と* 電源状態の両方が既に一致している
ことを意味する。`--dry-run=server` は遷移を実行せずに報告する。

`Always` と `Halted` のとき、apply は電源状態を `/cluster/resources` ではなく
ゲストの `status/current` から読む。一覧のほうは起動・停止から数秒遅れて更新されるため、
`pvectl stop` の直後の apply が古い状態を見てしまうのを避ける。`Manual` では追加の読み取りをしない。

`get -o yaml` はライブの `onboot` を明示の `startOnBoot` として書き出し
（`onboot=1` なら `true`、それ以外は `false`）、`runStrategy` は書き出さない。
そのため書き出しを再生した apply は何も起動せず、何も停止しない。`onboot=1` のまま
保守のために止めている VM は、止まったままである。命令的な
[`start` / `stop`](README.jp.md#5-命令的動詞) 動詞は従来どおり使えて、`spec` に
痕跡を残さない。

> **v1alpha1 での変更:** 以前の `runStrategy` は `onboot` も決めていた
> （`Always` → `onboot=1`、`Halted` → `onboot=0`）。いまは電源状態だけを動かす。
> `runStrategy: Always` だけを書いたマニフェストは、以後 `onboot` を管理しない。
> 以前と同じ動きにするには `startOnBoot: true` を書き足す。

### ガードレール

検出できる不一致はエラーにする。pvectl はマニフェストを満たすために VM を削除して
作り直すことを決してしない。

| | |
|---|---|
| `spec.vmid`、`spec.targetNode` | immutable。不一致はエラーであり、黙って再作成やマイグレーションをすることはない |
| ディスク | 縮小できない。`storage` と `format` を in-place で変更できない |
| `spec.clone` + `spec.disks` | 排他 — クローンはソースからディスクを継承する |
| `spec.pool` | 作成時のみ。ライブのプールとの不一致はエラーであり、黙った no-op にはしない |
| `spec.clone`、`spec.fullClone` | 作成時のみ有効だが、更新時も警告なしで受理する。Proxmox は出自を記録しないため、突き合わせるライブ値が存在しない。マニフェストに残り続ける出自の宣言として扱うこと |
| `cloudInit.passwordFrom` | write-only。作成時に設定し、diff も update もしない |

## 秘密情報

マニフェストは cloud-init のパスワードを持つのではなく参照するので、コミットしても
安全なままである。

```yaml
spec:
  cloudInit:
    passwordFrom: env:PVE_VM_PASSWORD     # または file:/run/secrets/vmpw
```

`file:` の参照は末尾の改行を切り落とす。参照は apply の実行時に解決される。
`--dry-run=client` は構文を検査し、参照先が無いときは失敗ではなく警告にする。
クライアント dry-run が検証するのはマニフェストであって、それを実行している
マシンではないからである。

値がマニフェストに現れないので比較すべきものが存在しない — これがまさに、
`cipassword` に専用の diff 規則が要らない理由である。長命な認証情報を持つのは
pvectl の設定ファイルだけであり、モード 0600 で保存され、`config view` が伏せる。

### SSH 公開鍵をファイルから読む

`cloudInit.sshKeys` には鍵の文字列を書く。git に置くマニフェストに鍵を貼りたくないときは、
ファイルから読ませる。

```yaml
spec:
  cloudInit:
    sshKeysFrom:
      file: id_ed25519.pub        # または ~/.ssh/id_ed25519.pub
```

- 相対パスの基準は**マニフェストのあるディレクトリ**で、pvectl を実行した場所には依らない。
  標準入力から読んだマニフェスト（`-f -`）にはディレクトリが無いので、
  その相対パスは作業ディレクトリが基準になる。`~` はホームディレクトリ
- ファイルは 1 行に 1 鍵。空行と `#` で始まる行は読み飛ばすので、`authorized_keys` 形式のファイルも使える。
  鍵が 1 つも無いファイルと、秘密鍵が入ったファイルはエラー
- `sshKeys` と `sshKeysFrom` を両方書くとエラー
- 公開鍵は秘密ではないので、`passwordFrom` とは違い `sshKeys` と同じように管理する。
  `diff` と `apply` はファイルを読んでライブの鍵と比べ、ファイルが変われば更新になる。
  ファイルを読めないときはどちらも失敗する。`--dry-run=client` は警告にとどめる
- `get -o yaml` はライブの鍵を `sshKeys` として出し、`sshKeysFrom` は出さない。
  書き出したものはそのまま差分なしで apply でき、同じ鍵をファイルから読むマニフェストも
  それとの差分は出ない

## モデル化されていない API フィールド

`spec.raw` は、pvectl にまだ型付きフィールドが無い Proxmox API の設定キーを、
フラットなままそのまま通す。

```yaml
spec:
  raw:
    hookscript: "local:snippets/hook.pl"
    args: "-cpu host,+vmx"
    bios: ovmf
    machine: q35
```

値は検証されない — 誤ったキーは Proxmox API のエラーとして返ってくる。宣言キーだけを
管理する規則はここでも成り立つ。`raw` の下に列挙したキーだけが比較・更新の対象に
なる。pvectl が型付きフィールドから既に生成するキー（`cores`、`scsi0`、`net0`、…）を
宣言するのはエラーである。

## 背景

- [ADR-001](../adr/ADR-001-resource-model.md) — リソースモデルとレジストリ
- [ADR-003](../adr/ADR-003-apply-strategy.md) — 宣言キーの diff、正規化規則、immutable 方針
- [ADR-005](../adr/ADR-005-purpose-and-non-goals.md) — 宣言キーのみの原理、2-way merge のトレードオフ、非目標
- [ADR-006](../adr/ADR-006-api-groups-and-schema.md) — API グループ、スキーマ、`raw` エスケープハッチ
- [ADR-010](../adr/ADR-010-linux-container.md) — `LinuxContainer`: `unprivileged` 必須、内容ハッシュによる OS テンプレート
