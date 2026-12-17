package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// manifest builds an Unstructured from YAML for apply tests.
func manifest(t *testing.T, yamlDoc string) *runtime.Unstructured {
	t.Helper()
	objs, err := runtime.Decode(strings.NewReader(yamlDoc), "test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 {
		t.Fatalf("expected 1 object, got %d", len(objs))
	}
	return objs[0]
}

const newVMManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: new-vm
spec:
  targetNode: pve1
  resources:
    cpu:
      cores: 2
    memory: 1024
  disks:
    - name: scsi0
      size: 16G
      storage: local-lvm
`

// existingVMManifest matches liveConfig()/seededFake() exactly.
const existingVMManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web-server
spec:
  targetNode: pve1
  vmid: 100
  description: test vm
  resources:
    cpu:
      cores: 2
      sockets: 1
      type: host
    memory: 2048
  disks:
    - name: scsi0
      size: 32G
      storage: local-lvm
      format: qcow2
      cache: writeback
  networks:
    - name: net0
      bridge: vmbr0
      model: virtio
      tag: 100
  cloudInit:
    user: admin
    sshKeys:
      - ssh-ed25519 AAAA test@example
    ipConfig: ip=10.0.0.5/24,gw=10.0.0.1
    nameserver: 1.1.1.1
  runStrategy: Always
  startOnBoot: true
  tags: [web, prod]
`

func apply(t *testing.T, f *apitest.Fake, doc string, opts resource.ApplyOptions) (*resource.ApplyResult, error) {
	t.Helper()
	return NewHandler().Apply(context.Background(), f, manifest(t, doc), opts)
}

func TestApplyCreate(t *testing.T) {
	t.Run("without vmid uses next free id", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, newVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated || res.Name != "new-vm" {
			t.Errorf("result = %+v", res)
		}
		if len(f.Creates) != 1 {
			t.Fatalf("Creates = %+v", f.Creates)
		}
		c := f.Creates[0]
		if c.VMID != 105 || c.Node != "pve1" {
			t.Errorf("create call = %+v, want vmid 105 on pve1", c)
		}
		if c.Params["scsi0"] != "local-lvm:16" || c.Params["cores"] != 2 {
			t.Errorf("create params = %+v", c.Params)
		}
	})

	t.Run("with pinned vmid", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(newVMManifest, "targetNode: pve1", "targetNode: pve1\n  vmid: 300", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Creates) != 1 || f.Creates[0].VMID != 300 {
			t.Errorf("Creates = %+v, want vmid 300", f.Creates)
		}
	})

	t.Run("name collision with different vmid errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 999", 1)
		_, err := apply(t, f, doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "100") {
			t.Fatalf("Apply() error = %v, want vmid conflict naming 100", err)
		}
	})
}

func TestApplyClone(t *testing.T) {
	cloneManifest := `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: cloned-vm
spec:
  targetNode: pve2
  clone: web-server
  fullClone: true
  resources:
    cpu:
      cores: 4
    memory: 8192
`
	t.Run("clones then reconfigures", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, cloneManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated {
			t.Errorf("Action = %v", res.Action)
		}
		if len(f.Clones) != 1 {
			t.Fatalf("Clones = %+v", f.Clones)
		}
		cl := f.Clones[0]
		if cl.Src.VMID != 100 || cl.Params["target"] != "pve2" || cl.Params["full"] != 1 || cl.Params["newid"] != 105 {
			t.Errorf("clone call = %+v", cl)
		}
		// The defect this design fixes: post-clone reconfiguration.
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v, want post-clone config PUT", f.Updates)
		}
		up := f.Updates[0]
		if up.Ref.VMID != 105 || up.Params["cores"] != 4 || up.Params["memory"] != 8192 {
			t.Errorf("post-clone update = %+v", up)
		}
	})

	t.Run("declared disks are an error, not a warning", func(t *testing.T) {
		f := seededFake()
		doc := cloneManifest + `
  disks:
    - name: scsi0
      size: 64G
      storage: local-lvm
`
		_, err := apply(t, f, doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "spec.disks") || !strings.Contains(err.Error(), "spec.clone") {
			t.Fatalf("Apply() error = %v, want a clone/disks exclusivity error", err)
		}
		if len(f.Clones) != 0 {
			t.Error("nothing must be created when the manifest is rejected")
		}
	})

	t.Run("missing clone source errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(cloneManifest, "clone: web-server", "clone: ghost-template", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err == nil {
			t.Fatal("Apply() error = nil, want missing source error")
		}
	})
}

func TestApplyUpdate(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff: %+v)", res.Action, res.Diff)
		}
		if len(f.Updates) != 0 || len(f.Creates) != 0 {
			t.Errorf("no mutations expected: updates=%+v creates=%+v", f.Updates, f.Creates)
		}
	})

	t.Run("changed keys only are written", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "cores: 2", "cores: 4", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v", res.Action)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		params := f.Updates[0].Params
		if params["cores"] != 4 {
			t.Errorf("params[cores] = %#v", params["cores"])
		}
		if _, has := params["memory"]; has {
			t.Error("unchanged memory must not be in the PUT payload")
		}
		if res.Diff == nil || len(res.Diff.Entries) != 1 || res.Diff.Entries[0].Key != "cores" {
			t.Errorf("Diff = %+v", res.Diff)
		}
	})

	t.Run("disk grow issues a resize call", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "size: 32G", "size: 64G", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v", res.Action)
		}
		if len(f.Updates) != 0 {
			t.Errorf("Updates = %+v, want none (size-only change)", f.Updates)
		}
		if len(f.Raws) != 1 || f.Raws[0].Method != "PUT" || !strings.HasSuffix(f.Raws[0].Path, "/nodes/pve1/qemu/100/resize") {
			t.Fatalf("Raws = %+v, want one resize PUT", f.Raws)
		}
		if f.Raws[0].Params["disk"] != "scsi0" || f.Raws[0].Params["size"] != "64G" {
			t.Errorf("resize params = %+v", f.Raws[0].Params)
		}
	})

	t.Run("disk shrink errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "size: 32G", "size: 16G", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "shrink") {
			t.Fatalf("Apply() error = %v, want shrink error", err)
		}
	})

	t.Run("disk storage change errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "storage: local-lvm\n      format: qcow2", "storage: other-pool\n      format: qcow2", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "storage") {
			t.Fatalf("Apply() error = %v, want storage error", err)
		}
	})

	t.Run("disk option change rewrites the volume value", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "cache: writeback", "cache: none", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		got, _ := f.Updates[0].Params["scsi0"].(string)
		if !strings.HasPrefix(got, "local-lvm:vm-100-disk-0") || !strings.Contains(got, "cache=none") {
			t.Errorf("scsi0 = %q, want existing volume with cache=none", got)
		}
	})

	t.Run("targetNode mismatch is immutable", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "targetNode: pve1", "targetNode: pve9", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "pve9") {
			t.Fatalf("Apply() error = %v, want immutable targetNode error", err)
		}
	})

	t.Run("a pool the VM is not in errors instead of being ignored", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 100\n  pool: some-pool", 1)
		_, err := apply(t, f, doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "spec.pool") {
			t.Fatalf("Apply() error = %v, want a create-only pool error", err)
		}
		if len(f.Updates) != 0 {
			t.Error("nothing must be written when a create-only field disagrees with live")
		}
	})

	t.Run("a pool the VM is already in is accepted", func(t *testing.T) {
		f := seededFake()
		f.GuestList[0].Pool = "some-pool"
		doc := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 100\n  pool: some-pool", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})

	t.Run("clone provenance is neither warned about nor re-executed", func(t *testing.T) {
		// A cloned VM's steady-state manifest keeps declaring where it
		// came from; re-applying it must be a no-op.
		f := seededFake()
		doc := `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: db
spec:
  targetNode: pve2
  vmid: 101
  clone: some-template
  fullClone: true
  resources:
    cpu:
      cores: 4
    memory: 4096
`
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged || len(res.Warnings) != 0 {
			t.Errorf("result = %+v, want unchanged with no warnings", res)
		}
		if len(f.Clones) != 0 {
			t.Error("an existing VM must never be re-cloned")
		}
	})
}

func TestApplyRaw(t *testing.T) {
	t.Run("raw keys reach the create payload", func(t *testing.T) {
		f := seededFake()
		doc := newVMManifest + `
  raw:
    hookscript: "local:snippets/hook.pl"
    bios: ovmf
`
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Creates) != 1 {
			t.Fatalf("Creates = %+v", f.Creates)
		}
		p := f.Creates[0].Params
		if p["hookscript"] != "local:snippets/hook.pl" || p["bios"] != "ovmf" {
			t.Errorf("create params = %+v", p)
		}
	})

	t.Run("only declared raw keys are diffed and written", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["bios"] = "seabios"
		f.Configs[100]["hotplug"] = "disk,network"
		doc := existingVMManifest + `
  raw:
    bios: ovmf
    hotplug: "disk,network"
`
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Fatalf("Action = %v (diff %+v)", res.Action, res.Diff)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		p := f.Updates[0].Params
		if p["bios"] != "ovmf" {
			t.Errorf("params[bios] = %#v, want ovmf", p["bios"])
		}
		if _, has := p["hotplug"]; has {
			t.Error("unchanged raw key must not be in the PUT payload")
		}
	})

	t.Run("undeclared live keys stay unmanaged", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["hookscript"] = "local:snippets/other.pl"
		res, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})

	t.Run("duplicating a typed key errors", func(t *testing.T) {
		doc := existingVMManifest + `
  raw:
    cores: "8"
    scsi0: "local-lvm:99"
`
		_, err := apply(t, seededFake(), doc, resource.ApplyOptions{})
		if err == nil {
			t.Fatal("Apply() error = nil, want raw conflict error")
		}
		for _, want := range []string{"spec.raw.cores", "spec.raw.scsi0"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
	})
}

func TestApplyRunStrategy(t *testing.T) {
	// existingVMManifest declares Always and vmid 100, which seededFake
	// reports as already running.
	halted := strings.Replace(existingVMManifest, "runStrategy: Always", "runStrategy: Halted", 1)
	manual := strings.Replace(existingVMManifest, "runStrategy: Always", "runStrategy: Manual", 1)
	undeclared := strings.Replace(existingVMManifest, "  runStrategy: Always\n", "", 1)

	t.Run("Always starts a stopped VM", func(t *testing.T) {
		f := seededFake()
		f.GuestList[0].Status = "stopped"
		res, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Starts) != 1 || f.Starts[0].VMID != 100 {
			t.Fatalf("Starts = %+v, want one start of vmid 100", f.Starts)
		}
		// A power transition is a change even when the config matched.
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v, want configured", res.Action)
		}
	})

	t.Run("Always leaves a running VM alone", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Starts) != 0 || res.Action != resource.ActionUnchanged {
			t.Errorf("Starts = %+v, Action = %v", f.Starts, res.Action)
		}
	})

	t.Run("Halted stops a running VM and leaves onboot alone", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, halted, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Stops) != 1 || f.Stops[0].VMID != 100 {
			t.Fatalf("Stops = %+v, want one stop of vmid 100", f.Stops)
		}
		// runStrategy is power only: startOnBoot: true still matches the
		// live onboot=1, so there is no config PUT.
		if len(f.Updates) != 0 {
			t.Errorf("Updates = %+v, want none", f.Updates)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v", res.Action)
		}
	})

	// The cluster row lags behind a start or stop by a few seconds
	// (pvestatd), so runStrategy reads the live status/current (#109).
	t.Run("Always reads the live state, not the lagging cluster row", func(t *testing.T) {
		f := seededFake()
		f.LiveStatus = map[int]string{100: "stopped"} // cluster row still says running
		res, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Starts) != 1 || f.Starts[0].VMID != 100 {
			t.Fatalf("Starts = %+v, want one start of vmid 100", f.Starts)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v, want configured", res.Action)
		}
	})

	t.Run("Halted reads the live state, not the lagging cluster row", func(t *testing.T) {
		f := seededFake()
		f.GuestList[0].Status = "stopped"
		f.LiveStatus = map[int]string{100: "running"} // cluster row still says stopped
		res, err := apply(t, f, halted, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Stops) != 1 || f.Stops[0].VMID != 100 {
			t.Fatalf("Stops = %+v, want one stop of vmid 100", f.Stops)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v, want configured", res.Action)
		}
	})

	t.Run("Manual and omitted do not read status/current", func(t *testing.T) {
		for label, doc := range map[string]string{"explicit": manual, "omitted": undeclared} {
			f := seededFake()
			if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
				t.Fatalf("%s: Apply() error = %v", label, err)
			}
			if len(f.StatusReads) != 0 {
				t.Errorf("%s: status/current reads = %+v, want none", label, f.StatusReads)
			}
		}
	})

	t.Run("a failed status/current read fails the apply", func(t *testing.T) {
		f := seededFake()
		f.Err = map[string]error{"GuestStatus": errors.New("boom")}
		if _, err := apply(t, f, existingVMManifest, resource.ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("Apply() error = %v, want the status read failure", err)
		}
		if len(f.Starts)+len(f.Stops)+len(f.Updates) != 0 {
			t.Errorf("writes after a failed read: %+v %+v %+v", f.Starts, f.Stops, f.Updates)
		}
	})

	t.Run("Manual never touches the power state", func(t *testing.T) {
		for label, doc := range map[string]string{"explicit": manual, "omitted": undeclared} {
			f := seededFake()
			res, err := apply(t, f, doc, resource.ApplyOptions{})
			if err != nil {
				t.Fatalf("%s: Apply() error = %v", label, err)
			}
			if len(f.Starts)+len(f.Stops) != 0 {
				t.Errorf("%s: power calls = %+v %+v", label, f.Starts, f.Stops)
			}
			// startOnBoot: true matches the live onboot=1, so it is not
			// a diff either.
			if res.Action != resource.ActionUnchanged {
				t.Errorf("%s: Action = %v, want unchanged (diff %+v)", label, res.Action, res.Diff)
			}
		}
	})

	t.Run("Always starts a freshly created VM", func(t *testing.T) {
		f := seededFake()
		doc := newVMManifest + "  runStrategy: Always\n"
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Starts) != 1 || f.Starts[0].VMID != 105 {
			t.Errorf("Starts = %+v, want the new vmid started", f.Starts)
		}
		// runStrategy alone does not generate onboot.
		if v, has := f.Creates[0].Params["onboot"]; has {
			t.Errorf("create params onboot = %#v, want absent", v)
		}
	})

	t.Run("server dry-run reports the transition without performing it", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, halted, resource.ApplyOptions{DryRun: resource.DryRunServer})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v", res.Action)
		}
		if len(f.Stops) != 0 {
			t.Error("server dry-run must not change the power state")
		}
	})

	t.Run("invalid value errors", func(t *testing.T) {
		doc := strings.Replace(existingVMManifest, "runStrategy: Always", "runStrategy: RunOnce", 1)
		_, err := apply(t, seededFake(), doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "spec.runStrategy") {
			t.Fatalf("Apply() error = %v, want runStrategy validation error", err)
		}
	})
}

func TestApplyPasswordFrom(t *testing.T) {
	withPassword := func(ref string) string {
		return strings.Replace(newVMManifest, "  disks:",
			"  cloudInit:\n    user: admin\n    passwordFrom: "+ref+"\n  disks:", 1)
	}

	t.Run("env reference reaches cipassword on create", func(t *testing.T) {
		t.Setenv("PVECTL_TEST_VM_PASSWORD", "s3cret")
		f := seededFake()
		if _, err := apply(t, f, withPassword("env:PVECTL_TEST_VM_PASSWORD"), resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if got := f.Creates[0].Params["cipassword"]; got != "s3cret" {
			t.Errorf("cipassword = %#v, want the resolved value", got)
		}
	})

	t.Run("file reference reaches cipassword on create", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "vmpw")
		if err := os.WriteFile(path, []byte("from-file\n"), 0600); err != nil {
			t.Fatal(err)
		}
		f := seededFake()
		if _, err := apply(t, f, withPassword("file:"+path), resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if got := f.Creates[0].Params["cipassword"]; got != "from-file" {
			t.Errorf("cipassword = %#v, want the file contents without the newline", got)
		}
	})

	t.Run("unresolvable reference errors on a real apply", func(t *testing.T) {
		_, err := apply(t, seededFake(), withPassword("env:PVECTL_TEST_VM_MISSING"), resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "passwordFrom") {
			t.Fatalf("Apply() error = %v, want an unresolved secret error", err)
		}
	})

	t.Run("client dry-run warns instead of failing", func(t *testing.T) {
		res, err := apply(t, seededFake(), withPassword("env:PVECTL_TEST_VM_MISSING"),
			resource.ApplyOptions{DryRun: resource.DryRunClient})
		if err != nil {
			t.Fatalf("Apply() error = %v, want the manifest to validate", err)
		}
		if res.Action != resource.ActionValidated {
			t.Errorf("Action = %v", res.Action)
		}
		if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "passwordFrom") {
			t.Errorf("Warnings = %+v, want one unresolvable-reference warning", res.Warnings)
		}
	})

	t.Run("bad syntax fails even under client dry-run", func(t *testing.T) {
		_, err := apply(t, seededFake(), withPassword("hunter2"), resource.ApplyOptions{DryRun: resource.DryRunClient})
		if err == nil || !strings.Contains(err.Error(), "passwordFrom") {
			t.Fatalf("Apply() error = %v, want a syntax error", err)
		}
	})

	t.Run("cipassword stays out of diffs and updates", func(t *testing.T) {
		t.Setenv("PVECTL_TEST_VM_PASSWORD", "s3cret")
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "    user: admin",
			"    user: admin\n    passwordFrom: env:PVECTL_TEST_VM_PASSWORD", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		// The API masks cipassword; the write-only rule keeps the mask
		// from showing up as a permanent diff.
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})

	t.Run("the removed password field points at passwordFrom", func(t *testing.T) {
		doc := strings.Replace(existingVMManifest, "    user: admin", "    user: admin\n    password: hunter2", 1)
		_, err := apply(t, seededFake(), doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "passwordFrom") {
			t.Fatalf("Apply() error = %v, want a hint naming passwordFrom", err)
		}
	})
}

func TestApplyDryRun(t *testing.T) {
	t.Run("client dry-run makes no API calls", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, newVMManifest, resource.ApplyOptions{DryRun: resource.DryRunClient})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionValidated {
			t.Errorf("Action = %v", res.Action)
		}
		if len(f.Creates)+len(f.Updates)+len(f.Clones)+len(f.Raws) != 0 {
			t.Error("client dry-run must not call the API")
		}
	})

	t.Run("server dry-run reports create without writing", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, newVMManifest, resource.ApplyOptions{DryRun: resource.DryRunServer})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated || len(f.Creates) != 0 {
			t.Errorf("result = %+v, creates = %+v", res, f.Creates)
		}
	})

	t.Run("server dry-run reports diff without writing", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "cores: 2", "cores: 8", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{DryRun: resource.DryRunServer})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured || res.Diff == nil || len(res.Diff.Entries) == 0 {
			t.Errorf("result = %+v", res)
		}
		if len(f.Updates) != 0 {
			t.Error("server dry-run must not write")
		}
	})
}

func TestApplyValidation(t *testing.T) {
	invalid := `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: bad-vm
spec:
  resources:
    memory: 0
`
	// Without the server, create and update cannot be told apart, so a
	// client dry-run reports the create-only sizing rules too.
	_, err := apply(t, seededFake(), invalid, resource.ApplyOptions{DryRun: resource.DryRunClient})
	if err == nil {
		t.Fatal("Apply() error = nil, want validation error")
	}
	for _, want := range []string{"targetNode", "cores", "memory"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("validation error %q missing %q", err.Error(), want)
		}
	}

	// A real apply stops at what is wrong with every manifest; sizing
	// is decided only after the live lookup (#71).
	_, err = apply(t, seededFake(), invalid, resource.ApplyOptions{})
	if err == nil || !strings.Contains(err.Error(), "targetNode") {
		t.Fatalf("Apply() error = %v, want the targetNode error", err)
	}
}

func TestApplyUnknownSpecField(t *testing.T) {
	doc := strings.Replace(newVMManifest, "targetNode: pve1", "targetNode: pve1\n  bogusField: true", 1)
	if _, err := apply(t, seededFake(), doc, resource.ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "bogusField") {
		t.Fatalf("Apply() error = %v, want unknown field error", err)
	}
}

func TestHandlerDiff(t *testing.T) {
	h := NewHandler()

	t.Run("existing with change", func(t *testing.T) {
		doc := strings.Replace(existingVMManifest, "cores: 2", "cores: 8", 1)
		res, err := h.Diff(context.Background(), seededFake(), manifest(t, doc))
		if err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
		if len(res.Entries) != 1 || res.Entries[0].Key != "cores" || res.Entries[0].Desired != "8" {
			t.Errorf("Diff = %+v", res.Entries)
		}
	})

	t.Run("missing VM shows all desired keys as additions", func(t *testing.T) {
		res, err := h.Diff(context.Background(), seededFake(), manifest(t, newVMManifest))
		if err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
		if res.Empty() {
			t.Fatal("Diff on missing VM must not be empty")
		}
		for _, e := range res.Entries {
			if e.Current != "" {
				t.Errorf("entry %+v should have empty Current", e)
			}
		}
	})
}

func TestGetYAMLRoundTrip(t *testing.T) {
	// get -o yaml output must decode and apply as unchanged.
	h := NewHandler()
	f := seededFake()
	obj, err := h.Get(context.Background(), f, "web-server", resource.ReadOptions{})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	data, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	res, err := apply(t, f, string(data), resource.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply(get output) error = %v\nyaml:\n%s", err, data)
	}
	if res.Action != resource.ActionUnchanged {
		t.Errorf("round-trip Action = %v, want unchanged (diff %+v)\nyaml:\n%s", res.Action, res.Diff, data)
	}
}

// TestApplyUpdateKeepsUnwrittenNICSubKeys: a config PUT replaces the
// whole netN value, so the sub-keys the manifest does not write — the
// MAC above all — must be carried over from live (ADR-005). Otherwise a
// bridge change quietly hands the VM a new MAC, and with DHCP a new IP.
func TestApplyUpdateKeepsUnwrittenNICSubKeys(t *testing.T) {
	const liveNet0 = "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,firewall=1,queues=4,tag=100"

	t.Run("bridge change keeps the MAC and unwritten options", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		doc := strings.Replace(existingVMManifest, "bridge: vmbr0", "bridge: vmbr1", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		want := "virtio=BC:24:11:AA:BB:CC,bridge=vmbr1,firewall=1,queues=4,tag=100"
		if got := f.Updates[0].Params["net0"]; got != want {
			t.Errorf("net0 = %#v, want %q", got, want)
		}
		if res.Diff == nil || len(res.Diff.Entries) != 1 || res.Diff.Entries[0].Key != "net0" {
			t.Errorf("Diff = %+v, want only net0", res.Diff)
		}
	})

	t.Run("tag change keeps the MAC", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		doc := strings.Replace(existingVMManifest, "tag: 100", "tag: 200", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		want := "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,firewall=1,queues=4,tag=200"
		if got := f.Updates[0].Params["net0"]; got != want {
			t.Errorf("net0 = %#v, want %q", got, want)
		}
	})

	t.Run("model change keeps the MAC under the new model", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		doc := strings.Replace(existingVMManifest, "model: virtio", "model: e1000", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		want := "e1000=BC:24:11:AA:BB:CC,bridge=vmbr0,firewall=1,queues=4,tag=100"
		if got := f.Updates[0].Params["net0"]; got != want {
			t.Errorf("net0 = %#v, want %q", got, want)
		}
	})

	t.Run("a new NIC slot is written as declared", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "      tag: 100\n", "      tag: 100\n    - name: net1\n      bridge: vmbr1\n", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		if got := f.Updates[0].Params["net1"]; got != "virtio,bridge=vmbr1" {
			t.Errorf("net1 = %#v, want the manifest value", got)
		}
	})
}

// TestApplyNICUntagged: `tag: 0` declares "no VLAN tag", which is
// distinct from leaving tag out (unmanaged, live kept as is). Without
// it there is no way to take a tag off through the manifest.
func TestApplyNICUntagged(t *testing.T) {
	const liveNet0 = "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,tag=100"
	untagged := strings.Replace(existingVMManifest, "tag: 100", "tag: 0", 1)
	omitted := strings.Replace(existingVMManifest, "      tag: 100\n", "", 1)

	t.Run("tag 0 removes a live tag and keeps the MAC", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		res, err := apply(t, f, untagged, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Fatalf("Action = %v, want configured", res.Action)
		}
		if res.Diff == nil || len(res.Diff.Entries) != 1 || res.Diff.Entries[0].Key != "net0" {
			t.Fatalf("Diff = %+v, want only net0", res.Diff)
		}
		if e := res.Diff.Entries[0]; !strings.Contains(e.Current, "tag=100") || strings.Contains(e.Desired, "tag") {
			t.Errorf("Diff entry = %+v, want live tag=100 against no tag", e)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		if got := f.Updates[0].Params["net0"]; got != "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0" {
			t.Errorf("net0 = %#v, want the MAC kept and the tag dropped", got)
		}
	})

	t.Run("tag 0 against an untagged NIC is unchanged", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0"
		res, err := apply(t, f, untagged, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})

	t.Run("omitted tag is unmanaged and the live tag stays", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		res, err := apply(t, f, omitted, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})

	t.Run("omitted tag keeps the live tag when another sub-key changes", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		doc := strings.Replace(omitted, "bridge: vmbr0", "bridge: vmbr1", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		if got := f.Updates[0].Params["net0"]; got != "virtio=BC:24:11:AA:BB:CC,bridge=vmbr1,tag=100" {
			t.Errorf("net0 = %#v, want the live tag kept", got)
		}
	})

	t.Run("pvectl diff shows the tag being removed", func(t *testing.T) {
		f := seededFake()
		f.Configs[100]["net0"] = liveNet0
		res, err := NewHandler().Diff(context.Background(), f, manifest(t, untagged))
		if err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
		if len(res.Entries) != 1 || res.Entries[0].Key != "net0" {
			t.Fatalf("Diff = %+v, want only net0", res.Entries)
		}
		var sb strings.Builder
		if err := res.Render(&sb); err != nil {
			t.Fatal(err)
		}
		out := sb.String()
		if !strings.Contains(out, "-net0: model=virtio,bridge=vmbr0,tag=100\n") ||
			!strings.Contains(out, "+net0: model=virtio,bridge=vmbr0\n") {
			t.Errorf("rendered diff =\n%s", out)
		}
	})

	t.Run("a new NIC slot with tag 0 is written without a tag", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(existingVMManifest, "      tag: 100\n",
			"      tag: 100\n    - name: net1\n      bridge: vmbr1\n      tag: 0\n", 1)
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 1 {
			t.Fatalf("Updates = %+v", f.Updates)
		}
		if got := f.Updates[0].Params["net1"]; got != "virtio,bridge=vmbr1" {
			t.Errorf("net1 = %#v, want no tag", got)
		}
	})

	t.Run("create with tag 0 sends no tag", func(t *testing.T) {
		f := seededFake()
		doc := newVMManifest + "  networks:\n    - name: net0\n      bridge: vmbr0\n      tag: 0\n"
		if _, err := apply(t, f, doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Creates) != 1 {
			t.Fatalf("Creates = %+v", f.Creates)
		}
		if got := f.Creates[0].Params["net0"]; got != "virtio,bridge=vmbr0" {
			t.Errorf("net0 = %#v, want no tag", got)
		}
	})

	t.Run("round-trip of an untagged NIC stays unchanged", func(t *testing.T) {
		h := NewHandler()
		f := seededFake()
		f.Configs[100]["net0"] = "virtio=BC:24:11:AA:BB:CC,bridge=vmbr0"
		obj, err := h.Get(context.Background(), f, "web-server", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		data, err := yaml.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "tag:") {
			t.Errorf("get -o yaml of an untagged NIC must not write tag\n%s", data)
		}
		res, err := apply(t, f, string(data), resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply(get output) error = %v", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("round-trip Action = %v, want unchanged (diff %+v)", res.Action, res.Diff)
		}
	})
}

// TestDecodeNICTagZeroVersusOmitted: the two must stay distinguishable
// after decoding, since they mean opposite things.
func TestDecodeNICTagZeroVersusOmitted(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want *int
	}{
		{"omitted", strings.Replace(existingVMManifest, "      tag: 100\n", "", 1), nil},
		{"zero", strings.Replace(existingVMManifest, "tag: 100", "tag: 0", 1), intPtr(0)},
		{"set", existingVMManifest, intPtr(100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := decodeSpec(manifest(t, tc.doc))
			if err != nil {
				t.Fatalf("decodeSpec() error = %v", err)
			}
			got := spec.Networks[0].Tag
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("Tag = %d, want nil", *got)
			case tc.want != nil && (got == nil || *got != *tc.want):
				t.Errorf("Tag = %v, want %d", got, *tc.want)
			}
		})
	}
}

func TestApplyNICTagRange(t *testing.T) {
	for _, tc := range []struct {
		tag     string
		wantErr bool
	}{
		{"-1", true},
		{"0", false},
		{"1", false},
		{"4094", false},
		{"4095", true},
	} {
		t.Run("tag "+tc.tag, func(t *testing.T) {
			doc := strings.Replace(existingVMManifest, "tag: 100", "tag: "+tc.tag, 1)
			_, err := apply(t, seededFake(), doc, resource.ApplyOptions{DryRun: resource.DryRunServer})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "spec.networks[0].tag") {
					t.Errorf("Apply() error = %v, want a spec.networks[0].tag range error", err)
				}
				return
			}
			if err != nil {
				t.Errorf("Apply() error = %v, want nil", err)
			}
		})
	}
}
