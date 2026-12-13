package gateway

// ExtensionPoint is one row of docs/spec/扩展适配矩阵.md: a place where an
// extension can be configured, and whether this repository manages it.
//
// The matrix existed only as prose: the script it named
// (scripts/test-extension-matrix.py) was retired with the Rust implementation,
// so nothing checked it. These rows are the same claims in a form a test can
// compare against the source.
type ExtensionPoint struct {
	// Name is the extension point in the document words.
	Name string
	// Managed says this repository writes that configuration.
	Managed bool
	// Anchor is a source string that must exist when Managed is true.
	Anchor string
	// Absence is a source string that must NOT exist when Managed is false.
	Absence string
	// Scope limits the check to one directory, relative to go-core. It applies
	// to both kinds of row, and it is not optional decoration: an anchor looked
	// up in the whole repository matches the row that declares it, because the
	// anchor string is written in this file. Scoping to the package that would
	// implement the feature is what makes the lookup mean something.
	//
	// An absence claim is about a feature, not about a repository: exec.Command
	// exists all over the code for unrelated reasons, and what the matrix says
	// is that MCP management never launches a server. Scoping the check to the
	// package that would do the launching is what makes the claim mean that.
	Scope string
}

// ExtensionMatrix is the declared matrix, restricted to the cells this build
// can check mechanically. Media and warm-up are declared as unmanaged with no
// anchor, which is what the document says: an unmanaged point has nothing to
// find, and inventing an anchor for it would invent the feature.
func ExtensionMatrix() []ExtensionPoint {
	return []ExtensionPoint{
		{Name: "instructions", Managed: true, Anchor: "func ForClient(library string", Scope: "prompts"},
		{Name: "mcp local config", Managed: true, Anchor: "func Apply(configPath, backupsDir string", Scope: "mcp"},
		{Name: "mcp server launch", Managed: false, Absence: "exec.Command", Scope: "mcp"},
		{Name: "skills shared root", Managed: true, Anchor: `".agents", "skills"`},
		{Name: "claude mcp config", Managed: false, Absence: ".claude.json", Scope: "prompts"},
		// Media and warm-up are declared "none" in docs/spec/扩展适配矩阵.md, and
		// that sentence used to be unchecked prose: the document said "the whole
		// repository has no such adapter" and nothing would notice if one appeared.
		// The absence rows make it a fact a test reads, in the same shape as the
		// MCP-launch row.
		{Name: "media adapters", Managed: false, Absence: "MediaAdapter", Scope: "gateway"},
		{Name: "warmup adapters", Managed: false, Absence: "WarmupAdapter", Scope: "gateway"},
	}
}
