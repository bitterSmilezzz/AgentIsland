package tokens

// Database names a declared SQLite usage ledger. Schema selects the query family.
type Database struct {
	Path   string
	Schema string
}

// ZCode writes a rollout mirror of the canonical message ledger. Other
// ledgers can describe usage that is independent of their JSONL roots.
func (d Database) replacesRollout() bool { return d.Schema == "zcode" }
