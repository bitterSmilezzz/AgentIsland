package plan

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Preference is the persisted opt-in for automatic capture resumption.
type Preference struct {
	SchemaVersion int    `json:"schema_version"`
	Enabled       bool   `json:"enabled"`
	Binding       string `json:"binding"`
}

// Status is the read-only lifecycle view.
type Status struct {
	State                string      `json:"state"`
	ConfigurationCurrent bool        `json:"configuration_current"`
	ResumeReady          bool        `json:"resume_ready"`
	Notice               string      `json:"notice"`
	Configuration        *Inspection `json:"configuration,omitempty"`
	Received             uint64      `json:"received"`
	Rejected             uint64      `json:"rejected"`
	LastReceivedMS       *int64      `json:"last_received_ms,omitempty"`
}

// Runtime owns the lifecycle of the private receiver and its capture cache.
type Runtime struct {
	config   *ConfigStore
	store    *Store
	endpoint string
	roots    []string
	receiver *Receiver
	binding  string
	state    string
	notice   string
	mu       sync.Mutex
}

// NewRuntime returns a paused runtime. The capture store starts disabled.
func NewRuntime(config *ConfigStore, endpoint string, roots []string) *Runtime {
	return &Runtime{config: config, store: NewStore(), endpoint: endpoint, roots: roots, state: "paused", notice: "采集未启动。"}
}

// Config exposes the configuration store owned by this runtime.
func (r *Runtime) Config() *ConfigStore { return r.config }

// WriteOwnedFile publishes body at path the same way the product does: a staging
// file created by this process with an explicit private descriptor, then renamed
// into place. Callers that must produce a file the read predicates accept — the
// desktop fixtures are the case in hand — have to go through this rather than
// os.WriteFile, because on an elevated token the platform's default owner is
// BUILTIN\Administrators and is not the current user.
func WriteOwnedFile(path string, body []byte) error { return atomicWrite(path, body) }

// MkdirOwned creates one directory the way the product creates its own: explicit
// private attributes rather than whatever owner the platform defaults to. A
// capture source is judged together with every directory between its root and
// itself, so a fixture that builds that path with os.Mkdir fails the ownership
// check on the ancestor long before the file under test is reached.
func MkdirOwned(path string) error { return mkdirOwned(path) }

func (r *Runtime) preferencePath() string {
	return filepath.Join(r.config.recordsDir, "runtime.json")
}

// Preference reads the persisted opt-in, if any.
func (r *Runtime) Preference() (*Preference, error) {
	body, present, err := readOptional(r.preferencePath())
	if err != nil || !present {
		return nil, err
	}
	var raw map[string]any
	if err := decodeStrict(body, &raw); err != nil {
		return nil, errors.New("invalid")
	}
	var preference Preference
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &preference) != nil || preference.SchemaVersion != 1 || len(preference.Binding) != 64 {
		return nil, errors.New("invalid")
	}
	return &preference, nil
}

func (r *Runtime) setPreference(enabled bool, binding string) error {
	preference := Preference{SchemaVersion: 1, Enabled: enabled, Binding: binding}
	body, err := json.Marshal(preference)
	if err != nil {
		return errors.New("invalid")
	}
	if err := ensurePrivateRecordsDir(r.config.recordsDir); err != nil {
		return errors.New("invalid")
	}
	return atomicWrite(r.preferencePath(), body)
}

// proof verifies that the hook is installed and still bound to this revision.
func (r *Runtime) proof(revision string) (Inspection, error) {
	inspection, err := r.config.Observe()
	if err != nil {
		return Inspection{}, errors.New("unavailable")
	}
	if !inspection.Installed || inspection.Revision != revision {
		return inspection, errors.New("changed")
	}
	return inspection, nil
}

// stop clears the cache and closes the receiver without making an unverified
// claim when the receiver refuses to exit.
func (r *Runtime) stop(state, notice string) {
	if r.receiver != nil {
		if err := r.receiver.Stop(); err != nil {
			r.receiver = nil
			r.binding = ""
			r.store.Disable()
			r.state = "uncertain"
			r.notice = "接收服务未在预算内退出，无法确认临时正文已清空。"
			return
		}
		r.receiver = nil
	}
	r.store.Disable()
	r.binding = ""
	r.state = state
	r.notice = notice
}

func (r *Runtime) start(revision string) error {
	r.stop("paused", "采集未启动。")
	if err := r.store.Enable(r.roots); err != nil {
		return errors.New("source")
	}
	receiver, err := StartReceiver(r.endpoint, r.store, func() error {
		current, err := r.config.Observe()
		if err != nil || current.Revision != r.binding {
			return errors.New("changed")
		}
		return nil
	})
	if err != nil {
		r.store.Disable()
		return errors.New("receiver")
	}
	r.receiver = receiver
	r.binding = revision
	r.state = "running"
	r.notice = "只读采集中，正文临时保留。"
	return nil
}

// Resume starts capture after verifying the configuration revision.
func (r *Runtime) Resume(revision string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.proof(revision); err != nil {
		return err
	}
	if err := r.setPreference(true, revision); err != nil {
		return err
	}
	if err := r.start(revision); err != nil {
		_ = r.setPreference(false, revision)
		r.stop("unavailable", "配置已保留，接收服务未启动。")
		return err
	}
	return nil
}

// Pause stops capture and persists the opt-out.
func (r *Runtime) Pause() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop("paused", "采集已暂停，临时正文已清空。")
	inspection, err := r.config.Observe()
	if err != nil {
		return errors.New("unavailable")
	}
	return r.setPreference(false, inspection.Revision)
}

// ResumeSaved restores an earlier opt-in only when its binding is still valid.
func (r *Runtime) ResumeSaved() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	preference, err := r.Preference()
	if err != nil {
		r.stop("unavailable", "启动设置无法核实，采集未启动。")
		return err
	}
	if preference == nil || !preference.Enabled {
		return nil
	}
	inspection, err := r.proof(preference.Binding)
	if err != nil {
		r.stop("changed", "配置已变化，采集暂停；请重新核对。")
		return nil
	}
	return r.start(inspection.Revision)
}

// Status reports the current lifecycle and receiver counters.
func (r *Runtime) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	inspection, err := r.config.Observe()
	if err != nil {
		return Status{State: r.state, Notice: r.notice}
	}
	status := Status{State: r.state, ConfigurationCurrent: inspection.Revision == r.binding, ResumeReady: inspection.Installed, Notice: r.notice, Configuration: &inspection}
	if r.receiver != nil {
		status.Received, status.Rejected, status.LastReceivedMS = r.receiver.Stats()
	}
	return status
}

// ApplyPreviewPreview returns a short notice for the UI; it never reads a plan
// body unless the exact transcript event has been selected.
func (r *Runtime) Notice() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notice
}

var _ = time.Now
var _ = atomic.LoadUint64

// Captures returns the in-memory cache only while capture is enabled. A paused
// or uncertain runtime exposes nothing, so the caller cannot revive stale text.
func (r *Runtime) Captures() *Store {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.store == nil || !r.store.Enabled() {
		return nil
	}
	return r.store
}
