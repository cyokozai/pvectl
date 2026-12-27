// Package pvefake is an in-memory fake of the Proxmox VE REST API
// (/api2/json) for tests. It speaks just enough of the protocol for the
// Telmate SDK: ticket login, API token auth, cluster resources, qemu
// and lxc config CRUD, lifecycle endpoints, storage content listing and
// download-url, and the async task status endpoint.
package pvefake

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Guest is one qemu VM or lxc container held by the fake cluster.
type Guest struct {
	VMID   int
	Name   string
	Node   string
	Type   string // qemu | lxc
	Status string // running | stopped
	// ClusterStatus, when non-empty, is what /cluster/resources reports
	// instead of Status. It models pvestatd lagging a few seconds behind
	// a start or stop: status/current always answers Status. Start and
	// stop leave it alone; set it with SetClusterStatus. "unknown" is
	// the row of a guest pvestatd has not measured yet: no name, no
	// sizing.
	ClusterStatus string
	// ClusterName, when non-empty, is the name /cluster/resources reports
	// instead of Name: Proxmox's placeholder for a new guest (#127), or
	// the old name of a guest renamed a moment ago.
	ClusterName string
	// Unlisted keeps the guest out of /cluster/resources while the
	// node's own guest list and its config have it: the first seconds
	// after a create, before pvestatd sees it (#119).
	Unlisted bool
	// AlsoListedOn, when non-empty, is a second node whose own guest
	// list has the guest too: a migration read on the source before the
	// move and on the target after it (#152).
	AlsoListedOn string
	// ConfigMissing answers GET .../config as for a guest without a
	// config file, while the lists still have it: a create not finished
	// yet, or a guest just deleted (#155).
	ConfigMissing bool
	// Pool is the resource pool the guest was created into.
	Pool   string
	Config map[string]any

	// Usage is what /cluster/resources reports beyond the sizing it
	// derives from Config.
	Usage Usage
	// Interfaces is the guest's network as seen from inside: what the
	// QEMU guest agent answers to network-get-interfaces for a VM, and
	// what /lxc/{vmid}/interfaces answers for a container.
	Interfaces []Interface
	// Agent programs how a VM's guest agent answers. The zero value
	// answers whenever the config enables the agent and the VM runs.
	Agent AgentState
	// AgentDelay holds every agent answer (and the lxc interfaces
	// answer) back this long, or until the client gives up.
	AgentDelay time.Duration
}

// Usage is the observed load /cluster/resources reports for a guest.
type Usage struct {
	CPU     float64 // fraction of maxcpu
	Mem     uint64  // bytes
	Disk    uint64  // bytes
	MaxDisk uint64  // bytes
	NetIn   uint64  // bytes since start
	NetOut  uint64  // bytes since start
	// DiskRead and DiskWrite are bytes since start.
	DiskRead  uint64
	DiskWrite uint64
	HAState   string // hastate: started, stopped, ... ("" = not HA-managed)
	Lock      string // lock: backup, migrate, ...
}

// Interface is one network interface inside a guest.
type Interface struct {
	Name string
	MAC  string
	// IPs are CIDRs, e.g. "192.0.2.10/24" or "2001:db8::10/64".
	IPs []string
}

// AgentState is how a VM's guest agent answers, beyond the two
// failures Proxmox VE decides from the config and the power state
// ("No QEMU guest agent configured", "VM n is not running").
type AgentState int

// Agent states.
const (
	// AgentAnswers is the zero value: the agent answers.
	AgentAnswers AgentState = iota
	// AgentNotRunning answers the way Proxmox VE does once its 3 second
	// guest-ping went unanswered: "QEMU guest agent is not running".
	AgentNotRunning
	// AgentForbidden answers HTTP 403 with no message, as Proxmox VE
	// does for a token without VM.GuestAgent.Audit.
	AgentForbidden
	// AgentPlainError answers a plain-text HTTP 500, which the SDK
	// counts as retryable.
	AgentPlainError
)

// Server is a fake Proxmox VE API server.
type Server struct {
	*httptest.Server

	mu     sync.Mutex
	guests map[int]*Guest
	nextID int
	// failNext maps an operation (create, clone, update, delete, start,
	// stop) to a task exit status; the next matching task fails with it.
	failNext  map[string]string
	afterNext map[string]func() // operation -> see AfterNext
	// Token, when set, is the only accepted PVEAPIToken value.
	Token string
	// VerifyOSTemplate makes an lxc create fail unless its ostemplate is
	// on the node's storage, as a real node does. Off by default so the
	// api layer's tests can create without seeding storage.
	VerifyOSTemplate bool
	// downloadDenied, when set, answers download-url with HTTP 403.
	downloadDenied bool
	// macSeq numbers the MAC addresses the fake hands out.
	macSeq int

	taskSeq     int
	taskResults map[string]string // upid -> exitstatus
	// dropTaskStatus and refuseTaskStatus script failures of the task
	// status read (#136).
	dropTaskStatus   int
	refuseTaskStatus int

	exec         ExecScript
	execRuns     map[int]int // pid -> remaining "still running" reads
	execPID      int
	execCommands [][]string
	agentError   string

	// nodes is what GET /nodes reports, in AddNode order.
	nodes []Node

	// volumes holds storage content per "node/storage".
	volumes   map[string][]Volume
	downloads []map[string]any

	requests []string // "METHOD /path", in arrival order

	// quit is closed by Close so delayed answers stop waiting.
	quit     chan struct{}
	quitOnce sync.Once
}

// Volume is one row of /nodes/{node}/storage/{storage}/content.
type Volume struct {
	VolID   string
	Content string // vztmpl | iso | images | import ...
	Format  string
	Size    uint64
}

// ExecScript programs how the fake's QEMU guest agent behaves. The zero
// value is a command that exits immediately with status 0.
type ExecScript struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// PollsBeforeExit reports the command as still running for that many
	// exec-status reads before it reports the exit code.
	PollsBeforeExit int
	// NeverExits makes exec-status always report the command as running,
	// which is what a client-side timeout has to cope with.
	NeverExits bool
	// StatusHTTPError, when non-empty, makes exec-status answer with a
	// plain-text HTTP 500 carrying this message instead of a JSON body.
	// The distinction matters: proxmox-api-go treats a JSON error body
	// as final but a non-JSON one as retryable, and the retryable path
	// is the one that sleeps between attempts.
	StatusHTTPError string
}

// FakeVersion is what GET /version reports.
const FakeVersion = "8.2.4"

// New starts a fake server. Call Close when done.
func New() *Server {
	s := &Server{
		guests:      map[int]*Guest{},
		nextID:      100,
		failNext:    map[string]string{},
		afterNext:   map[string]func(){},
		taskResults: map[string]string{},
		execRuns:    map[int]int{},
		execPID:     1000,
		volumes:     map[string][]Volume{},
		quit:        make(chan struct{}),
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// Close releases any delayed answer still waiting, then shuts the
// server down. httptest waits for running handlers, so without the
// release a long AgentDelay would hold every test's cleanup.
func (s *Server) Close() {
	s.quitOnce.Do(func() { close(s.quit) })
	s.Server.Close()
}

// URL returns the base URL including the /api2/json prefix.
func (s *Server) URL() string { return s.Server.URL + "/api2/json" }

// AddGuest seeds a guest into the fake cluster.
func (s *Server) AddGuest(g Guest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.Config == nil {
		g.Config = map[string]any{}
	}
	if g.Type == "" {
		g.Type = "qemu"
	}
	if g.Status == "" {
		g.Status = "stopped"
	}
	copied := g
	s.guests[g.VMID] = &copied
	if g.VMID >= s.nextID {
		s.nextID = g.VMID + 1
	}
}

// Guest returns a copy of the guest with the given vmid, or nil.
func (s *Server) Guest(vmid int) *Guest {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.guests[vmid]
	if !ok {
		return nil
	}
	copied := *g
	copied.Config = map[string]any{}
	for k, v := range g.Config {
		copied.Config[k] = v
	}
	return &copied
}

// SetClusterStatus makes /cluster/resources report status for vmid
// while status/current keeps answering the guest's real Status: the
// window right after a start or stop, before pvestatd catches up.
func (s *Server) SetClusterStatus(vmid int, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g, ok := s.guests[vmid]; ok {
		g.ClusterStatus = status
	}
}

// FailNext makes the next task of the given operation fail with the
// given exit status (e.g. "unable to create VM - disk full").
func (s *Server) FailNext(op, exitStatus string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext[op] = exitStatus
}

// AfterNext runs change once the next task of the given operation is
// done, before its answer is sent: somebody else at work on the cluster
// while a command runs. change may call the Server's methods. The
// operation "list" is no task but the read of a node's own guest list,
// whose answer is the one from before the change.
func (s *Server) AfterNext(op string, change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.afterNext[op] = change
}

// SetExec programs the guest agent's answers for subsequent
// /agent/exec calls.
func (s *Server) SetExec(script ExecScript) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exec = script
}

// SetAgentUnavailable makes the agent endpoints fail the way Proxmox VE
// does when the guest agent is switched off or not running. An empty
// message clears the failure.
func (s *Server) SetAgentUnavailable(message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agentError = message
}

// ExecCommands returns every command the guest agent was asked to run,
// in order, so tests can assert the endpoint was actually reached.
func (s *Server) ExecCommands() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, len(s.execCommands))
	copy(out, s.execCommands)
	return out
}

// fakeTicket is the auth ticket issued by the fake /access/ticket endpoint.
const fakeTicket = "PVE:fake-ticket"

var (
	rxConfig = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/config$`)
	rxClone  = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/clone$`)
	rxGuest  = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)$`)
	rxStatus = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/status/(start|stop)$`)
	rxStCur  = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/status/current$`)
	rxCreate = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)$`)
	rxTask   = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/tasks/([^/]+)/status$`)
	rxResize = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/resize$`)
	rxMigr   = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/(qemu|lxc)/(\d+)/migrate$`)
	rxExec   = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/qemu/(\d+)/agent/exec$`)
	rxExecSt = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/qemu/(\d+)/agent/exec-status$`)
	rxAgtNet = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/qemu/(\d+)/agent/network-get-interfaces$`)
	rxLxcIfs = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/lxc/(\d+)/interfaces$`)
	// rxDiskKey matches the config keys that carry a disk volume: qemu
	// buses, and the lxc root filesystem and mount points.
	rxDiskKey = regexp.MustCompile(`^((scsi|virtio|sata|ide)\d+|rootfs|mp\d+)$`)
)

// Node endpoints (#73: the read-only Node kind).
var rxNodeNet = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/network$`)

// Storage endpoints (M2: LXC os templates).
var (
	rxStList     = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/storage$`)
	rxStContent  = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/storage/([^/]+)/content$`)
	rxStDownload = regexp.MustCompile(`^/api2/json/nodes/([^/]+)/storage/([^/]+)/download-url$`)
)

// Requests returns every request the fake handled, as "METHOD /path",
// so a test can assert which endpoint a code path actually reached.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// SawRequest reports whether any handled request matches "METHOD /path".
func (s *Server) SawRequest(method, path string) bool {
	return slices.Contains(s.Requests(), method+" "+path)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()

	if r.URL.Path == "/api2/json/access/ticket" && r.Method == http.MethodPost {
		s.handleTicket(w, r)
		return
	}
	if !s.authorized(r) {
		http.Error(w, "authentication failure", http.StatusUnauthorized)
		return
	}

	path := r.URL.Path
	switch {
	case path == "/api2/json/version" && r.Method == http.MethodGet:
		writeData(w, map[string]any{"version": FakeVersion, "release": "8.2", "repoid": "fake"})
	case path == "/api2/json/cluster/resources":
		s.handleResources(w, r)
	case path == "/api2/json/nodes" && r.Method == http.MethodGet:
		s.handleNodes(w)
	case path == "/api2/json/cluster/nextid":
		s.mu.Lock()
		id := s.nextID
		s.mu.Unlock()
		writeData(w, strconv.Itoa(id))
	case rxTask.MatchString(path):
		s.handleTaskStatus(w, r)
	case rxConfig.MatchString(path):
		s.handleConfig(w, r)
	case rxResize.MatchString(path) && r.Method == http.MethodPut:
		s.handleResize(w, r)
	case rxMigr.MatchString(path) && r.Method == http.MethodPost:
		s.handleMigrate(w, r)
	case rxExec.MatchString(path) && r.Method == http.MethodPost:
		s.handleAgentExec(w, r)
	case rxExecSt.MatchString(path) && r.Method == http.MethodGet:
		s.handleAgentExecStatus(w, r)
	case rxAgtNet.MatchString(path) && r.Method == http.MethodGet:
		s.handleAgentNetwork(w, r)
	case rxLxcIfs.MatchString(path) && r.Method == http.MethodGet:
		s.handleLxcInterfaces(w, r)
	case rxClone.MatchString(path) && r.Method == http.MethodPost:
		s.handleClone(w, r)
	case rxStCur.MatchString(path) && r.Method == http.MethodGet:
		s.handleStatusCurrent(w, r)
	case rxStatus.MatchString(path) && r.Method == http.MethodPost:
		s.handleLifecycle(w, r)
	case rxCreate.MatchString(path) && r.Method == http.MethodGet:
		s.handleNodeGuests(w, r)
	case rxCreate.MatchString(path) && r.Method == http.MethodPost:
		s.handleCreate(w, r)
	case rxGuest.MatchString(path) && r.Method == http.MethodDelete:
		s.handleDelete(w, r)
	case rxNodeNet.MatchString(path) && r.Method == http.MethodGet:
		s.handleNodeNetwork(w, r)
	case rxStList.MatchString(path) && r.Method == http.MethodGet:
		s.handleStorageList(w, r)
	case rxStContent.MatchString(path) && r.Method == http.MethodGet:
		s.handleStorageContent(w, r)
	case rxStDownload.MatchString(path) && r.Method == http.MethodPost:
		s.handleDownloadURL(w, r)
	default:
		http.Error(w, fmt.Sprintf("no handler for %s %s", r.Method, path), http.StatusNotImplemented)
	}
}

func (s *Server) authorized(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "PVEAPIToken=") {
		return s.Token == "" || auth == "PVEAPIToken="+s.Token
	}
	// Ticket auth: the SDK sends "Authorization: PVEAuthCookie=<ticket>".
	if strings.HasPrefix(auth, "PVEAuthCookie=") {
		return strings.TrimPrefix(auth, "PVEAuthCookie=") == fakeTicket
	}
	if _, err := r.Cookie("PVEAuthCookie"); err == nil {
		return true
	}
	return false
}

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	// The SDK sends a url-encoded body without a Content-Type header,
	// so parse the body directly instead of relying on ParseForm.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "authentication failure", http.StatusUnauthorized)
		return
	}
	values, err := url.ParseQuery(string(body))
	if err != nil || values.Get("username") == "" || values.Get("password") == "" {
		http.Error(w, "authentication failure", http.StatusUnauthorized)
		return
	}
	writeData(w, map[string]any{
		"ticket":              fakeTicket,
		"CSRFPreventionToken": "fake-csrf",
		"username":            values.Get("username"),
	})
}

func (s *Server) handleResources(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]any, 0, len(s.guests))
	for _, g := range s.guests {
		if g.Unlisted {
			continue
		}
		status := g.Status
		if g.ClusterStatus != "" {
			status = g.ClusterStatus
		}
		row := map[string]any{
			"id":     fmt.Sprintf("%s/%d", g.Type, g.VMID),
			"vmid":   float64(g.VMID),
			"name":   cmp.Or(g.ClusterName, g.Name),
			"node":   g.Node,
			"type":   g.Type,
			"status": status,
			// Proxmox VE reports sizing from the config: maxcpu is the
			// vCPU count (sockets x cores, or vcpus when set), maxmem is
			// in bytes, and uptime counts only while the guest runs.
			"maxcpu": float64(maxCPU(g.Config)),
			"maxmem": float64(configInt(g.Config, "memory")) * (1 << 20),
			"uptime": float64(0),
		}
		if status == "running" {
			row["uptime"] = float64(3600)
		}
		if status == "unknown" {
			for _, key := range []string{"name", "maxcpu", "maxmem", "uptime"} {
				delete(row, key)
			}
		}
		if g.Pool != "" {
			row["pool"] = g.Pool
		}
		row["cpu"] = g.Usage.CPU
		row["mem"] = float64(g.Usage.Mem)
		row["disk"] = float64(g.Usage.Disk)
		row["maxdisk"] = float64(g.Usage.MaxDisk)
		row["netin"] = float64(g.Usage.NetIn)
		row["netout"] = float64(g.Usage.NetOut)
		row["diskread"] = float64(g.Usage.DiskRead)
		row["diskwrite"] = float64(g.Usage.DiskWrite)
		row["template"] = float64(configInt(g.Config, "template"))
		if g.Usage.HAState != "" {
			row["hastate"] = g.Usage.HAState
		}
		if g.Usage.Lock != "" {
			row["lock"] = g.Usage.Lock
		}
		if tags, ok := g.Config["tags"]; ok && fmt.Sprintf("%v", tags) != "" {
			row["tags"] = fmt.Sprintf("%v", tags)
		}
		list = append(list, row)
	}
	writeData(w, list)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	m := rxConfig.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])

	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		g, ok := s.guests[vmid]
		var config map[string]any
		missing := ok && g.ConfigMissing
		if ok {
			config = map[string]any{}
			for k, v := range g.Config {
				config[k] = v
			}
		}
		s.mu.Unlock()
		if missing {
			dir := "qemu-server"
			if m[2] == "lxc" {
				dir = "lxc"
			}
			writeAPIError(w, fmt.Sprintf("Configuration file 'nodes/%s/%s/%d.conf' does not exist", m[1], dir, vmid))
			return
		}
		if !ok {
			if m[2] == "lxc" {
				// A JSON error body, as Proxmox VE sends: the SDK treats it
				// as final instead of retrying with sleeps in between.
				writeAPIError(w, fmt.Sprintf("Configuration file 'nodes/%s/lxc/%d.conf' does not exist", m[1], vmid))
				return
			}
			http.Error(w, fmt.Sprintf("Configuration file 'nodes/%s/qemu-server/%d.conf' does not exist", m[1], vmid), http.StatusInternalServerError)
			return
		}
		writeData(w, config)
	case http.MethodPut:
		params := formParams(r)
		if m[2] == "qemu" && !checkSSHKeys(w, params) {
			return
		}
		s.mu.Lock()
		g, ok := s.guests[vmid]
		if ok {
			for k, v := range params {
				g.Config[k] = v
			}
			stripDescription(g.Config)
			materializeDisks(vmid, g.Config)
			if g.Type == "lxc" {
				s.materializeNICs(params, g.Config)
			}
			if name, has := params[nameKey(g.Type)]; has {
				g.Name = fmt.Sprintf("%v", name)
			}
		}
		s.mu.Unlock()
		if !ok {
			http.Error(w, "does not exist", http.StatusInternalServerError)
			return
		}
		if m[2] == "lxc" {
			// Proxmox VE applies an lxc config PUT synchronously and
			// answers "data": null rather than a UPID.
			writeData(w, nil)
			return
		}
		s.finishTask(w, m[1], "update")
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	m := rxCreate.FindStringSubmatch(r.URL.Path)
	node, typ := m[1], m[2]
	params := formParams(r)

	vmid, err := strconv.Atoi(fmt.Sprintf("%v", params["vmid"]))
	if err != nil {
		http.Error(w, "invalid vmid", http.StatusBadRequest)
		return
	}
	if typ == "qemu" && !checkSSHKeys(w, params) {
		return
	}

	s.mu.Lock()
	if _, exists := s.guests[vmid]; exists {
		s.mu.Unlock()
		http.Error(w, fmt.Sprintf("unable to create VM %d - VM %d already exists", vmid, vmid), http.StatusInternalServerError)
		return
	}
	if typ == "lxc" && s.VerifyOSTemplate {
		template := fmt.Sprintf("%v", params["ostemplate"])
		if !s.hasVolume(node, template) {
			s.mu.Unlock()
			writeAPIError(w, fmt.Sprintf("unable to create CT %d - volume '%s' does not exist", vmid, template))
			return
		}
	}
	config := map[string]any{}
	for k, v := range params {
		if k == "vmid" || (typ == "lxc" && lxcCreateOnly[k]) {
			continue
		}
		config[k] = v
	}
	stripDescription(config)
	materializeDisks(vmid, config)
	if typ == "lxc" {
		s.materializeNICs(config, config)
	}
	pool := ""
	if p, has := params["pool"]; has {
		pool = fmt.Sprintf("%v", p)
	}
	s.guests[vmid] = &Guest{
		VMID:   vmid,
		Name:   fmt.Sprintf("%v", params[nameKey(typ)]),
		Node:   node,
		Type:   typ,
		Status: "stopped",
		Pool:   pool,
		Config: config,
	}
	if vmid >= s.nextID {
		s.nextID = vmid + 1
	}
	s.mu.Unlock()

	s.finishTask(w, node, "create")
}

func (s *Server) handleClone(w http.ResponseWriter, r *http.Request) {
	m := rxClone.FindStringSubmatch(r.URL.Path)
	node := m[1]
	srcID, _ := strconv.Atoi(m[3])
	params := formParams(r)

	newID, err := strconv.Atoi(fmt.Sprintf("%v", params["newid"]))
	if err != nil {
		http.Error(w, "invalid newid", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	src, ok := s.guests[srcID]
	if !ok {
		s.mu.Unlock()
		http.Error(w, "source does not exist", http.StatusInternalServerError)
		return
	}
	config := map[string]any{}
	for k, v := range src.Config {
		config[k] = v
	}
	target := node
	if t, has := params["target"]; has {
		target = fmt.Sprintf("%v", t)
	}
	name := src.Name + "-clone"
	if n, has := params["name"]; has {
		name = fmt.Sprintf("%v", n)
	}
	config["name"] = name
	s.guests[newID] = &Guest{
		VMID:   newID,
		Name:   name,
		Node:   target,
		Type:   src.Type,
		Status: "stopped",
		Config: config,
	}
	if newID >= s.nextID {
		s.nextID = newID + 1
	}
	s.mu.Unlock()

	s.finishTask(w, node, "clone")
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	m := rxGuest.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])

	s.mu.Lock()
	_, ok := s.guests[vmid]
	delete(s.guests, vmid)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "does not exist", http.StatusInternalServerError)
		return
	}
	s.finishTask(w, m[1], "delete")
}

// handleStatusCurrent answers GET .../status/current with the guest's
// real power state, which Proxmox VE reads directly rather than from
// the pvestatd cache behind /cluster/resources.
func (s *Server) handleStatusCurrent(w http.ResponseWriter, r *http.Request) {
	m := rxStCur.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])

	s.mu.Lock()
	g, ok := s.guests[vmid]
	var row map[string]any
	if ok && g.Node == m[1] && g.Type == m[2] {
		row = map[string]any{"vmid": float64(g.VMID), "name": g.Name, "status": g.Status}
	}
	s.mu.Unlock()
	if row == nil {
		writeAPIError(w, fmt.Sprintf("Configuration file 'nodes/%s/%s/%d.conf' does not exist", m[1], m[2], vmid))
		return
	}
	writeData(w, row)
}

func (s *Server) handleLifecycle(w http.ResponseWriter, r *http.Request) {
	m := rxStatus.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])
	op := m[4]

	s.mu.Lock()
	g, ok := s.guests[vmid]
	if ok {
		if op == "start" {
			g.Status = "running"
		} else {
			g.Status = "stopped"
		}
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, "does not exist", http.StatusInternalServerError)
		return
	}
	s.finishTask(w, m[1], op)
}

func (s *Server) handleResize(w http.ResponseWriter, r *http.Request) {
	m := rxResize.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])
	params := formParams(r)
	disk := fmt.Sprintf("%v", params["disk"])
	size := fmt.Sprintf("%v", params["size"])

	s.mu.Lock()
	g, ok := s.guests[vmid]
	var failure string
	switch {
	case !ok:
		failure = "does not exist"
	default:
		current, has := g.Config[disk]
		if !has {
			failure = fmt.Sprintf("disk '%s' does not exist", disk)
			break
		}
		resized, err := resizeDiskValue(fmt.Sprintf("%v", current), size)
		if err != nil {
			failure = err.Error()
			break
		}
		g.Config[disk] = resized
	}
	s.mu.Unlock()

	if failure != "" {
		http.Error(w, failure, http.StatusInternalServerError)
		return
	}
	s.finishTask(w, m[1], "resize")
}

func (s *Server) handleMigrate(w http.ResponseWriter, r *http.Request) {
	m := rxMigr.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[3])
	params := formParams(r)
	target := fmt.Sprintf("%v", params["target"])

	s.mu.Lock()
	g, ok := s.guests[vmid]
	if ok && target != "" {
		g.Node = target
	}
	s.mu.Unlock()

	if !ok {
		http.Error(w, "does not exist", http.StatusInternalServerError)
		return
	}
	if target == "" {
		http.Error(w, "missing parameter 'target'", http.StatusBadRequest)
		return
	}
	s.finishTask(w, m[1], "migrate")
}

// handleAgentExec starts a "command" and answers with its pid. Unlike
// most mutating endpoints this one is not a task: the caller polls
// exec-status instead.
func (s *Server) handleAgentExec(w http.ResponseWriter, r *http.Request) {
	m := rxExec.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[2])

	command := []string{}
	if err := r.ParseForm(); err == nil {
		command = append(command, r.PostForm["command"]...)
	}

	s.mu.Lock()
	if s.agentError != "" {
		message := s.agentError
		s.mu.Unlock()
		writeAPIError(w, message)
		return
	}
	if _, ok := s.guests[vmid]; !ok {
		s.mu.Unlock()
		http.Error(w, "does not exist", http.StatusInternalServerError)
		return
	}
	s.execCommands = append(s.execCommands, command)
	s.execPID++
	pid := s.execPID
	s.execRuns[pid] = s.exec.PollsBeforeExit
	s.mu.Unlock()

	writeData(w, map[string]any{"pid": float64(pid)})
}

func (s *Server) handleAgentExecStatus(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.URL.Query().Get("pid"))
	if err != nil {
		http.Error(w, "missing parameter 'pid'", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	message := s.agentError
	remaining, known := s.execRuns[pid]
	running := s.exec.NeverExits || remaining > 0
	if remaining > 0 {
		s.execRuns[pid] = remaining - 1
	}
	script := s.exec
	s.mu.Unlock()

	switch {
	case script.StatusHTTPError != "":
		http.Error(w, script.StatusHTTPError, http.StatusInternalServerError)
	case message != "":
		writeAPIError(w, message)
	case !known:
		http.Error(w, fmt.Sprintf("no such process %d", pid), http.StatusInternalServerError)
	case running:
		writeData(w, map[string]any{"exited": float64(0)})
	default:
		writeData(w, map[string]any{
			"exited":   float64(1),
			"exitcode": float64(script.ExitCode),
			"out-data": script.Stdout,
			"err-data": script.Stderr,
		})
	}
}

// writeAPIError answers the way Proxmox VE does on a failed call: a
// JSON body with a "message", which the SDK surfaces verbatim.
func writeAPIError(w http.ResponseWriter, message string) {
	writeAPIErrorStatus(w, http.StatusInternalServerError, message)
}

func writeAPIErrorStatus(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": nil, "message": message})
}

// DropTaskStatus makes the next n task status reads lose their
// connection without an answer, as a network blip would. While drops are
// pending, a response that hands out a task also closes its connection:
// net/http silently repeats a GET that fails on a reused one, and the
// drop has to reach the caller.
func (s *Server) DropTaskStatus(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropTaskStatus = n
}

// RefuseTaskStatus answers every task status read with status and a
// plain-text body, the way Proxmox VE refuses a request.
func (s *Server) RefuseTaskStatus(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuseTaskStatus = status
}

func (s *Server) handleTaskStatus(w http.ResponseWriter, r *http.Request) {
	m := rxTask.FindStringSubmatch(r.URL.Path)
	upid := m[2]

	s.mu.Lock()
	drop, refuse := s.dropTaskStatus > 0, s.refuseTaskStatus
	if drop {
		s.dropTaskStatus--
	}
	s.mu.Unlock()
	if drop {
		// ErrAbortHandler closes the connection without a response.
		panic(http.ErrAbortHandler)
	}
	if refuse != 0 {
		http.Error(w, http.StatusText(refuse), refuse)
		return
	}

	s.mu.Lock()
	exit, ok := s.taskResults[upid]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "no such task", http.StatusInternalServerError)
		return
	}
	writeData(w, map[string]any{"status": "stopped", "exitstatus": exit})
}

// finishTask allocates a UPID whose result is immediately available and
// writes it as the response body, mimicking an async PVE task.
func (s *Server) finishTask(w http.ResponseWriter, node, op string) {
	s.mu.Lock()
	s.taskSeq++
	upid := fmt.Sprintf("UPID:%s:%08X:00000000:00000000:%s:0:fake@pam:", node, s.taskSeq, op)
	exit := "OK"
	if failure, has := s.failNext[op]; has {
		exit = failure
		delete(s.failNext, op)
	}
	s.taskResults[upid] = exit
	if s.dropTaskStatus > 0 {
		w.Header().Set("Connection", "close")
	}
	s.mu.Unlock()
	s.runAfterNext(op)
	writeData(w, upid)
}

// runAfterNext makes the change that AfterNext set for op, if any. The
// caller does not hold s.mu.
func (s *Server) runAfterNext(op string) {
	s.mu.Lock()
	change := s.afterNext[op]
	delete(s.afterNext, op)
	s.mu.Unlock()
	if change != nil {
		change()
	}
}

// materializeDisks rewrites the allocation form a manifest sends
// ("local-lvm:16,discard=on") into the volume form Proxmox VE stores and
// reads back ("local-lvm:vm-200-disk-0,discard=on,size=16G"). Without
// this the fake would echo the request verbatim and resize would have no
// "size=" to grow.
func materializeDisks(vmid int, config map[string]any) {
	for key, raw := range config {
		if !rxDiskKey.MatchString(key) {
			continue
		}
		value := fmt.Sprintf("%v", raw)
		head, opts, _ := strings.Cut(value, ",")
		storage, request, ok := strings.Cut(head, ":")
		if !ok {
			continue
		}
		gigabytes, err := strconv.ParseFloat(request, 64)
		if err != nil {
			continue // already a volume name
		}
		slot := diskSlot(key)
		rebuilt := fmt.Sprintf("%s:vm-%d-disk-%s", storage, vmid, slot)
		if opts != "" {
			rebuilt += "," + opts
		}
		config[key] = rebuilt + fmt.Sprintf(",size=%sG", strconv.FormatFloat(gigabytes, 'f', -1, 64))
	}
}

// diskSlot numbers the volume a disk key allocates. qemu keys reuse
// their bus index; an lxc container's rootfs is disk-0 and mpN follows
// it as disk-(N+1), which is how Proxmox VE names them.
func diskSlot(key string) string {
	if key == "rootfs" {
		return "0"
	}
	if n, ok := strings.CutPrefix(key, "mp"); ok {
		i, _ := strconv.Atoi(n)
		return strconv.Itoa(i + 1)
	}
	return strings.TrimLeft(key, "abcdefghijklmnopqrstuvwxyz")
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
	"restore":         true,
	"force":           true,
	"unique":          true,
}

// nameKey is the config key that carries a guest's display name.
func nameKey(typ string) string {
	if typ == "lxc" {
		return "hostname"
	}
	return "name"
}

// Node is one cluster node as the fake holds it: what GET /nodes
// reports, and what the node's own endpoints answer.
type Node struct {
	Name   string
	Status string // online | offline | unknown
	// Load, reported by GET /nodes for an online node only, as Proxmox
	// VE does.
	CPU    float64 // fraction of MaxCPU
	MaxCPU int
	Mem    uint64 // bytes
	MaxMem uint64 // bytes
	Uptime int64  // seconds
	// LoadDenied leaves the load out of GET /nodes, so the row carries
	// only the name and status, as Proxmox VE does for a token without
	// Sys.Audit on the node (#142).
	LoadDenied bool
	// Bridges is what GET /nodes/{node}/network?type=any_bridge answers.
	Bridges []Bridge
	// NetworkDenied answers that read with HTTP 403, as Proxmox VE does
	// for a token without Sys.Audit on the node.
	NetworkDenied bool
	// Storages is what GET /nodes/{node}/storage answers. Their content
	// is seeded with AddVolume.
	Storages []Storage
	// StorageDenied answers GET /nodes/{node}/storage with HTTP 403.
	StorageDenied bool
	// GuestsDenied answers GET /nodes/{node}/qemu and /lxc with HTTP 403.
	GuestsDenied bool
}

// Storage is one storage as a node sees it.
type Storage struct {
	Name    string
	Type    string // dir | lvmthin | zfspool | nfs ...
	Content string // comma list: iso,vztmpl,images,rootdir,backup ...
	Shared  bool
	// Disabled is disabled in the storage config: neither enabled nor
	// active. Inactive is enabled but not reachable from the node.
	Disabled bool
	Inactive bool
	Used     uint64
	Total    uint64
	Avail    uint64
	// ContentDenied answers the content listing with HTTP 403, as
	// Proxmox VE does for a token without Datastore.Audit on it.
	ContentDenied bool
}

// Bridge is one Linux or OVS bridge on a node.
type Bridge struct {
	Name   string
	Type   string // bridge | OVSBridge
	CIDR   string
	CIDR6  string
	Active bool
}

// AddNode registers a cluster node for GET /nodes. Nothing else in the
// fake checks node names.
func (s *Server) AddNode(name, status string) {
	s.PutNode(Node{Name: name, Status: status})
}

// PutNode adds a node, or replaces the one with the same name.
func (s *Server) PutNode(n Node) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.nodes {
		if s.nodes[i].Name == n.Name {
			s.nodes[i] = n
			return
		}
	}
	s.nodes = append(s.nodes, n)
}

func (s *Server) handleNodes(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]any, 0, len(s.nodes))
	for _, n := range s.nodes {
		row := map[string]any{"node": n.Name, "status": n.Status, "type": "node", "id": "node/" + n.Name}
		if n.Status == "online" && !n.LoadDenied {
			row["cpu"] = n.CPU
			row["maxcpu"] = float64(n.MaxCPU)
			row["mem"] = float64(n.Mem)
			row["maxmem"] = float64(n.MaxMem)
			row["uptime"] = float64(n.Uptime)
		}
		list = append(list, row)
	}
	writeData(w, list)
}

// node returns a copy of the named node, answering for the caller when
// a real cluster would refuse: an unknown name, or an offline node the
// API cannot proxy to.
func (s *Server) node(w http.ResponseWriter, name string) (Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nodes {
		if n.Name != name {
			continue
		}
		if n.Status != "online" {
			writeAPIErrorStatus(w, 595, fmt.Sprintf("no route to host (node %s is %s)", name, n.Status))
			return Node{}, false
		}
		return n, true
	}
	writeAPIError(w, fmt.Sprintf("hostname lookup '%s' failed - failed to get address info for: %s", name, name))
	return Node{}, false
}

// handleNodeGuests answers GET /nodes/{node}/{qemu|lxc}: the node's
// guests of that type, Unlisted ones included. Like Proxmox VE, the lxc
// list reports vmid as a string.
func (s *Server) handleNodeGuests(w http.ResponseWriter, r *http.Request) {
	m := rxCreate.FindStringSubmatch(r.URL.Path)
	n, ok := s.node(w, m[1])
	if !ok {
		return
	}
	if n.GuestsDenied {
		writeForbidden(w)
		return
	}
	s.mu.Lock()
	list := []any{}
	for _, g := range s.guests {
		if (g.Node != m[1] && g.AlsoListedOn != m[1]) || g.Type != m[2] {
			continue
		}
		row := map[string]any{
			"vmid": float64(g.VMID), "name": g.Name, "status": g.Status,
			"cpus":    float64(maxCPU(g.Config)),
			"maxmem":  float64(configInt(g.Config, "memory")) * (1 << 20),
			"maxdisk": float64(g.Usage.MaxDisk),
			"uptime":  float64(0),
		}
		if g.Status == "running" {
			row["uptime"] = float64(1)
		}
		if g.Type == "lxc" {
			row["vmid"] = fmt.Sprint(g.VMID)
			row["cpus"] = fmt.Sprint(maxCPU(g.Config))
			row["type"] = "lxc"
		}
		list = append(list, row)
	}
	s.mu.Unlock()
	s.runAfterNext("list")
	writeData(w, list)
}

func (s *Server) handleNodeNetwork(w http.ResponseWriter, r *http.Request) {
	m := rxNodeNet.FindStringSubmatch(r.URL.Path)
	n, ok := s.node(w, m[1])
	if !ok {
		return
	}
	if n.NetworkDenied {
		writeForbidden(w)
		return
	}
	typ := r.URL.Query().Get("type")
	list := []any{}
	for _, b := range n.Bridges {
		if typ != "" && typ != "any_bridge" && typ != b.Type {
			continue
		}
		row := map[string]any{"iface": b.Name, "type": b.Type, "active": boolInt(b.Active)}
		if b.CIDR != "" {
			row["cidr"] = b.CIDR
		}
		if b.CIDR6 != "" {
			row["cidr6"] = b.CIDR6
		}
		list = append(list, row)
	}
	writeData(w, list)
}

func (s *Server) handleStorageList(w http.ResponseWriter, r *http.Request) {
	m := rxStList.FindStringSubmatch(r.URL.Path)
	n, ok := s.node(w, m[1])
	if !ok {
		return
	}
	if n.StorageDenied {
		writeForbidden(w)
		return
	}
	list := []any{}
	for _, st := range n.Storages {
		row := map[string]any{
			"storage": st.Name,
			"type":    st.Type,
			"content": st.Content,
			"shared":  boolInt(st.Shared),
			"enabled": boolInt(!st.Disabled),
			"active":  boolInt(!st.Disabled && !st.Inactive),
		}
		if !st.Disabled && !st.Inactive {
			row["used"] = float64(st.Used)
			row["total"] = float64(st.Total)
			row["avail"] = float64(st.Avail)
		}
		list = append(list, row)
	}
	writeData(w, list)
}

// contentDenied reports whether the node's storage refuses its content
// listing. A node the fake does not know refuses nothing, so tests that
// only seed volumes keep working.
func (s *Server) contentDenied(node, storage string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nodes {
		if n.Name != node {
			continue
		}
		for _, st := range n.Storages {
			if st.Name == storage {
				return st.ContentDenied
			}
		}
	}
	return false
}

func boolInt(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// AddVolume seeds a volume into a node's storage.
func (s *Server) AddVolume(node, storage string, v Volume) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := node + "/" + storage
	s.volumes[key] = append(s.volumes[key], v)
}

// Downloads returns the params of every accepted download-url request,
// in order.
func (s *Server) Downloads() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.downloads))
	copy(out, s.downloads)
	return out
}

func (s *Server) handleStorageContent(w http.ResponseWriter, r *http.Request) {
	m := rxStContent.FindStringSubmatch(r.URL.Path)
	content := r.URL.Query().Get("content")
	if s.contentDenied(m[1], m[2]) {
		writeForbidden(w)
		return
	}

	s.mu.Lock()
	list := []any{}
	for _, v := range s.volumes[m[1]+"/"+m[2]] {
		if content != "" && v.Content != content {
			continue
		}
		list = append(list, map[string]any{
			"volid":   v.VolID,
			"content": v.Content,
			"format":  v.Format,
			"size":    float64(v.Size),
		})
	}
	s.mu.Unlock()
	writeData(w, list)
}

// handleDownloadURL accepts a download-url request and answers with a
// task. A failure armed with FailNext("download") fails the task and
// stores nothing, the way a checksum mismatch does on a real node.
func (s *Server) handleDownloadURL(w http.ResponseWriter, r *http.Request) {
	m := rxStDownload.FindStringSubmatch(r.URL.Path)
	node, storage := m[1], m[2]
	params := formParams(r)
	for _, required := range []string{"content", "filename", "url"} {
		if value, has := params[required]; !has || value == "" {
			writeAPIErrorStatus(w, http.StatusBadRequest, fmt.Sprintf("parameter verification failed: %s: property is missing", required))
			return
		}
	}

	s.mu.Lock()
	if s.downloadDenied {
		s.mu.Unlock()
		// Proxmox VE names the missing privilege in the HTTP status line
		// and sends no message in the body, so a client sees only 403.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": nil})
		return
	}
	s.downloads = append(s.downloads, params)
	if _, failing := s.failNext["download"]; !failing {
		content := fmt.Sprintf("%v", params["content"])
		filename := fmt.Sprintf("%v", params["filename"])
		key := node + "/" + storage
		s.volumes[key] = append(s.volumes[key], Volume{
			VolID:   fmt.Sprintf("%s:%s/%s", storage, content, filename),
			Content: content,
			Format:  formatOf(filename),
		})
	}
	s.mu.Unlock()

	s.finishTask(w, node, "download")
}

// formatOf derives the format column Proxmox VE shows for a file name.
func formatOf(filename string) string {
	switch {
	case strings.HasSuffix(filename, ".tar.zst"):
		return "tzst"
	case strings.HasSuffix(filename, ".tar.gz"):
		return "tgz"
	case strings.HasSuffix(filename, ".tar.xz"):
		return "txz"
	}
	if i := strings.LastIndex(filename, "."); i >= 0 {
		return filename[i+1:]
	}
	return ""
}

// resizeDiskValue applies a /resize request to a stored disk value.
// A leading "+" grows the disk, anything else sets it outright; Proxmox
// VE refuses to shrink, and so does this.
func resizeDiskValue(value, size string) (string, error) {
	if size == "" {
		return "", fmt.Errorf("missing parameter 'size'")
	}
	parts := strings.Split(value, ",")
	currentIdx := -1
	var current int64
	for i, part := range parts {
		if raw, ok := strings.CutPrefix(part, "size="); ok {
			currentIdx = i
			current = sizeBytes(raw)
		}
	}
	if currentIdx < 0 {
		return "", fmt.Errorf("disk has no size to resize")
	}

	wanted := sizeBytes(strings.TrimPrefix(size, "+"))
	if wanted <= 0 {
		return "", fmt.Errorf("unable to parse size '%s'", size)
	}
	if strings.HasPrefix(size, "+") {
		wanted += current
	}
	if wanted < current {
		return "", fmt.Errorf("shrinking disks is not supported")
	}

	parts[currentIdx] = "size=" + sizeString(wanted)
	return strings.Join(parts, ","), nil
}

// sizeBytes converts "32G"/"512M"/"32" (GB) to bytes; 0 on nonsense.
func sizeBytes(s string) int64 {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1) << 30 // a bare number means GB
	if len(s) > 0 {
		switch s[len(s)-1] {
		case 'K':
			mult, s = 1<<10, s[:len(s)-1]
		case 'M':
			mult, s = 1<<20, s[:len(s)-1]
		case 'G':
			mult, s = 1<<30, s[:len(s)-1]
		case 'T':
			mult, s = 1<<40, s[:len(s)-1]
		}
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(value * float64(mult))
}

// sizeString renders bytes the way Proxmox VE writes them back, using
// the largest unit that divides evenly.
func sizeString(bytes int64) string {
	units := []struct {
		suffix string
		size   int64
	}{{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}}
	for _, u := range units {
		if bytes%u.size == 0 {
			return strconv.FormatInt(bytes/u.size, 10) + u.suffix
		}
	}
	return strconv.FormatInt(bytes, 10)
}

func formParams(r *http.Request) map[string]any {
	params := map[string]any{}
	if err := r.ParseForm(); err != nil {
		return params
	}
	for k := range r.PostForm {
		params[k] = r.PostForm.Get(k)
	}
	return params
}

// rxURLEncoded is the "urlencoded" format of qemu-server's sshkeys.
var rxURLEncoded = regexp.MustCompile(`^[-%a-zA-Z0-9_.!~*'()]*$`)

// checkSSHKeys refuses, as Proxmox VE does, an sshkeys value that is not
// urlencoded. It reports whether the request may go on.
func checkSSHKeys(w http.ResponseWriter, params map[string]any) bool {
	v, ok := params["sshkeys"]
	if !ok || rxURLEncoded.MatchString(fmt.Sprintf("%v", v)) {
		return true
	}
	writeAPIErrorStatus(w, http.StatusBadRequest,
		"Parameter verification failed. sshkeys: invalid format - invalid urlencoded string")
	return false
}

// stripDescription drops trailing whitespace from the stored
// description, the way qemu-server and pve-container write the guest
// config (s/\s+$// on the description before it becomes comment lines).
func stripDescription(config map[string]any) {
	if d, ok := config["description"]; ok {
		config["description"] = strings.TrimRight(fmt.Sprintf("%v", d), " \t\n\r\f\v")
	}
}

func writeData(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// DenyDownload makes download-url answer HTTP 403, the way a token
// without Datastore.AllocateTemplate on the storage is refused.
func (s *Server) DenyDownload(deny bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloadDenied = deny
}

// hasVolume reports whether volid is on its storage on node. Callers
// hold s.mu.
func (s *Server) hasVolume(node, volid string) bool {
	storage, _, _ := strings.Cut(volid, ":")
	for _, v := range s.volumes[node+"/"+storage] {
		if v.VolID == volid {
			return true
		}
	}
	return false
}

// rxNetKey matches the config keys that carry a NIC.
var rxNetKey = regexp.MustCompile(`^net\d+$`)

// materializeNICs stores the lxc netN values of params into config the
// way Proxmox VE does: a value written without hwaddr gets a freshly
// generated MAC — on every write, which is why a client that rewrites a
// NIC must carry the old MAC over — and type=veth is added. Callers
// hold s.mu.
func (s *Server) materializeNICs(params, config map[string]any) {
	for key, raw := range params {
		if !rxNetKey.MatchString(key) {
			continue
		}
		value := fmt.Sprintf("%v", raw)
		if !strings.Contains(value, "hwaddr=") {
			s.macSeq++
			value += fmt.Sprintf(",hwaddr=BC:24:11:00:%02X:%02X", (s.macSeq>>8)&0xff, s.macSeq&0xff)
		}
		if !strings.Contains(value, "type=") {
			value += ",type=veth"
		}
		config[key] = value
	}
}

// configInt reads an integer config value stored as a form string.
func configInt(config map[string]any, key string) int {
	n, _ := strconv.Atoi(fmt.Sprintf("%v", config[key]))
	return n
}

// maxCPU is the vCPU count Proxmox VE reports as maxcpu: vcpus when it
// is set, else sockets (default 1) times cores (default 1).
func maxCPU(config map[string]any) int {
	if v := configInt(config, "vcpus"); v > 0 {
		return v
	}
	sockets, cores := configInt(config, "sockets"), configInt(config, "cores")
	if sockets <= 0 {
		sockets = 1
	}
	if cores <= 0 {
		cores = 1
	}
	return sockets * cores
}

// guestCopy returns a copy of the guest with the given vmid.
func (s *Server) guestCopy(vmid int) (Guest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.guests[vmid]
	if !ok {
		return Guest{}, false
	}
	return *g, true
}

// handleAgentNetwork answers GET .../qemu/{vmid}/agent/network-get-interfaces
// the way qemu-server does: the config decides "not configured", the
// power state "not running", and only then is the agent asked.
func (s *Server) handleAgentNetwork(w http.ResponseWriter, r *http.Request) {
	m := rxAgtNet.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[2])
	guest, ok := s.guestCopy(vmid)

	switch {
	case !ok:
		writeAPIError(w, fmt.Sprintf("Configuration file 'nodes/%s/qemu-server/%d.conf' does not exist", m[1], vmid))
		return
	case !agentEnabled(guest.Config):
		writeAPIError(w, "No QEMU guest agent configured\n")
		return
	case guest.Status != "running":
		writeAPIError(w, fmt.Sprintf("VM %d is not running\n", vmid))
		return
	}
	if !s.wait(r, guest.AgentDelay) {
		return
	}
	switch guest.Agent {
	case AgentNotRunning:
		writeAPIError(w, "QEMU guest agent is not running\n")
	case AgentForbidden:
		writeForbidden(w)
	case AgentPlainError:
		http.Error(w, "agent command failed", http.StatusInternalServerError)
	default:
		result := make([]any, 0, len(guest.Interfaces))
		for _, ifc := range guest.Interfaces {
			addrs := make([]any, 0, len(ifc.IPs))
			for _, cidr := range ifc.IPs {
				ip, prefix := splitCIDR(cidr)
				addrs = append(addrs, map[string]any{
					"ip-address":      ip,
					"ip-address-type": ipFamily(ip),
					"prefix":          float64(prefix),
				})
			}
			result = append(result, map[string]any{
				"name":             ifc.Name,
				"hardware-address": ifc.MAC,
				"ip-addresses":     addrs,
			})
		}
		writeData(w, map[string]any{"result": result})
	}
}

// handleLxcInterfaces answers GET .../lxc/{vmid}/interfaces, which reads
// the container's network namespace on the node: no agent involved.
func (s *Server) handleLxcInterfaces(w http.ResponseWriter, r *http.Request) {
	m := rxLxcIfs.FindStringSubmatch(r.URL.Path)
	vmid, _ := strconv.Atoi(m[2])
	guest, ok := s.guestCopy(vmid)

	switch {
	case !ok:
		writeAPIError(w, fmt.Sprintf("Configuration file 'nodes/%s/lxc/%d.conf' does not exist", m[1], vmid))
		return
	case guest.Status != "running":
		writeAPIError(w, fmt.Sprintf("CT %d not running\n", vmid))
		return
	}
	if !s.wait(r, guest.AgentDelay) {
		return
	}
	if guest.Agent == AgentForbidden {
		writeForbidden(w)
		return
	}
	list := make([]any, 0, len(guest.Interfaces))
	for _, ifc := range guest.Interfaces {
		row := map[string]any{"name": ifc.Name, "hwaddr": ifc.MAC}
		for _, cidr := range ifc.IPs {
			ip, _ := splitCIDR(cidr)
			key := "inet"
			if ipFamily(ip) == "ipv6" {
				key = "inet6"
			}
			if _, taken := row[key]; !taken {
				row[key] = cidr
			}
		}
		list = append(list, row)
	}
	writeData(w, list)
}

// wait holds an answer back for d. It reports false when the client or
// the server gave up first, in which case nothing should be written.
func (s *Server) wait(r *http.Request, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-r.Context().Done():
		return false
	case <-s.quit:
		return false
	}
}

// writeForbidden answers as Proxmox VE does on a failed permission
// check: HTTP 403 and no message in the body.
func writeForbidden(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": nil})
}

// agentEnabled reads the qemu "agent" property the way qemu-server
// does: "[enabled=]<boolean>[,...]", enabled defaulting to off, and a
// boolean being 1|on|yes|true in any case.
func agentEnabled(config map[string]any) bool {
	truthy := func(s string) bool {
		switch strings.ToLower(s) {
		case "1", "on", "yes", "true":
			return true
		}
		return false
	}
	value, ok := config["agent"]
	if !ok {
		return false
	}
	for i, part := range strings.Split(fmt.Sprintf("%v", value), ",") {
		key, v, hasValue := strings.Cut(part, "=")
		switch {
		case !hasValue && i == 0:
			return truthy(key)
		case hasValue && key == "enabled":
			return truthy(v)
		}
	}
	return false
}

func splitCIDR(cidr string) (string, int) {
	ip, prefix, _ := strings.Cut(cidr, "/")
	n, _ := strconv.Atoi(prefix)
	return ip, n
}

func ipFamily(ip string) string {
	if strings.Contains(ip, ":") {
		return "ipv6"
	}
	return "ipv4"
}
