# Quick start

[日本語](README.jp.md)

Read this page top to bottom and you will have pvectl installed, a context
configured, and your first VM created from a manifest.

| | |
|---|---|
| [manifests.md](manifests.md) | manifest fields, what `apply` does, secrets, escape hatch |
| [linuxcontainer.md](linuxcontainer.md) | LXC containers: `unprivileged`, OS templates, root credentials |
| [development.md](development.md) | 開発・テスト・インストール（コンテナ完結） |

## 1. Install

### From a release

Every `v*` tag publishes `pvectl_<version>_<os>_<arch>.tar.gz` for linux and
darwin on amd64 and arm64, plus one `SHA256SUMS` covering all four. Each
archive holds the `pvectl` binary, `LICENSE` and `README.md`.

```bash
version=v0.1.0
target=linux_amd64        # or linux_arm64, darwin_amd64, darwin_arm64
base=https://github.com/cyokozai/pvectl/releases/download/$version

curl -fsSLO "$base/pvectl_${version}_${target}.tar.gz"
curl -fsSLO "$base/SHA256SUMS"
sha256sum --ignore-missing -c SHA256SUMS   # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS

tar -xzf "pvectl_${version}_${target}.tar.gz"
install -m 0755 "pvectl_${version}_${target}/pvectl" ~/.local/bin/pvectl
```

`--ignore-missing` is what lets a single downloaded archive be checked against
a `SHA256SUMS` that lists all four. Without it the three you did not download
are reported as failures.

Prereleases (`-rc`, `-beta`, `-alpha` in the tag) are marked as prereleases on
the releases page, so `/releases/latest` never resolves to one.

### With a Go toolchain

```bash
go install github.com/cyokozai/pvectl/cmd/pvectl@latest
```

### Neither

No release build for your platform and no Go toolchain on the host? Cross-build
inside the dev container — the full recipe is in
[development.md](development.md):

```bash
make dev-up
docker compose exec dev sh -c 'GOOS=darwin GOARCH=arm64 go build -o pvectl-darwin ./cmd/pvectl'
install -m 0755 pvectl-darwin ~/.local/bin/pvectl && rm pvectl-darwin
```

The [Dockerfile](../../Dockerfile) also builds a distroless image whose
entrypoint is pvectl itself:

```bash
docker build -t pvectl .
docker run --rm -v ~/.pvectl/config:/config:ro pvectl --config /config get vm
```

Check the install with `pvectl version`, and generate a completion script for
your shell with `pvectl completion bash|zsh|fish|powershell`
(see [development.md](development.md) for the zsh wiring).

## 2. Configure a context

pvectl reads `~/.pvectl/config`, overridable with `--config` or
`PVECTL_CONFIG`. The file is kubeconfig-shaped: `users` hold credentials,
`nodes` hold endpoints, and a `context` pairs one of each.

The quickest way to write it is `pvectl config init`. It asks for the server
URL, the API token (not echoed), whether to verify the TLS certificate, and a
context name (default: the host name), checks the token with one read-only
call (`GET /version`), and then adds a node, a user and a context — all named
after the context — to the file, creating it if needed. A name that is already
taken is replaced only after you confirm.

```bash
pvectl config init
# without questions, e.g. from a script — the token from the environment...
PVECTL_TOKEN="$(cat ~/pve-token)" pvectl config init \
  --server https://pve.example.com:8006 --name production
# ...or from stdin (nothing else is asked)
pass show pve/token | pvectl config init \
  --server https://pve.example.com:8006 --name production --token-stdin
# other flags: --insecure-skip-tls-verify --set-current --overwrite --skip-verify-connection
```

Values given as flags are not asked again. The token comes from `--token`,
then `--token-stdin`, then `PVECTL_TOKEN`, and is asked for only when none is
set; `--token` also exists but leaves the token in your shell history. When
stdin is not a terminal (or with `--token-stdin`), nothing is asked:
`--server` and a token are required, a failed connection check is an error,
and an existing name needs `--overwrite`.

Questions, warnings and hints go to stderr. init warns when the server uses
`http://` (the token travels unencrypted), when the config directory is open to
other users, and when an overwritten node or user is shared with other
contexts. Saving rewrites only the entries pvectl changes: comments, keys
pvectl does not know and the order of keys are kept. Layout is not kept
exactly: blank lines between entries, document markers (`---`, `...`), `%YAML`
lines, a byte order mark and CRLF line endings are dropped, lists may be
indented differently, and a key that is removed takes the comment on its line
with it. pvectl reads and edits only the first YAML document of the file;
everything from the `---` line of the second document on is kept byte for byte.
When it is not clear where the first document ends, pvectl stops with an error
and leaves the file as it was. YAML anchors,
aliases and merge keys (`<<`) stay in entries that do not change; an alias
whose entry changes may be replaced by its value. When a change cannot be
written without breaking them, pvectl stops with an error and leaves the file
as it was. The file is replaced atomically with mode 0600; if it is a symlink,
the link's target is replaced and the link is kept.

To write the file by hand instead:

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
      # insecureSkipTLSVerify: true    # for a self-signed certificate
contexts:
  - name: production
    context:
      user: admin@pam
      node: prod-pve
current-context: production
```

Each user carries either a `token` (`user@realm!tokenid=secret`) **or**
`username` + `password` — exactly one of the two.
[examples/config.yaml](../../examples/config.yaml) shows both shapes and two
contexts. pvectl writes the file with mode 0600, and `config view` redacts
every secret before printing.

```bash
pvectl config view                    # the config with secrets REDACTED
pvectl config get-contexts            # every context, current one marked
pvectl config current-context
pvectl config use-context development # switch the default
pvectl get vm --context production    # or override for one command
```

## 3. Apply your first VM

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
pvectl apply -f vm.yaml --dry-run=client   # validate the manifest, zero API calls
pvectl apply -f vm.yaml --dry-run=server   # read live state, report the would-be action
pvectl apply -f vm.yaml                    # converge
pvectl get vm web-server
pvectl describe vm web-server
```

`apply` is idempotent: run it again and it reports `unchanged` without writing
anything. [manifests.md](manifests.md) explains what it compares, which fields
are immutable, and how `spec.runStrategy` and `spec.startOnBoot` control the
power state and `onboot`.

## 4. Verbs

| Verb | |
|---|---|
| `get TYPE [NAME\|VMID...]` | list or show resources |
| `describe TYPE NAME\|VMID...` | detailed live state |
| `apply -f FILE` | create or update from manifests (idempotent) |
| `diff -f FILE` | managed-key diff; exit 0 in sync, 1 drift, >1 error |
| `delete TYPE NAME\|VMID...` / `delete -f FILE` | delete by name, vmid, or manifest |
| `start TYPE NAME\|VMID...` / `stop TYPE NAME\|VMID...` | power a guest on or off |
| `exec TYPE NAME\|VMID -- CMD` | run a command in a guest via the QEMU guest agent |
| `migrate TYPE NAME\|VMID --to NODE` | move a guest to another node |
| `config SUBCOMMAND` | `init` / `view` / `get-contexts` / `current-context` / `use-context` |
| `completion SHELL` | `bash` / `zsh` / `fish` / `powershell` |
| `version` | version, commit, and build date |

`TYPE` is a kind or one of its aliases: `vm`, `vms`, `virtualmachine`, and
`virtualmachines` all name `VirtualMachine`; `ct`, `lxc`, `linuxcontainer`,
and `linuxcontainers` name `LinuxContainer` (see
[linuxcontainer.md](linuxcontainer.md)); `node` / `no` and `storage` / `sto`
name the read-only `Node` and `Storage`. New kinds join through a resource
registry, so they gain every verb above without a new command.

A VM or an LXC container is given by its name or its vmid. Proxmox VE lets
several guests share a name; the vmid tells them apart:

```console
$ pvectl stop vm web
Error: virtualmachine "web" matches vmids 120 (node pve1), 140 (node pve1); name one by its vmid, for example: pvectl stop vm 120
$ pvectl stop vm 140
virtualmachine/web (vmid 140) stopped
```

Names and vmids can be mixed, and a guest given twice counts once. An argument
that is only digits is a vmid. `get` and `describe`, which only read, take it
as a name when no guest of that `TYPE` has the vmid. The commands that act on a
guest (`delete`, `stop`, `start`, `migrate`, `exec`) stop with an error instead,
also for digits that cannot be a vmid (`0120`), and give the vmid of the guest
that has the digits as its name:

```console
$ pvectl delete vm 902
Error: virtualmachine "902": not found (no VirtualMachine has vmid 902; vmid 904 is named "902"); use: pvectl delete vm 904
```

A suggested command repeats the `--config` and `--context` you gave, so it
reaches the same cluster.

`delete`, `stop`, and `start` do nothing unless every argument, or every
document given to `delete -f`, matches one guest. Each guest after the first is
looked up again just before its turn, and the command stops if its vmid now
belongs to a guest of another name or kind.

In a manifest, `metadata.name` is always a name; pin a vmid there with
`spec.vmid`. `delete -f` then deletes only the guest that has both, and stops
with an error if the guest of that name has another vmid. It refuses a manifest
with an unknown field (`spec.vmdi`, or a `vmid` outside `spec`), an invalid
value, or a `spec.vmid` with no value, and then deletes nothing. It checks only
what the manifest itself says. The targets of `passwordFrom` and `sshKeysFrom`
need not exist, and what only a create needs may be missing: `cores` and
`memory` of a VM, `osTemplate` of a container. A guest whose manifest is refused
can still be deleted by vmid (`pvectl delete vm 120`).

Global flags, accepted by every verb:

| Flag | |
|---|---|
| `--config` | config file path (env `PVECTL_CONFIG`, default `~/.pvectl/config`) |
| `--context` | context to use (env `PVECTL_CONTEXT`, default `current-context`) |
| `-o`, `--output` | `table` \| `wide` \| `yaml` \| `json` \| `name` |
| `--timeout` | how long to wait for a Proxmox task, default `5m` |

Every mutation waits for its Proxmox task (UPID) to finish and turns a failed
task into a non-zero exit code, so `apply` in a pipeline never reports success
for work the server rejected.

`-f` is repeatable and accepts a file, a directory, or `-` for stdin:

```bash
pvectl get                            # no type: lists the kinds and their short names, exit 1
pvectl get vms -o wide
pvectl get vm web-server -o yaml      # round-trips: applying this reports unchanged
pvectl apply -f a.yaml -f b.yaml
pvectl apply -f manifests/            # every *.yaml / *.yml / *.json in the directory
cat vm.yaml | pvectl apply -f -
pvectl delete -f vm.yaml
```

`delete` does not stop a running guest. It reads the power state from
`status/current` and, if the guest is running, exits with an error that says to
stop it first (`pvectl stop vm 120`) instead of passing on Proxmox's
bare 500.

### What `get` reads, per output format

| Output | Reads | Calls |
|---|---|---|
| table (default), `-o name` | the cluster resource list, the node list, and each online node's guest list | 2 + 1 per online node |
| `-o wide`, `-o yaml`, `-o json` | the same, then each guest's config, and the addresses of each running guest | 2 + 1 per online node + up to 2 per guest |

The cluster list lags a few seconds behind a create, start or stop. The nodes'
own lists do not, so `get` takes the name, power state and sizing from them. If
a node does not answer within 5 seconds, its guests are shown as the cluster
list has them (`-v=2` says so). With names (`get vm web-server`), `get` reads
only the list of each guest's node instead.

The per-guest reads run in parallel, at most 8 at a time, and the rows keep
VMID order. A VM's addresses come from the QEMU guest agent, which is asked
only when the VM runs and its config enables the agent; a container's come
from `GET /nodes/{node}/lxc/{vmid}/interfaces`, which needs no agent. The
agent is asked once, never retried, and given up on after 6 seconds, so one
silent guest costs its own row, not the command.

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

- `TEMPLATE` is `true` for a VM (or container) that was converted to a
  template, and `-` otherwise. A template is a stopped guest that `clone`
  reads from, so without the column it looks like any stopped one. `-o yaml`
  and `-o json` carry the same fact as `status.template: true`; `describe`
  prints `Template: true`. It is read-only: `apply` ignores `status`.

- `vCPUS` is the number of virtual CPUs the cluster counts: sockets × cores,
  or `vcpus` when it is set.
- With several NICs, `MODEL` to `FW` list one value per NIC in `net0`, `net1`,
  … order; `-` marks a NIC without that value (no VLAN tag, for example).
- `IP` shows the first address (IPv4 first; loopback and link-local left out)
  and `(+N)` for the rest. A trailing `*` means the agent gave nothing and the
  address is the static one in the config (`ipconfigN` for a VM, `ip=` of
  `netN` for a container). When there is no address, the cell says why:
  `<stopped>`, `<no agent>` (agent not enabled in the VM config),
  `<agent not running>`, `<timeout>`, `<forbidden>` (the token lacks
  `VM.GuestAgent.Audit`, or `VM.Monitor` on older versions), or `<error>`. `describe` and `-v 2` give the full
  reason.

`-o yaml` and `-o json` carry the same values unabridged under `status`:
`memoryUsedBytes`, `diskBytes`, `netInBytes`, `ha`, `lock`, `pool`, …,
`networks` (every NIC with `macAddress`, `bridge`, `vlan`, `firewall`, `rate`,
`linkDown`, …), `interfaces` (what the guest reports), `ipAddresses`, and
`ipAddressesFrom` / `ipAddressesError`. `status` is observed, not declared:
`apply` ignores it, so the output still applies back as `unchanged`.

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

### Looking up nodes and storages

`Node` and `Storage` are read-only kinds: they answer what to write in a
manifest's `spec.targetNode`, `networks[].bridge`, `rootfs.storage`, and
`osTemplate.volid`. `apply`, `diff`, and `delete` refuse them.

```bash
pvectl get nodes                  # also: node, no
pvectl get node -o wide           # adds BRIDGES, one read per online node
pvectl get storage                # also: storages, sto; one row per node and storage
pvectl get storage local          # every node that has a storage named local
pvectl describe storage local     # the vztmpl and iso volids on it, per node
```

A node that cannot be read costs its own cell or row, not the command:
`<offline>`, `<forbidden>`, or `<error>`. Proxmox VE leaves out of the
storage list the storages the token cannot audit (`Datastore.Audit`), so a
storage missing from the table may be one the token cannot see; a refused
content read shows `<forbidden>` in `TEMPLATES` / `ISOS`. `-o wide` adds
`SHARED`, `AVAIL`, and the `TEMPLATES` / `ISOS` counts to the storage table;
`-o yaml` lists the volids under `status.volumes`. `-o yaml`, `-o json`, and
`-o name` have no place for a placeholder row, so a node that refuses the
storage read fails them (an offline node is left out).

A token without `Sys.Audit` on a node gets only its name and state. `get
node` shows `-` for what was not returned, and `-o yaml` / `-o json` leave
those fields out; a value of 0 is one the node reported.

## 5. Imperative verbs

`start`, `stop`, `exec`, and `migrate` are one-off operations. They leave no
trace in any manifest: nothing about "I ran this once" is a desired state to
converge on, so nothing about them belongs in `spec`. The declarative
counterpart for the power state is
[`spec.runStrategy`](manifests.md#power-state), and for starting at node boot
`spec.startOnBoot`.

`exec` runs a command inside a guest without SSH, through the QEMU guest
agent, and adopts the guest's stdout, stderr, and exit code as its own:

```bash
pvectl exec vm web-server -- systemctl is-active nginx
pvectl exec vm web-server -- /bin/sh -c "df -h / | tail -1"
pvectl exec vm web-server --exec-timeout 5m -- apt-get -y dist-upgrade
```

Everything after `--` reaches the guest untouched. The guest needs `agent: 1`
in its config and a running `qemu-guest-agent`. The wait is bounded by
`--exec-timeout` (default 60s), which is deliberately separate from the global
`--timeout`: waiting on a Proxmox task and waiting on a command someone just
typed are different kinds of waiting.

`migrate` is the only verb that moves a guest between nodes, and `--online`
live-migrates a running one:

```bash
pvectl migrate vm web-server --to pve2
pvectl migrate vm web-server --to pve2 --online
```

`apply` never migrates — when `spec.targetNode` disagrees with the node the
guest actually runs on, it reports an error instead of moving it.

## Next

- [manifests.md](manifests.md) — every `spec` field and the exact semantics of `apply`
- [linuxcontainer.md](linuxcontainer.md) — LXC containers: what differs from a VM
- [examples/](../../examples/) — annotated manifests for direct create, clone, and multi-document files
- [../adr/](../adr/) — why pvectl works this way
