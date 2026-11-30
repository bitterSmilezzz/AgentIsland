package gateway

// Strategy is one of the six candidate selection strategies.
type Strategy string

// The six strategies.
const (
	StrategySmart  Strategy = "smart"
	StrategyOrder  Strategy = "order"
	StrategyRotate Strategy = "rotate"
	StrategyUsage  Strategy = "usage"
	StrategyPace   Strategy = "pace"
	StrategyWeight Strategy = "weight"
)

// AllStrategies returns the six strategies in requirement order.
func AllStrategies() []Strategy {
	return []Strategy{
		StrategySmart,
		StrategyOrder,
		StrategyRotate,
		StrategyUsage,
		StrategyPace,
		StrategyWeight,
	}
}

// Candidate is a leaf candidate declared inside a routing group.
type Candidate struct {
	Name string `json:"name"`
	// Weight is the relative weight for the weight strategy. Other strategies
	// ignore it. A nil weight means "not declared" and counts as 1.
	Weight *uint32 `json:"weight"`
	// Paused candidates are excluded from selection. Pausing is a runtime
	// state, not a configuration error, so the group stays valid.
	Paused bool `json:"paused"`
	// HealthScore is the smart strategy health score. A nil score means
	// "not observed yet" and is neither 0 nor 100.
	HealthScore *uint8 `json:"health_score"`
	// Usage is the usage strategy reading. A nil value means "not readable"
	// and is not folded into 0.
	Usage *uint64 `json:"usage"`
	// Issued is the pace strategy request count. Uncounted candidates count
	// as 0.
	Issued uint64 `json:"issued"`
	// Model is the upstream model name this candidate expects, when it differs
	// from the route's name. Empty means "the route's model", which is the
	// behaviour every configuration had before this field existed.
	Model string `json:"model,omitempty"`
}

// CandidateSelection is the outcome of a strategy run.
type CandidateSelection struct {
	// Index is the selected candidate position. It is only meaningful when
	// Exhausted is false.
	Index int `json:"index"`
	// Exhausted reports that no candidate was available: the group was
	// empty or every candidate was paused.
	Exhausted bool `json:"exhausted"`
}

// Select picks a candidate deterministically. The same group state always
// yields the same candidate: determinism is what makes billing and auditing
// reconcilable.
func (s Strategy) Select(candidates []Candidate, rotationIndex uint64) CandidateSelection {
	active := make([]int, 0, len(candidates))
	for index, candidate := range candidates {
		if !candidate.Paused {
			active = append(active, index)
		}
	}
	if len(active) == 0 {
		return CandidateSelection{Exhausted: true}
	}

	switch s {
	case StrategyOrder:
		return CandidateSelection{Index: active[0]}
	case StrategySmart:
		best := active[0]
		for _, index := range active {
			if smartBetter(candidates, index, best) {
				best = index
			}
		}
		return CandidateSelection{Index: best}
	case StrategyRotate:
		return CandidateSelection{Index: active[int(rotationIndex%uint64(len(active)))]}
	case StrategyUsage:
		best := -1
		for _, index := range active {
			if candidates[index].Usage == nil {
				continue
			}
			if best < 0 {
				best = index
				continue
			}
			current := *candidates[index].Usage
			chosen := *candidates[best].Usage
			if current < chosen || (current == chosen && index < best) {
				best = index
			}
		}
		if best < 0 {
			// Every reading is unknown. Fall back to declaration order and
			// say nothing about usage.
			best = active[0]
		}
		return CandidateSelection{Index: best}
	case StrategyPace:
		best := active[0]
		for _, index := range active {
			current := candidates[index].Issued
			chosen := candidates[best].Issued
			if current < chosen || (current == chosen && index < best) {
				best = index
			}
		}
		return CandidateSelection{Index: best}
	case StrategyWeight:
		total := uint64(0)
		for _, index := range active {
			total += candidateWeight(candidates[index])
		}
		if total == 0 {
			total = 1
		}
		// The ticket seed comes from the round number: deterministic inside a
		// round, distributed across rounds by weight.
		ticket := (rotationIndex*6364136223846793005 + 1442695040888963407) % total
		chosen := active[0]
		for _, index := range active {
			span := candidateWeight(candidates[index])
			if ticket < span {
				chosen = index
				break
			}
			ticket -= span
		}
		return CandidateSelection{Index: chosen}
	}
	return CandidateSelection{Index: active[0]}
}

// smartBetter reports whether candidate index beats the current best.
//
// Health score first (known beats unknown), then usage (known and lowest
// wins), then declaration order. The comparison is a fold over the active
// candidates, exactly like the Rust implementation.
func smartBetter(candidates []Candidate, index, best int) bool {
	score, bestScore := candidates[index].HealthScore, candidates[best].HealthScore
	switch {
	case score != nil && bestScore != nil && *score != *bestScore:
		return *score > *bestScore
	case score != nil && bestScore == nil:
		return true
	case score == nil && bestScore != nil:
		return false
	}
	usage, bestUsage := candidates[index].Usage, candidates[best].Usage
	switch {
	case usage != nil && bestUsage != nil && *usage != *bestUsage:
		return *usage < *bestUsage
	case usage != nil && bestUsage == nil:
		return true
	case usage == nil && bestUsage != nil:
		return false
	}
	return index < best
}

func candidateWeight(candidate Candidate) uint64 {
	if candidate.Weight == nil {
		return 1
	}
	return uint64(*candidate.Weight)
}

// MaxGroupDepth is the maximum nesting depth of a routing group.
const MaxGroupDepth = 8

// GroupRefusal is the reason a routing group configuration was rejected.
// The codes are stable.
type GroupRefusal struct {
	Code string `json:"code"`
}

// Error lets a refusal be returned as an error.
func (e *GroupRefusal) Error() string {
	return e.Code
}

// The group refusal codes.
const (
	GroupCycle          = "cycle"
	GroupDepthExceeded  = "depth_exceeded"
	GroupDepthLimitZero = "depth_limit_zero"
)

// ValidateGroup rejects a routing group configuration that contains a cycle
// or exceeds the depth limit.
//
// The whole configuration is refused at load time: a group with a cycle must
// never run at all, rather than overflow the stack at runtime.
func ValidateGroup(root string, edges func(string) []string, maxDepth int) error {
	if maxDepth == 0 {
		return &GroupRefusal{Code: GroupDepthLimitZero}
	}
	path := make([]string, 0, maxDepth)
	var visit func(node string, depth int) error
	visit = func(node string, depth int) error {
		if depth > maxDepth {
			return &GroupRefusal{Code: GroupDepthExceeded}
		}
		for _, seen := range path {
			if seen == node {
				return &GroupRefusal{Code: GroupCycle}
			}
		}
		path = append(path, node)
		for _, child := range edges(node) {
			if err := visit(child, depth+1); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		return nil
	}
	return visit(root, 1)
}

// MemberKind tells a leaf candidate apart from a nested group.
type MemberKind string

// The member kinds.
const (
	MemberLeaf  MemberKind = "leaf"
	MemberGroup MemberKind = "group"
)

// Member is a member of a routing group: either a leaf candidate or a
// nested group.
type Member struct {
	Kind  MemberKind `json:"kind"`
	Leaf  *Candidate `json:"leaf,omitempty"`
	Group string     `json:"group,omitempty"`
}

// FlattenGroup expands a routing group into a flat candidate list.
//
// Leaves that appear in several subgroups are deduplicated: the same model
// would otherwise take double the share in rotation or weighted selection
// and break the declared weight intent. The first occurrence wins, so a
// repeated leaf keeps the attributes it was declared with first.
func FlattenGroup(
	root string,
	resolver func(string) []Member,
	edges func(string) []string,
	maxDepth int,
) ([]Candidate, error) {
	if err := ValidateGroup(root, edges, maxDepth); err != nil {
		return nil, err
	}
	flat := make([]Candidate, 0, len(resolver(root)))
	seen := make(map[string]bool)
	var collect func(name string)
	collect = func(name string) {
		for _, member := range resolver(name) {
			switch member.Kind {
			case MemberLeaf:
				if member.Leaf == nil || seen[member.Leaf.Name] {
					continue
				}
				seen[member.Leaf.Name] = true
				flat = append(flat, *member.Leaf)
			case MemberGroup:
				collect(member.Group)
			}
		}
	}
	collect(root)
	return flat, nil
}
