// Package apitest provides a stateful in-memory fake of api.Client for
// handler tests. It records every mutating call and keeps a guest list
// consistent enough for create-then-get test flows.
package apitest

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/cyokozai/pvectl/internal/api"
)

// CreateCall records one CreateQemu invocation.
type CreateCall struct {
	Node   string
	VMID   int
	Params map[string]any
}

// UpdateCall records one UpdateQemuConfig invocation.
type UpdateCall struct {
	Ref    api.GuestRef
	Params map[string]any
}

// CloneCall records one CloneQemu invocation.
type CloneCall struct {
	Src    api.GuestRef
	Params map[string]any
}

// RawCall records one RawClient invocation.
type RawCall struct {
	Method string
	Path   string
	Params map[string]any
}

// MigrateCall records one MigrateGuest invocation.
type MigrateCall struct {
	Ref    api.GuestRef
	Target string
	Online bool
}

// ExecCall records one GuestExec invocation.
type ExecCall struct {
	Ref     api.GuestRef
	Command []string
}

// ExecScript programs what the fake's guest agent reports. The zero
// value is a command that exits immediately with status 0.
type ExecScript struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// PollsBeforeExit reports the command as still running for that many
	// GuestExecStatus calls before it exits.
	PollsBeforeExit int
	// NeverExits makes the command run forever, which is what a caller's
	// timeout has to cope with.
	NeverExits bool
	// Signal, when non-zero, reports the command as killed by a signal
	// instead of exiting normally.
	Signal int
}

// Fake implements api.Client in memory.
type Fake struct {
	GuestList   []api.GuestSummary
	Configs     map[int]map[string]any
	NextIDValue int

	// Err injects an error per method name (e.g. "CreateQemu").
	Err map[string]error

	// Exec programs the guest agent's answers for GuestExec.
	Exec ExecScript

	Creates    []CreateCall
	Updates    []UpdateCall
	Clones     []CloneCall
	Deletes    []api.GuestRef
	Starts     []api.GuestRef
	Stops      []api.GuestRef
	Raws       []RawCall
	Migrations []MigrateCall
	Execs      []ExecCall

	// Unlisted holds guests a node already lists but /cluster/resources
	// does not yet: the first seconds after a create (#119). Move a
	// guest here with Unlist. NodeGuests reports GuestList and Unlisted
	// together; NodeGuestsErr is the failure it reports instead, per
	// node, and NodeGuestReads records every call.
	Unlisted       []api.GuestSummary
	NodeGuestsErr  map[string]error
	NodeGuestReads []NodeGuestRead

	// Nodes is what ListNodes reports. Nil is a cluster with no nodes,
	// so a test that reaches ListNodes has to seed it.
	Nodes []api.NodeSummary
	// NodeNetworks is what NodeNetwork reports per node, and
	// NodeNetworkErr the failure it reports instead.
	NodeNetworks   map[string][]api.NodeInterface
	NodeNetworkErr map[string]error
	// Storages is what ListStorage reports per node, and StorageErr the
	// failure it reports instead. ContentErr is what StorageContent
	// reports instead of Volumes, per "node/storage".
	Storages   map[string][]api.StorageSummary
	StorageErr map[string]error
	ContentErr map[string]error

	// LXC and storage (M2). Volumes holds storage content per
	// "node/storage"; seed it with AddVolume.
	LxcCreates []LxcCreateCall
	LxcUpdates []LxcUpdateCall
	Downloads  []DownloadCall
	Volumes    map[string][]api.StorageVolume

	// LiveStatus is what GuestStatus (status/current) reports per vmid,
	// overriding the GuestList row. Setting it apart from the row models
	// the cluster list lagging behind a start or stop (pvestatd).
	// StatusReads records every GuestStatus call.
	LiveStatus  map[int]string
	StatusReads []api.GuestRef

	// Interfaces is what GuestInterfaces reports per vmid, and
	// InterfacesErr the failure it reports instead.
	Interfaces    map[int][]api.GuestInterface
	InterfacesErr map[int]error

	nextPID   int
	execPolls map[int]int

	// mu guards interfaceCalls and NodeGuestReads: GuestInterfaces and
	// NodeGuests are called from several goroutines at once.
	mu             sync.Mutex
	interfaceCalls []int
}

var _ api.Client = (*Fake)(nil)

// AddGuest seeds a guest and its config.
func (f *Fake) AddGuest(g api.GuestSummary, config map[string]any) {
	if g.Type == "" {
		g.Type = "qemu"
	}
	if g.Status == "" {
		g.Status = "stopped"
	}
	f.GuestList = append(f.GuestList, g)
	if f.Configs == nil {
		f.Configs = map[int]map[string]any{}
	}
	if config == nil {
		config = map[string]any{}
	}
	f.Configs[g.VMID] = config
}

func (f *Fake) fail(method string) error {
	if f.Err == nil {
		return nil
	}
	return f.Err[method]
}

func (f *Fake) ListGuests(context.Context) ([]api.GuestSummary, error) {
	if err := f.fail("ListGuests"); err != nil {
		return nil, err
	}
	return append([]api.GuestSummary(nil), f.GuestList...), nil
}

func (f *Fake) FindGuest(ctx context.Context, name string) (*api.GuestRef, error) {
	if err := f.fail("FindGuest"); err != nil {
		return nil, err
	}
	var matches []api.GuestSummary
	for _, g := range f.GuestList {
		if g.Name == name {
			matches = append(matches, g)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("guest %q: %w", name, api.ErrNotFound)
	case 1:
		return &api.GuestRef{VMID: matches[0].VMID, Node: matches[0].Node, Type: matches[0].Type}, nil
	default:
		return nil, fmt.Errorf("guest %q matches several vmids: %w", name, api.ErrAmbiguousName)
	}
}

func (f *Fake) GuestByID(ctx context.Context, vmid int) (*api.GuestRef, error) {
	if err := f.fail("GuestByID"); err != nil {
		return nil, err
	}
	for _, g := range f.GuestList {
		if g.VMID == vmid {
			return &api.GuestRef{VMID: g.VMID, Node: g.Node, Type: g.Type}, nil
		}
	}
	return nil, fmt.Errorf("guest %d: %w", vmid, api.ErrNotFound)
}

func (f *Fake) QemuConfig(ctx context.Context, ref *api.GuestRef) (map[string]any, error) {
	if err := f.fail("QemuConfig"); err != nil {
		return nil, err
	}
	cfg, ok := f.Configs[ref.VMID]
	if !ok {
		return nil, fmt.Errorf("guest %d: %w", ref.VMID, api.ErrNotFound)
	}
	copied := map[string]any{}
	for k, v := range cfg {
		copied[k] = v
	}
	return copied, nil
}

func (f *Fake) CreateQemu(ctx context.Context, node string, vmid int, params map[string]any) error {
	if err := f.fail("CreateQemu"); err != nil {
		return err
	}
	f.Creates = append(f.Creates, CreateCall{Node: node, VMID: vmid, Params: params})
	name, _ := params["name"].(string)
	f.AddGuest(api.GuestSummary{VMID: vmid, Name: name, Node: node, Type: "qemu"}, stringify(params))
	return nil
}

func (f *Fake) UpdateQemuConfig(ctx context.Context, ref *api.GuestRef, params map[string]any) error {
	if err := f.fail("UpdateQemuConfig"); err != nil {
		return err
	}
	f.Updates = append(f.Updates, UpdateCall{Ref: *ref, Params: params})
	cfg := f.Configs[ref.VMID]
	if cfg == nil {
		cfg = map[string]any{}
		if f.Configs == nil {
			f.Configs = map[int]map[string]any{}
		}
		f.Configs[ref.VMID] = cfg
	}
	for k, v := range stringify(params) {
		cfg[k] = v
	}
	if name, ok := params["name"].(string); ok {
		for i := range f.GuestList {
			if f.GuestList[i].VMID == ref.VMID {
				f.GuestList[i].Name = name
			}
		}
	}
	return nil
}

func (f *Fake) CloneQemu(ctx context.Context, src *api.GuestRef, params map[string]any) error {
	if err := f.fail("CloneQemu"); err != nil {
		return err
	}
	f.Clones = append(f.Clones, CloneCall{Src: *src, Params: params})

	newID, _ := params["newid"].(int)
	name, _ := params["name"].(string)
	target, _ := params["target"].(string)
	if target == "" {
		target = src.Node
	}
	config := map[string]any{}
	for k, v := range f.Configs[src.VMID] {
		config[k] = v
	}
	config["name"] = name
	f.AddGuest(api.GuestSummary{VMID: newID, Name: name, Node: target, Type: src.Type}, config)
	return nil
}

func (f *Fake) DeleteGuest(ctx context.Context, ref *api.GuestRef) error {
	if err := f.fail("DeleteGuest"); err != nil {
		return err
	}
	f.Deletes = append(f.Deletes, *ref)
	kept := f.GuestList[:0]
	for _, g := range f.GuestList {
		if g.VMID != ref.VMID {
			kept = append(kept, g)
		}
	}
	f.GuestList = kept
	unlisted := f.Unlisted[:0]
	for _, g := range f.Unlisted {
		if g.VMID != ref.VMID {
			unlisted = append(unlisted, g)
		}
	}
	f.Unlisted = unlisted
	delete(f.Configs, ref.VMID)
	return nil
}

func (f *Fake) StartGuest(ctx context.Context, ref *api.GuestRef) error {
	if err := f.fail("StartGuest"); err != nil {
		return err
	}
	f.Starts = append(f.Starts, *ref)
	f.setStatus(ref.VMID, "running")
	return nil
}

func (f *Fake) StopGuest(ctx context.Context, ref *api.GuestRef) error {
	if err := f.fail("StopGuest"); err != nil {
		return err
	}
	f.Stops = append(f.Stops, *ref)
	f.setStatus(ref.VMID, "stopped")
	return nil
}

// GuestStatus reports LiveStatus when set, else the GuestList row.
func (f *Fake) GuestStatus(ctx context.Context, ref *api.GuestRef) (string, error) {
	f.StatusReads = append(f.StatusReads, *ref)
	if err := f.fail("GuestStatus"); err != nil {
		return "", err
	}
	if s, ok := f.LiveStatus[ref.VMID]; ok {
		return s, nil
	}
	// status/current asks the node, so an Unlisted guest answers too.
	for _, g := range append(append([]api.GuestSummary(nil), f.GuestList...), f.Unlisted...) {
		if g.VMID == ref.VMID {
			return g.Status, nil
		}
	}
	return "", fmt.Errorf("guest %d: %w", ref.VMID, api.ErrNotFound)
}

func (f *Fake) MigrateGuest(ctx context.Context, ref *api.GuestRef, target string, online bool) error {
	if err := f.fail("MigrateGuest"); err != nil {
		return err
	}
	f.Migrations = append(f.Migrations, MigrateCall{Ref: *ref, Target: target, Online: online})
	for i := range f.GuestList {
		if f.GuestList[i].VMID == ref.VMID {
			f.GuestList[i].Node = target
		}
	}
	return nil
}

func (f *Fake) GuestExec(ctx context.Context, ref *api.GuestRef, command []string) (int, error) {
	if err := f.fail("GuestExec"); err != nil {
		return 0, err
	}
	f.Execs = append(f.Execs, ExecCall{Ref: *ref, Command: append([]string(nil), command...)})
	if f.nextPID == 0 {
		f.nextPID = 1000
	}
	pid := f.nextPID
	f.nextPID++
	if f.execPolls == nil {
		f.execPolls = map[int]int{}
	}
	f.execPolls[pid] = f.Exec.PollsBeforeExit
	return pid, nil
}

func (f *Fake) GuestExecStatus(ctx context.Context, ref *api.GuestRef, pid int) (*api.ExecStatus, error) {
	if err := f.fail("GuestExecStatus"); err != nil {
		return nil, err
	}
	if f.Exec.NeverExits {
		return &api.ExecStatus{}, nil
	}
	if remaining := f.execPolls[pid]; remaining > 0 {
		f.execPolls[pid] = remaining - 1
		return &api.ExecStatus{}, nil
	}
	return &api.ExecStatus{
		Exited:   true,
		ExitCode: f.Exec.ExitCode,
		Signal:   f.Exec.Signal,
		Signaled: f.Exec.Signal != 0,
		Stdout:   f.Exec.Stdout,
		Stderr:   f.Exec.Stderr,
	}, nil
}

func (f *Fake) NextID(context.Context) (int, error) {
	if err := f.fail("NextID"); err != nil {
		return 0, err
	}
	if f.NextIDValue == 0 {
		f.NextIDValue = 100
	}
	id := f.NextIDValue
	f.NextIDValue++
	return id, nil
}

func (f *Fake) Raw() api.RawClient { return fakeRaw{f} }

func (f *Fake) setStatus(vmid int, status string) {
	if _, ok := f.LiveStatus[vmid]; ok {
		f.LiveStatus[vmid] = status
	}
	for i := range f.GuestList {
		if f.GuestList[i].VMID == vmid {
			f.GuestList[i].Status = status
		}
	}
	for i := range f.Unlisted {
		if f.Unlisted[i].VMID == vmid {
			f.Unlisted[i].Status = status
		}
	}
}

// stringify converts params the way the real API echoes them back:
// every value becomes its string form.
func stringify(params map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range params {
		switch x := v.(type) {
		case string:
			out[k] = x
		case int:
			out[k] = strconv.Itoa(x)
		default:
			out[k] = fmt.Sprintf("%v", v)
		}
	}
	return out
}

type fakeRaw struct{ f *Fake }

func (r fakeRaw) Get(ctx context.Context, path string) (map[string]any, error) {
	r.f.Raws = append(r.f.Raws, RawCall{Method: "GET", Path: path})
	return map[string]any{}, nil
}

func (r fakeRaw) PostTask(ctx context.Context, path string, params map[string]any) error {
	r.f.Raws = append(r.f.Raws, RawCall{Method: "POST", Path: path, Params: params})
	return nil
}

func (r fakeRaw) PutTask(ctx context.Context, path string, params map[string]any) error {
	r.f.Raws = append(r.f.Raws, RawCall{Method: "PUT", Path: path, Params: params})
	return nil
}

func (r fakeRaw) DeleteTask(ctx context.Context, path string) error {
	r.f.Raws = append(r.f.Raws, RawCall{Method: "DELETE", Path: path})
	return nil
}

// --- LXC and storage (M2, ADR-010) ---

// LxcCreateCall records one CreateLxc invocation. Params are kept as
// sent, create-only keys (password, ssh-public-keys) included.
type LxcCreateCall struct {
	Node   string
	VMID   int
	Params map[string]any
}

// LxcUpdateCall records one UpdateLxcConfig invocation.
type LxcUpdateCall struct {
	Ref    api.GuestRef
	Params map[string]any
}

// DownloadCall records one DownloadURL invocation.
type DownloadCall struct {
	Node    string
	Storage string
	Params  map[string]any
}

// lxcCreateOnly are the create parameters Proxmox VE consumes without
// writing them to the container config.
var lxcCreateOnly = map[string]bool{
	"ostemplate":      true,
	"password":        true,
	"ssh-public-keys": true,
	"storage":         true,
	"pool":            true,
	"start":           true,
}

// AddVolume seeds a volume into a node's storage.
func (f *Fake) AddVolume(node, storage string, v api.StorageVolume) {
	if f.Volumes == nil {
		f.Volumes = map[string][]api.StorageVolume{}
	}
	key := node + "/" + storage
	f.Volumes[key] = append(f.Volumes[key], v)
}

func (f *Fake) LxcConfig(ctx context.Context, ref *api.GuestRef) (map[string]any, error) {
	if err := f.fail("LxcConfig"); err != nil {
		return nil, err
	}
	cfg, ok := f.Configs[ref.VMID]
	if !ok || !f.isLxc(ref.VMID) {
		return nil, fmt.Errorf("container %d: %w", ref.VMID, api.ErrNotFound)
	}
	copied := map[string]any{}
	for k, v := range cfg {
		copied[k] = v
	}
	return copied, nil
}

func (f *Fake) CreateLxc(ctx context.Context, node string, vmid int, params map[string]any) error {
	if err := f.fail("CreateLxc"); err != nil {
		return err
	}
	f.LxcCreates = append(f.LxcCreates, LxcCreateCall{Node: node, VMID: vmid, Params: params})
	config := stringify(params)
	for k := range lxcCreateOnly {
		delete(config, k)
	}
	hostname, _ := params["hostname"].(string)
	// The pool is not in the config but shows up in the cluster row.
	pool, _ := params["pool"].(string)
	f.AddGuest(api.GuestSummary{VMID: vmid, Name: hostname, Node: node, Type: "lxc", Pool: pool}, config)
	return nil
}

func (f *Fake) UpdateLxcConfig(ctx context.Context, ref *api.GuestRef, params map[string]any) error {
	if err := f.fail("UpdateLxcConfig"); err != nil {
		return err
	}
	f.LxcUpdates = append(f.LxcUpdates, LxcUpdateCall{Ref: *ref, Params: params})
	if f.Configs == nil {
		f.Configs = map[int]map[string]any{}
	}
	cfg := f.Configs[ref.VMID]
	if cfg == nil {
		cfg = map[string]any{}
		f.Configs[ref.VMID] = cfg
	}
	for k, v := range stringify(params) {
		cfg[k] = v
	}
	if hostname, ok := params["hostname"].(string); ok {
		for i := range f.GuestList {
			if f.GuestList[i].VMID == ref.VMID {
				f.GuestList[i].Name = hostname
			}
		}
	}
	return nil
}

func (f *Fake) ListNodes(context.Context) ([]api.NodeSummary, error) {
	if err := f.fail("ListNodes"); err != nil {
		return nil, err
	}
	return append([]api.NodeSummary(nil), f.Nodes...), nil
}

// NodeGuestRead records one NodeGuests invocation.
type NodeGuestRead struct {
	Node string
	Type string
}

// Unlist takes the guest out of the cluster list (ListGuests) while the
// node lists and its config keep it, as Proxmox does until pvestatd
// catches up with a guest created a moment ago (#119).
func (f *Fake) Unlist(vmid int) {
	kept := f.GuestList[:0]
	for _, g := range f.GuestList {
		if g.VMID == vmid {
			f.Unlisted = append(f.Unlisted, g)
			continue
		}
		kept = append(kept, g)
	}
	f.GuestList = kept
}

func (f *Fake) NodeGuests(_ context.Context, node, guestType string) ([]api.GuestSummary, error) {
	f.mu.Lock()
	f.NodeGuestReads = append(f.NodeGuestReads, NodeGuestRead{Node: node, Type: guestType})
	f.mu.Unlock()
	if err := f.fail("NodeGuests"); err != nil {
		return nil, err
	}
	if err := f.NodeGuestsErr[node]; err != nil {
		return nil, err
	}
	var out []api.GuestSummary
	for _, list := range [][]api.GuestSummary{f.GuestList, f.Unlisted} {
		for _, g := range list {
			if g.Node == node && g.Type == guestType {
				status := g.Status
				if live, ok := f.LiveStatus[g.VMID]; ok {
					status = live
				}
				out = append(out, api.GuestSummary{VMID: g.VMID, Name: g.Name, Node: g.Node, Type: g.Type, Status: status,
					MaxCPU: g.MaxCPU, MaxMem: g.MaxMem, MaxDisk: g.MaxDisk, Uptime: g.Uptime})
			}
		}
	}
	return out, nil
}

func (f *Fake) NodeNetwork(_ context.Context, node, _ string) ([]api.NodeInterface, error) {
	if err := f.fail("NodeNetwork"); err != nil {
		return nil, err
	}
	if err := f.NodeNetworkErr[node]; err != nil {
		return nil, err
	}
	return append([]api.NodeInterface(nil), f.NodeNetworks[node]...), nil
}

func (f *Fake) ListStorage(_ context.Context, node string) ([]api.StorageSummary, error) {
	if err := f.fail("ListStorage"); err != nil {
		return nil, err
	}
	if err := f.StorageErr[node]; err != nil {
		return nil, err
	}
	return append([]api.StorageSummary(nil), f.Storages[node]...), nil
}

func (f *Fake) StorageContent(ctx context.Context, node, storage, content string) ([]api.StorageVolume, error) {
	if err := f.fail("StorageContent"); err != nil {
		return nil, err
	}
	if err := f.ContentErr[node+"/"+storage]; err != nil {
		return nil, err
	}
	var out []api.StorageVolume
	for _, v := range f.Volumes[node+"/"+storage] {
		if content == "" || v.Content == content {
			out = append(out, v)
		}
	}
	return out, nil
}

// DownloadURL records the call and, like a finished download task,
// makes "{storage}:{content}/{filename}" appear in StorageContent.
func (f *Fake) DownloadURL(ctx context.Context, node, storage string, params map[string]any) error {
	if err := f.fail("DownloadURL"); err != nil {
		return err
	}
	f.Downloads = append(f.Downloads, DownloadCall{Node: node, Storage: storage, Params: params})
	content := fmt.Sprintf("%v", params["content"])
	filename := fmt.Sprintf("%v", params["filename"])
	f.AddVolume(node, storage, api.StorageVolume{
		VolID:   fmt.Sprintf("%s:%s/%s", storage, content, filename),
		Content: content,
	})
	return nil
}

func (f *Fake) isLxc(vmid int) bool {
	for _, g := range append(append([]api.GuestSummary(nil), f.GuestList...), f.Unlisted...) {
		if g.VMID == vmid {
			return g.Type == "lxc"
		}
	}
	return false
}

// GuestInterfaces implements api.Client. Safe for concurrent use.
func (f *Fake) GuestInterfaces(ctx context.Context, ref *api.GuestRef) ([]api.GuestInterface, error) {
	f.mu.Lock()
	f.interfaceCalls = append(f.interfaceCalls, ref.VMID)
	f.mu.Unlock()
	if err := f.fail("GuestInterfaces"); err != nil {
		return nil, err
	}
	if err := f.InterfacesErr[ref.VMID]; err != nil {
		return nil, err
	}
	return f.Interfaces[ref.VMID], nil
}

// InterfaceCalls returns the vmids GuestInterfaces was asked about, in
// call order.
func (f *Fake) InterfaceCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.interfaceCalls...)
}
