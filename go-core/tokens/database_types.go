package tokens

// Database names a declared SQLite usage ledger. Schema selects the query family.
type Database struct {
	Path   string
	Schema string
}
