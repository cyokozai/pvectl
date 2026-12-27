# Manifests and apply semantics

[日本語](manifests.jp.md)

Reference for the `VirtualMachine` manifest and for what `apply` actually does
with it. If you have not created a VM yet, start with
[quick-start](README.md). LXC containers (`LinuxContainer`) follow the same
rules; what differs for them is in [linuxcontainer.md](linuxcontainer.md).

## Shape

Every manifest is `{apiVersion, kind, metadata, spec}`, the same shape kubectl
uses. JSON works anywhere YAML does, and a single file may hold several
documents separated by `---`.

```yaml
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web-server          # the identity apply resolves by, unless spec.vmid pins one
  labels:
    app: nginx
spec:
  targetNode: pve-node1     # required, immutable
  ...
```

[examples/vm-full.yaml](../../examples/vm-full.yaml) lists every `spec` field
with comments; the other [examples](../../examples/) show the typical shapes
(direct create, clone, multi-document). `pvectl get vm NAME -o yaml` emits the
same shape, and applying its output reports `unchanged`. The `status` it adds is
ignored. Any other key that pvectl does not know is an error, at the top level
and in `metadata` as in `spec`.

## The rule that explains everything else

**A field your manifest does not declare does not exist as far as pvectl is
concerned.** Comparison and update cover exactly the keys the manifest
declares; server-side defaults and generated values (`vmgenid`, `digest`,
`smbios1`, `boot`, …) are ignored permanently. This is why there is no state
file and why re-applying a clone-derived manifest is a no-op rather than a
plan full of noise.

### Deleting a field does not restore the old value

This is a 2-way merge. pvectl does not keep kubectl's
`last-applied-configuration`, so it cannot tell "the user removed this field"
apart from "the user never set it".

> Removing a field from a manifest means **stop managing it**. The live value
> stays as it is.

**This is a specification, not a bug** ([ADR-005
§2](../adr/ADR-005-purpose-and-non-goals.md)). To undo a setting, change
it to the value you want rather than deleting the line — or change it outside
pvectl, with the Web UI or `qm`.

### Removing a NIC's VLAN tag

`spec.networks[].tag` follows the same rule, so it has an explicit value for
"no tag":

| `tag` | meaning |
|---|---|
| omitted | unmanaged — not compared, and the live tag (if any) is kept on update |
| `0` | declares the NIC untagged — a live tag shows up in `diff` and apply removes it |
| `1`–`4094` | the VLAN tag |

```yaml
spec:
  networks:
    - name: net0
      bridge: vmbr0
      tag: 0          # take the tag off; omitting the line would leave it in place
```

The NIC's MAC and the sub-keys the manifest does not write are kept either
way. `get -o yaml` writes `tag` only when the live NIC has one.

## How apply works

`apply` resolves the VM by `spec.vmid` (if pinned) or `metadata.name`. A
`spec.vmid` line with no value, as an empty template variable leaves it, is an
error in `apply` and `diff`. Then:

- **not found** → create — directly, or via `spec.clone` followed by a
  post-clone configuration pass so your declared resources, networks,
  cloud-init, and tags win over the template's values. A direct create needs
  `spec.resources.cpu.cores` and `spec.resources.memory`; a clone inherits them
- **found** → diff only the fields your manifest declares against the live
  config, normalize server noise (disk volume names, generated MACs, tag
  order, ssh-key encoding, `cputype` flags), and `PUT` just the changed keys;
  disk growth becomes a resize call. A manifest for an existing VM may
  declare only what it manages — `targetNode` and `disks`, say — without
  `cores` or `memory`
- **no change** → `unchanged`, zero writes

Dry runs stop earlier: `--dry-run=client` decodes and validates without
touching the API and reports `validated`; `--dry-run=server` reads live state
and reports the would-be `created` / `configured` / `unchanged` without
writing. Without the server, create and update cannot be told apart, so the
client dry-run still asks for `cores` and `memory` unless `spec.clone` is
set. For a create, the server dry-run checks that `spec.targetNode` is a node
of the cluster and that `spec.clone` resolves to a VM, and fails as the real
apply would when either is missing; a check the API would not answer (the
node list unreadable, say) is printed as a warning, and `-v=3` lists what was
checked. `pvectl diff -f` prints the managed keys that would change and exits
0 (in sync), 1 (drift), or >1 (error).

### Power state

Two independent fields cover what happens to the power of a VM.
`spec.startOnBoot` is part of the config: it sets Proxmox's `onboot` flag.

| `startOnBoot` | `onboot` |
|---|---|
| omitted (default) | unmanaged — the key is not generated or compared |
| `true` | `1` |
| `false` | `0` (a live config without the key counts as `0`) |

After the config pass, apply converges the power state to `spec.runStrategy`.
`runStrategy` never touches `onboot`:

| `runStrategy` | apply |
|---|---|
| `Manual` (default) | never touches the power state |
| `Always` | starts the VM if it is stopped |
| `Halted` | stops the VM if it is running |

The two combine freely. `runStrategy: Always` with `startOnBoot: false` keeps a
VM running now without starting it when the node boots.

A power transition counts as a change, so an otherwise identical manifest
reports `configured` when it moves the VM; `unchanged` means the config *and*
the power state already match. `--dry-run=server` reports the transition
without performing it.

With `Always` or `Halted`, apply reads the power state from the guest's
`status/current`, not from `/cluster/resources`: the cluster list lags a few
seconds behind a start or stop, so an apply right after `pvectl stop` would
otherwise see the old state. `Manual` reads nothing extra.

`get -o yaml` writes the live `onboot` as an explicit `startOnBoot` (`true` for
`onboot=1`, `false` otherwise) and never writes `runStrategy`. Replaying
exported output therefore neither starts nor stops anything: a VM with
`onboot=1` that is stopped for maintenance stays stopped. The imperative
[`start` / `stop`](README.md#5-imperative-verbs) verbs remain available and
leave no trace in `spec`.

> **Changed in v1alpha1:** `runStrategy` used to set `onboot` as well
> (`Always` → `onboot=1`, `Halted` → `onboot=0`). It now moves only the power
> state. A manifest that wrote only `runStrategy: Always` no longer manages
> `onboot`; add `startOnBoot: true` to keep the old behavior.

### Guardrails

Detectable mismatches are errors. pvectl never deletes and recreates a VM to
satisfy a manifest.

| | |
|---|---|
| `spec.vmid`, `spec.targetNode` | immutable; a mismatch is an error, never a silent recreate or migration |
| disks | cannot shrink, and cannot change `storage` or `format` in place |
| `spec.clone` + `spec.disks` | mutually exclusive — a clone inherits its disks from the source |
| `spec.pool` | create-only; a mismatch with the live pool is an error, not a silent no-op |
| `spec.clone`, `spec.fullClone` | create-only but accepted on update without a warning: Proxmox records no provenance, so there is no live value to compare. Treat them as a statement of origin that stays in the manifest |
| `cloudInit.passwordFrom` | write-only; set on create, never diffed or updated |

## Secrets

Manifests reference the cloud-init password instead of carrying it, so they
stay safe to commit:

```yaml
spec:
  cloudInit:
    passwordFrom: env:PVE_VM_PASSWORD     # or file:/run/secrets/vmpw
```

`file:` references have their trailing newline trimmed. The reference is
resolved when apply runs; `--dry-run=client` checks the syntax and warns
(rather than fails) when the target is missing, since a client dry-run
validates the manifest, not the machine it runs on.

Because the value never appears in the manifest, there is nothing to compare —
which is exactly why `cipassword` needs no diff rule of its own. The pvectl
config file holds the only long-lived credentials, at mode 0600, and
`config view` redacts them.

### SSH public keys from a file

`cloudInit.sshKeys` takes the key strings. To keep them out of a manifest in
git, read them from a file instead:

```yaml
spec:
  cloudInit:
    sshKeysFrom:
      file: id_ed25519.pub        # or ~/.ssh/id_ed25519.pub
```

- A relative path is relative to **the directory of the manifest**, wherever
  pvectl runs. A manifest read from stdin (`-f -`) has no directory, so its
  relative paths are relative to the working directory. `~` is the home
  directory.
- The file holds one key per line; blank lines and `#` lines are skipped, so an
  `authorized_keys`-style file works. A file with no key, or one that holds a
  private key, is an error.
- Setting both `sshKeys` and `sshKeysFrom` is an error.
- Public keys are not secrets, so unlike `passwordFrom` the keys are managed
  like `sshKeys`: `diff` and `apply` read the file and compare the keys with
  the live ones, and a changed file is an update. Both fail when the file
  cannot be read; `--dry-run=client` warns instead.
- `get -o yaml` prints the live keys as `sshKeys` and never `sshKeysFrom`, so an
  export applies unchanged, and a manifest that reads the same keys from a file
  shows no diff against it.

## Unmodeled API fields

`spec.raw` passes flat Proxmox API config keys straight through when pvectl has
no typed field for them yet:

```yaml
spec:
  raw:
    hookscript: "local:snippets/hook.pl"
    args: "-cpu host,+vmx"
    bios: ovmf
    machine: q35
```

Values are not validated — a wrong key comes back as a Proxmox API error. The
declared-keys-only rule still holds: only the keys listed under `raw` are
compared and updated. Declaring a key pvectl already generates from a typed
field (`cores`, `scsi0`, `net0`, …) is an error.

## Background

- [ADR-001](../adr/ADR-001-resource-model.md) — resource model and the registry
- [ADR-003](../adr/ADR-003-apply-strategy.md) — managed-key diff, normalization rules, immutability
- [ADR-005](../adr/ADR-005-purpose-and-non-goals.md) — the declared-keys principle, the 2-way merge trade-off, non-goals
- [ADR-006](../adr/ADR-006-api-groups-and-schema.md) — API groups, schema, and the `raw` escape hatch
- [ADR-010](../adr/ADR-010-linux-container.md) — `LinuxContainer`: required `unprivileged`, OS templates by content hash
