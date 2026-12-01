package uiassets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"agentisland.local/core/gateway/billing"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

type GatewayLedger struct {
	Configured        bool                        `json:"configured"`
	Dir               string                      `json:"dir"`
	Entries           int                         `json:"entries"`
	Requests          int                         `json:"requests"`
	Attempts          int                         `json:"attempts"`
	Unlinked          int                         `json:"unlinked"`
	Reason            string                      `json:"reason"`
	Accounts          []ledger.AccountRecordCount `json:"accounts"`
	Models            []ledger.ModelRecordCount   `json:"models"`
	BillingConfigured bool                        `json:"billing_configured"`
	BillingReason     string                      `json:"billing_reason,omitempty"`
	Bill              *billing.BillDocument       `json:"bill,omitempty"`
	// Quotas is the declared allowances with their recorded usage, and it is
	// deliberately not part of Bill: an allowance is measured in tokens, so it
	// needs no price table, and a broken price table must not take the
	// allowances down with it.
	Quotas []billing.QuotaRow `json:"quotas"`
}

func ReadGatewayLedger(dir, configPath string) GatewayLedger {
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
	view.Accounts = ledger.CountAccountRecords(entries)
	view.Models = ledger.CountModelRecords(entries)
	if configPath == "" {
		return view
	}
	if !filepath.IsAbs(configPath) {
		view.BillingReason = "网关配置文件需要绝对路径。"
		return view
	}
	view.BillingConfigured = true
	cfg, err := config.Load(configPath)
	if err != nil {
		view.BillingReason = "配置文件无法加载：" + err.Error()
		return view
	}
	// The allowances come from the config and the journal alone, so they are
	// read before pricing: a price table that cannot be used says nothing about
	// what a token, group or route is allowed to spend.
	view.Quotas = billing.QuotasFromLedger(&cfg, entries)
	doc, err := billing.BuildBillDocument(&cfg, entries)
	if err != nil {
		view.BillingReason = "价目表无法用于当前账本：" + err.Error()
		return view
	}
	view.Bill = &doc
	return view
}
