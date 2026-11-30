package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"agentisland.local/core/gateway/config"
)

// runGatewayConfig is the GW-09 CLI surface for the configuration itself:
// validate, preview a candidate, publish one, and read the change trail.
//
// Publishing requires an explicit --apply flag.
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
		// RunTime names what this command can and cannot make true. It wrote
		// the file; it cannot make already-running instances reload it, and
		// saying "applied" without that would overstate the effect.
		RunTime string `json:"runtime,omitempty"`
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
	changes, auditErr, err := store.UpdateWithAudit(next, nil, config.AuditRecord{Actor: *actor, Reason: *reason})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	out.Applied = true
	out.Changes = changes
	if out.Changes == nil {
		out.Changes = []config.Diff{}
	}
	if auditErr != nil {
		out.Audit = auditErr.Error()
	}
	// The running gateway is not reachable from here: the state directory
	// holding the instance lock is not part of the config path, so this command
	// cannot signal the process it would have to signal. What it can do is state
	// the truth about the two ways the file takes effect, because the earlier
	// wording ("until restarted") was written before serve handled SIGHUP and
	// now sends an operator into an unnecessary downtime.
	out.RunTime = "configuration file written; a running gateway reloads it on SIGHUP, and still needs a restart for routing or member changes"
	encode(out)
	return 0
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
