package workspaces

const (
	maxBytes   = 256 * 1024
	maxItems   = 50
	maxSafeInt = 9_007_199_254_740_991
)

type Draft struct {
	Name      string   `json:"name"`
	ProjectID *string  `json:"project_id"`
	ProfileID *string  `json:"profile_id"`
	LayoutID  *string  `json:"layout_id"`
	Tools     []string `json:"tools"`
}

type Workspace struct {
	ID    string `json:"id"`
	Draft Draft  `json:"draft"`
}

type List struct {
	SchemaVersion uint32      `json:"schema_version"`
	Revision      uint64      `json:"revision"`
	Items         []Workspace `json:"items"`
}

func Default() List { return List{SchemaVersion: 1, Revision: 0, Items: []Workspace{}} }

type Choice struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Supported bool   `json:"supported"`
}

type Catalog struct {
	Projects []Choice `json:"projects"`
	Profiles []Choice `json:"profiles"`
	Layouts  []Choice `json:"layouts"`
	Tools    []Choice `json:"tools"`
	Errors   []string `json:"errors"`
}

type Step struct {
	Kind      string  `json:"kind"`
	TargetID  string  `json:"target_id"`
	Name      string  `json:"name"`
	Available bool    `json:"available"`
	Reason    *string `json:"reason"`
}

type Preview struct {
	Workspace Workspace `json:"workspace"`
	Revision  uint64    `json:"revision"`
	Steps     []Step    `json:"steps"`
}

type Store struct{ path string }

func NewStore(path string) Store { return Store{path: path} }
