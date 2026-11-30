package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentisland.local/core/gateway/config"
)

// runGatewayConfig is the GW-09 CLI surface for the configuration itself:
// validate, preview a candidate, publish one, and read the change trail.
//
// Every subcommand but publish is read-only. publish previews by default and
// writes only when --apply is passed, because "run the command again with the
// flag" is a cheaper correction than an unintended write to a file a running
// gateway is serving.
//
// The earlier version of this file declared that writing was deliberately out
// of scope until a merge-and-lock story existed, so that the CLI would not
// become a second writer. That story is present now — config.Store previews,
// backs up, takes a cross-process lock and publishes atomically, and
// PublishWithAudit records what changed — so the limit has been replaced by an
// implementation of it rather than dropped.
func runGatewayConfig(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway config <validate|diff|publish|audit> --config <file>")
		return 2
	}
	switch args[0] {
	case "validate":
		return configValidate(args[1:])
	case "diff":
		return configDiff(args[1:])
	case "publish":
		return configPublish(args[1:])
	case "audit":
		return configAudit(args[1:])
	}
	fmt.Fprintln(os.Stderr, "unknown config subcommand:", args[0])
	return 2
}

// configPublish previews a candidate against the config in use and, only with
// --apply, publishes it.
//
// The two steps are separate commands rather than one flag on diff because the
// answer a person needs before deciding is the same answer a script needs after
// deciding: the diff. Preview validates too, so an invalid candidate never
// reaches the write path.
//
// The write path is Store.Update, not Publish: Update validates, takes the
// cross-process lock, backs the current file up and publishes atomically. A
// direct Publish here would be exactly the second writer the previous comment
// was worried about.
func configPublish(args []string) int {
	flags := flag.NewFlagSet("gateway config publish", flag.ContinueOnError)
	configPath := flags.String("config", "", "path to the config in use")
	candidate := flags.String("candidate", "", "path to the candidate config")
	apply := flags.Bool("apply", false, "write the candidate; without it only the preview is printed")
	actor := flags.String("actor", "", "who is making the change (recorded in the audit trail)")
	reason := flags.String("reason", "", "why the change is made (recorded in the audit trail)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || *candidate == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway config publish --config <current> --candidate <next> [--apply --actor <who> --reason <why>]")
		return 2
	}
	next, err := config.Load(*candidate)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	// The lock guards the config file itself, next to it, so two publishers on
	// the same file cannot both pass the preview and then both write.
	lock, err := config.LockFor(*configPath + ".lock")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	store, err := config.NewStore(*configPath, lock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	out := struct {
		Applied bool          `json:"applied"`
		Changes []config.Diff `json:"changes"`
		Audit   string        `json:"audit,omitempty"`
	}{}
	if !*apply {
		changes, err := store.Preview(next, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway:", err)
			return 1
		}
		out.Changes = changes
		if out.Changes == nil {
			out.Changes = []config.Diff{}
		}
		encode(out)
		return 0
	}
	changes, err := store.Update(next, nil, true)
	if err != nil {
		// Update leaves the file and the in-memory state untouched on refusal,
		// so reporting exit 1 here describes a config that is still the old one.
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	out.Applied = true
	out.Changes = changes
	if out.Changes == nil {
		out.Changes = []config.Diff{}
	}
	// The audit entry is appended here rather than through PublishWithAudit.
	// That helper publishes and then records, which would mean a second publish
	// — this one outside the lock Store.Update took, and after the point where
	// the operator was told the change was applied. Appending directly keeps one
	// writer and one publish.
	//
	// The entry is written after the publish, so a failure here means "applied
	// without a trail" rather than "not applied". Reporting it as a failure
	// would invite a retry that publishes the same change twice.
	record := config.AuditRecord{
		AtMS:   time.Now().UnixMilli(),
		Actor:  *actor,
		Reason: *reason,
		Diff:   changes,
		Backup: backupName(*configPath),
	}
	if err := config.AppendAudit(config.AuditPathFor(*configPath), record); err != nil {
		out.Audit = err.Error()
	}
	encode(out)
	return 0
}

// backupName reports the backup file Store.Update keeps next to the config, or
// the empty string when there is none. The record names the file so an operator
// can find the previous bytes without the journal carrying them.
func backupName(configPath string) string {
	dir := filepath.Dir(configPath)
	// The newest generation is config.backup when it is the first, otherwise
	// config.backup.N. Reporting the wrong one would send an operator to a
	// older file than the one this change actually protected.
	best := ""
	bestGen := -1
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "config.backup":
			if bestGen < 0 {
				best, bestGen = name, 0
			}
		case strings.HasPrefix(name, "config.backup."):
			gen, err := strconv.Atoi(strings.TrimPrefix(name, "config.backup."))
			if err != nil {
				continue
			}
			if gen > bestGen {
				best, bestGen = name, gen
			}
		}
	}
	return best
}

// configValidate reports every problem at once, which is what a preview is for.
func configValidate(args []string) int {
	flags := flag.NewFlagSet("gateway config validate", flag.ContinueOnError)
	path := flags.String("config", "", "path to gateway config.yaml")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *path == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway config validate --config <file>")
		return 2
	}
	cfg, err := config.Load(*path)
	out := struct {
		Valid   bool   `json:"valid"`
		Error   string `json:"error,omitempty"`
		Summary string `json:"summary,omitempty"`
	}{}
	if err != nil {
		// A refusal is the answer, not a crash: exit 1 says "read it, it is not
		// valid", while 2 above means "you called it wrong".
		out.Error = err.Error()
		encode(out)
		return 1
	}
	out.Valid, out.Summary = true, config.Describe(cfg)
	encode(out)
	return 0
}

// configDiff shows what changes between the file on disk and a candidate.
func configDiff(args []string) int {
	flags := flag.NewFlagSet("gateway config diff", flag.ContinueOnError)
	current := flags.String("config", "", "path to the config in use")
	candidate := flags.String("candidate", "", "path to the candidate config")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *current == "" || *candidate == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway config diff --config <current> --candidate <next>")
		return 2
	}
	from, err := config.Load(*current)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	to, err := config.Load(*candidate)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	diff := config.Preview(from, to)
	out := struct {
		Changes []config.Diff `json:"changes"`
	}{Changes: diff}
	if out.Changes == nil {
		out.Changes = []config.Diff{}
	}
	encode(out)
	return 0
}

// configAudit reads the change trail next to the config.
func configAudit(args []string) int {
	flags := flag.NewFlagSet("gateway config audit", flag.ContinueOnError)
	path := flags.String("config", "", "path to gateway config.yaml")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *path == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway config audit --config <file>")
		return 2
	}
	records, err := config.ReadAudit(config.AuditPathFor(*path))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	out := struct {
		Records []config.AuditRecord `json:"records"`
	}{Records: records}
	if out.Records == nil {
		out.Records = []config.AuditRecord{}
	}
	encode(out)
	return 0
}

// encode writes the JSON answer with indentation, so a person can read it too.
func encode(value any) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(value)
}
