package tasks

// Source is a server-owned semantic reference to one agent session.
type Source struct {
	AgentID   string  `json:"agent_id"`
	SessionID string  `json:"session_id"`
	ThreadID  *string `json:"thread_id"`
}

type Project struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Dependencies []string `json:"dependencies"`
}

type Task struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ProjectID    *string `json:"project_id"`
	Source       *Source `json:"source"`
	CurrentRunID *string `json:"current_run_id"`
	CreatedMS    int64   `json:"created_ms"`
	UpdatedMS    int64   `json:"updated_ms"`
	ArchivedMS   *int64  `json:"archived_ms"`
	Revision     uint64  `json:"revision"`
}

type Run struct {
	Source     *Source `json:"source"`
	ID         string  `json:"id"`
	TaskID     string  `json:"task_id"`
	Status     string  `json:"status"`
	StartedMS  int64   `json:"started_ms"`
	FinishedMS *int64  `json:"finished_ms"`
	Revision   uint64  `json:"revision"`
}

type Attention struct {
	Observed         bool    `json:"observed"`
	ID               string  `json:"id"`
	RunID            string  `json:"run_id"`
	Kind             string  `json:"kind"`
	State            string  `json:"state"`
	ArtifactID       *string `json:"artifact_id"`
	ManualResolution bool    `json:"manual_resolution"`
}

type LocalArtifactContentRef struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type CheckItem struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Status string  `json:"status"`
	Note   *string `json:"note,omitempty"`
}

type Checklist struct {
	Items []CheckItem `json:"items"`
}

type Artifact struct {
	EventRef     *string                  `json:"event_ref,omitempty"`
	ID           string                   `json:"id"`
	LogicalID    *string                  `json:"logical_id,omitempty"`
	RunID        string                   `json:"run_id"`
	Title        string                   `json:"title"`
	Revision     uint64                   `json:"revision"`
	Kind         string                   `json:"kind"`
	LocalContent *LocalArtifactContentRef `json:"local_content,omitempty"`
	Checklist    *Checklist               `json:"checklist,omitempty"`
}

type Receipt struct {
	Source      Source `json:"source"`
	Fingerprint string `json:"fingerprint"`
	RunID       string `json:"run_id"`
}

type Data struct {
	SchemaVersion    uint32      `json:"schema_version"`
	Revision         uint64      `json:"revision"`
	Projects         []Project   `json:"projects"`
	Tasks            []Task      `json:"tasks"`
	Runs             []Run       `json:"runs"`
	Attentions       []Attention `json:"attentions"`
	Artifacts        []Artifact  `json:"artifacts"`
	EvictedArtifacts uint64      `json:"evicted_artifacts"`
	EventReceipts    []Receipt   `json:"event_receipts"`
}

const (
	maxBytes                     = 8 * 1024 * 1024
	maxReceipts                  = 20_000
	maxChecklistItemsPerArtifact = 100
	maxChecklistItemsTotal       = 2_000
	maxChecklistNoteBytes        = 2 * 1024
	maxAuthoredArtifactBodyBytes = 64 * 1024
	// Keep v1 task documents readable if an earlier Go build accepted a larger body.
	maxStoredArtifactBodyBytes = 64 * 1024 * 1024
	maxTotalArtifactBytes      = 64 * 1024 * 1024
)

func Default() Data {
	return Data{
		SchemaVersion: 1,
		Projects:      []Project{},
		Tasks:         []Task{},
		Runs:          []Run{},
		Attentions:    []Attention{},
		Artifacts:     []Artifact{},
		EventReceipts: []Receipt{},
	}
}
