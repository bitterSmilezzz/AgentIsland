package uiassets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"agentisland.local/core/gateway/ledger"
)

// GatewayLedger is the desktop's read-only window onto a gateway journal.
//
// The gateway is a separate process with its own --state-dir, chosen by the
// operator on every command line; the desktop has no way to discover it. So the
// directory is a declared setting, not a guess: reading the wrong directory
// would report another install's spend as this machine's, which is worse than
// reporting nothing.
//
// Three states are kept apart on purpose. "Not configured" is not "configured
// but empty": one means the operator has not connected a gateway, the other
// means a connected gateway has served nothing. Folding either into zero
// would tell the user they spent nothing when nobody measured it.
type GatewayLedger struct {
	// Configured reports whether a state directory was declared.
	Configured bool `json:"configured"`
	// Dir is the declared directory, empty when not configured.
	Dir string `json:"dir"`
	// Entries is how many reconciled records the journal holds.
	Entries int `json:"entries"`
	// Requests and Attempts are the ledger's own denominators.
	Requests int `json:"requests"`
	Attempts int `json:"attempts"`
	// Unlinked counts records written before request ids existed.
	Unlinked int `json:"unlinked"`
	// Reason explains a configured journal that could not be read.
	Reason string `json:"reason"`
	// Accounts groups intents by the account frozen in the journal. Empty when
	// readable but no records exist yet; omitted only when not configured.
	Accounts []ledger.AccountIntentCount `json:"accounts"`
	// Models groups ledger rows by the route model frozen on the intent.
	Models []ledger.ModelIntentCount `json:"models"`
}

// ReadGatewayLedger reads the journal under dir without creating anything.
//
// It never calls ledger.New: opening a journal is a write (it creates the
// directory), and a diagnostic view must not leave that behind. ReadEntries is
// the read-only entry, and an unknown schema version is an error rather than
// a quarantine move.
func ReadGatewayLedger(dir string) GatewayLedger {
	view := GatewayLedger{Dir: dir}
	if dir == "" {
		return view
	}
	view.Configured = true
	if !filepath.IsAbs(dir) {
		view.Reason = "请设置网关状态目录的绝对路径。"
		return view
	}
	journal := filepath.Join(dir, "ledger")
	if _, err := os.Stat(journal); errors.Is(err, fs.ErrNotExist) {
		view.Reason = "状态目录下没有账本。"
		return view
	}
	entries, err := ledger.ReadEntries(journal)
	if err != nil {
		view.Reason = "账本读取失败，请检查目录权限与账本格式。"
		return view
	}
	counts := ledger.CountRequests(entries)
	view.Entries = len(entries)
	view.Requests = int(counts.RecordedRequests)
	view.Attempts = int(counts.RecordedAttempts)
	view.Unlinked = int(counts.UnlinkedEntries)
	view.Accounts = ledger.CountAccountsByIntent(entries)
	view.Models = ledger.CountModelsByIntent(entries)
	return view
}
