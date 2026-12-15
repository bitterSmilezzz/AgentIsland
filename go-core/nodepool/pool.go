// Package nodepool holds TASK-09's node-side judgements: machine registration,
// heartbeats, capability-matched dispatch, concurrency slots, and versioned
// task leases (release / preempt / reconnect verification). Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/machine_node.rs.
//
// Pure judgement only: no network, no cloud sandbox, no process execution.
package nodepool

import "sort"

// Status is a node's health state.
type Status string

const (
	StatusOnline   Status = "online"
	StatusOffline  Status = "offline"
	StatusDraining Status = "draining"
)

// HeartbeatTimeoutMS: no heartbeat for this long makes a node offline.
const HeartbeatTimeoutMS int64 = 60 * 1000

// Node is one machine's spec and state.
type Node struct {
	ID              string
	Label           string
	Capabilities    map[string]bool
	MaxConcurrency  int
	ActiveTasks     int
	LastHeartbeatMS int64
	Status          Status
}

// CanAccept reports whether the node may take a new task: online and below its
// concurrency cap.
func (n *Node) CanAccept() bool { return n.Status == StatusOnline && n.ActiveTasks < n.MaxConcurrency }

// Satisfies reports whether the node has every required capability.
func (n *Node) Satisfies(required []string) bool {
	for _, cap := range required {
		if !n.Capabilities[cap] {
			return false
		}
	}
	return true
}

// IdleSlots is the number of free concurrency slots.
func (n *Node) IdleSlots() int {
	if n.ActiveTasks >= n.MaxConcurrency {
		return 0
	}
	return n.MaxConcurrency - n.ActiveTasks
}

// Decision is the outcome of a dispatch attempt.
type Decision struct {
	Kind   string // "assign", "queue", "rejected"
	Target string
	Reason string
}

// ReleaseRefusal is why a slot release was refused.
type ReleaseRefusal string

const (
	ReleaseNoLease    ReleaseRefusal = "no_lease"
	ReleaseNotHolder  ReleaseRefusal = "not_holder"
	ReleaseStaleLease ReleaseRefusal = "stale_lease"
)

// Registry is the in-memory node table and task leases.
type Registry struct {
	nodes  map[string]*Node
	leases map[string]lease
}

type lease struct {
	machine string
	version uint64
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{nodes: map[string]*Node{}, leases: map[string]lease{}}
}

// Register registers or updates a node. It becomes online with the given
// heartbeat time; an existing node keeps its active task count.
func (r *Registry) Register(id, label string, capabilities []string, maxConcurrency int, nowMS int64) {
	caps := map[string]bool{}
	for _, c := range capabilities {
		caps[c] = true
	}
	if maxConcurrency < 1 {
		maxConcurrency = 1
	}
	n, ok := r.nodes[id]
	if !ok {
		n = &Node{ID: id}
		r.nodes[id] = n
	}
	n.Label = label
	n.Capabilities = caps
	n.MaxConcurrency = maxConcurrency
	n.LastHeartbeatMS = nowMS
	n.Status = StatusOnline
}

// Heartbeat renews a node's heartbeat; an offline node returns to online.
func (r *Registry) Heartbeat(id string, nowMS int64) bool {
	n, ok := r.nodes[id]
	if !ok {
		return false
	}
	n.LastHeartbeatMS = nowMS
	if n.Status == StatusOffline {
		n.Status = StatusOnline
	}
	return true
}

// SweepHeartbeats marks online nodes whose heartbeat is older than the window
// (>= HeartbeatTimeoutMS) as offline.
func (r *Registry) SweepHeartbeats(nowMS int64) {
	for _, n := range r.nodes {
		if n.Status == StatusOnline && nowMS-n.LastHeartbeatMS >= HeartbeatTimeoutMS {
			n.Status = StatusOffline
		}
	}
}

// DispatchAuto picks the online matching node with the most idle slots; ties
// break by the lexicographically smallest id (deterministic). If none is
// available the task is queued.
func (r *Registry) DispatchAuto(taskID string, required []string) Decision {
	if _, held := r.leases[taskID]; held {
		return Decision{Kind: "rejected", Reason: "task_already_leased"}
	}
	var candidates []*Node
	for _, n := range r.nodes {
		if n.CanAccept() && n.Satisfies(required) {
			candidates = append(candidates, n)
		}
	}
	if len(candidates) == 0 {
		return Decision{Kind: "queue"}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].IdleSlots() != candidates[j].IdleSlots() {
			return candidates[i].IdleSlots() > candidates[j].IdleSlots()
		}
		return candidates[i].ID < candidates[j].ID
	})
	target := candidates[0]
	r.claim(target.ID, taskID)
	return Decision{Kind: "assign", Target: target.ID}
}

// DispatchTargeted dispatches to a named machine. Unknown or capability-mismatched
// targets are rejected; an offline or full target is queued, never forced.
func (r *Registry) DispatchTargeted(taskID, target string, required []string) Decision {
	if _, held := r.leases[taskID]; held {
		return Decision{Kind: "rejected", Reason: "task_already_leased"}
	}
	n, ok := r.nodes[target]
	if !ok {
		return Decision{Kind: "rejected", Reason: "machine_not_found"}
	}
	if !n.Satisfies(required) {
		return Decision{Kind: "rejected", Reason: "capability_mismatch"}
	}
	if n.CanAccept() {
		r.claim(n.ID, taskID)
		return Decision{Kind: "assign", Target: n.ID}
	}
	return Decision{Kind: "queue"}
}

func (r *Registry) claim(machineID, taskID string) {
	if n, ok := r.nodes[machineID]; ok {
		n.ActiveTasks++
	}
	current := r.leases[taskID]
	r.leases[taskID] = lease{machine: machineID, version: current.version + 1}
}

// ReleaseSlot releases a task's slot. The release must name the holder and the
// lease version it was granted: a stale version is refused with no bookkeeping
// touched (a late release must not free the new holder's slot).
func (r *Registry) ReleaseSlot(machineID, taskID string, claimedVersion uint64) ReleaseRefusal {
	l, held := r.leases[taskID]
	if !held {
		return ReleaseNoLease
	}
	if l.machine != machineID {
		return ReleaseNotHolder
	}
	if l.version != claimedVersion {
		return ReleaseStaleLease
	}
	delete(r.leases, taskID)
	if n, ok := r.nodes[machineID]; ok && n.ActiveTasks > 0 {
		n.ActiveTasks--
	}
	return ""
}

// PreemptTo moves a task's lease to a new machine, advancing its version. The
// target is validated before anything is changed: a failed preempt leaves both
// machines' bookkeeping untouched.
func (r *Registry) PreemptTo(taskID, newMachine string) (uint64, string) {
	old, held := r.leases[taskID]
	if !held {
		return 0, "task_not_leased"
	}
	n, ok := r.nodes[newMachine]
	if !ok {
		return 0, "new_machine_not_found"
	}
	if !n.CanAccept() {
		return 0, "new_machine_busy_or_offline"
	}
	if oldNode, ok := r.nodes[old.machine]; ok && oldNode.ActiveTasks > 0 {
		oldNode.ActiveTasks--
	}
	n.ActiveTasks++
	r.leases[taskID] = lease{machine: newMachine, version: old.version + 1}
	return old.version + 1, ""
}

// VerifyLease answers a reconnecting machine: only the current holder with the
// current version may keep executing. A stale claim must not.
func (r *Registry) VerifyLease(taskID, machineID string, claimedVersion uint64) bool {
	l, held := r.leases[taskID]
	return held && l.machine == machineID && l.version == claimedVersion
}

// Node returns a copy of a node's state (for assertions and callers that read).
func (r *Registry) Node(id string) (Node, bool) {
	n, ok := r.nodes[id]
	if !ok {
		return Node{}, false
	}
	copyCaps := make(map[string]bool, len(n.Capabilities))
	for k, v := range n.Capabilities {
		copyCaps[k] = v
	}
	c := *n
	c.Capabilities = copyCaps
	return c, true
}
