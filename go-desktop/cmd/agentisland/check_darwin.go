//go:build darwin && cgo

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
)

const checkAvailable = true

func runCheck(args []string) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	codexHome := flags.String("codex-home", "", "Codex home directory")
	agentHome := flags.String("agent-home", "", "user home for session roots")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "用法：agentisland check [--codex-home <目录>] [--agent-home <目录>]")
		return 2
	}
	home, _ := os.UserHomeDir()
	codex, agent := resolveHomes(*codexHome, *agentHome, home)
	samples, now := readProcessSamples()
	if len(samples) == 0 {
		fmt.Fprintln(os.Stderr, "进程表不可用，排查未完成。")
		return 1
	}
	// These agents have session roots that the sampler already uses for
	// transcript activity. Billing roots alone cannot establish inactivity.
	roots := codexClaudeSessionRoots(codex, defaultClaudeHome(agent))
	anomalies := scanOrphans(samples, agents.BuiltinProfiles(), roots, now, readProcessArgs)
	if len(anomalies) == 0 {
		fmt.Println("本次扫描未发现疑似孤儿进程。")
	}
	for _, anomaly := range anomalies {
		fmt.Printf("%s · PID %d · %s\n", anomaly.AgentName, anomaly.PID, "疑似"+anomaly.Type.Label())
	}
	fmt.Println("会话静默检查覆盖 Codex 和 Claude Code 的本地会话目录。无法读取会话活动的进程状态未知。单次采样未评估持续高负载。")
	return 0
}

// scanOrphans uses the desktop sampler’s profiles and transcript directory layout.
// Argument and file lookups happen only for candidate processes and profiles.
func scanOrphans(samples []processSample, profiles []agents.AgentProfile, roots map[string][]string, now time.Time, readArgs func(int) []string) []cleaner.Anomaly {
	var out []cleaner.Anomaly
	activity := make(map[string]cleaner.SessionActivity)
	for _, sample := range samples {
		if sample.pid <= cleaner.MinTargetPID || sample.ppid != 1 || sample.zombie {
			continue
		}
		var argv []string
		if interpreterName(sample.path) != "" || interpreterName(sample.name) != "" {
			argv = readArgs(sample.pid)
		}
		for _, profile := range profiles {
			if len(profile.ProcessNames) == 0 || !cleaner.ProfileMatchesArgv(profile, sample.name, sample.path, argv) {
				continue
			}
			observed, ok := activity[profile.ID]
			if !ok {
				observed = cleaner.ObserveSessionActivity(roots[profile.ID], now)
				activity[profile.ID] = observed
			}
			if anomaly, ok := cleaner.Classify(profile, cleaner.ClassifyInput{
				PID: sample.pid, PPID: int(sample.ppid), Name: sample.name, Path: sample.path, Argv: argv,
				MemoryBytes: sample.memory, Activity: observed,
			}); ok {
				out = append(out, anomaly)
			}
		}
	}
	return out
}
