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
	"agentisland.local/core/trees"
)

const checkAvailable = true

// procScan is one scan's result. The anomalies, the table they came from and the
// memory readings travel together because clean's re-check must be taken against
// the same scan that produced the list -- a fresh table compared with an old list
// is not a re-check at all.
type procScan struct {
	anomalies []cleaner.Anomaly
	table     []trees.Hit
	memory    map[int]uint64
}

func scanProcesses(samples []processSample, profiles []agents.AgentProfile, roots map[string][]string, now time.Time, readArgs func(int) []string) procScan {
	scan := procScan{memory: make(map[int]uint64, len(samples))}
	activity := make(map[string]cleaner.SessionActivity)
	for _, sample := range samples {
		scan.table = append(scan.table, trees.Hit{
			PID: uint32(sample.pid), PPID: sample.ppid, Name: sample.name, Path: sample.path,
			Memory: sample.memory, Zombie: sample.zombie,
		})
		scan.memory[sample.pid] = sample.memory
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
				scan.anomalies = append(scan.anomalies, anomaly)
			}
		}
	}
	return scan
}

// scanOrphans is the classifier-only entry the check command and its tests use.
func scanOrphans(samples []processSample, profiles []agents.AgentProfile, roots map[string][]string, now time.Time, readArgs func(int) []string) []cleaner.Anomaly {
	return scanProcesses(samples, profiles, roots, now, readArgs).anomalies
}

func sessionRoots(codexHome, agentHome string) map[string][]string {
	home, _ := os.UserHomeDir()
	codex, agent := resolveHomes(codexHome, agentHome, home)
	// Only the agents whose local transcript layout this build has verified. A
	// profile without roots yields unknown activity, which never authorizes a kill.
	return codexClaudeSessionRoots(codex, defaultClaudeHome(agent))
}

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
	samples, now := readProcessSamples()
	if len(samples) == 0 {
		fmt.Fprintln(os.Stderr, "进程表不可用，排查未完成。")
		return 1
	}
	scan := scanProcesses(samples, agents.BuiltinProfiles(), sessionRoots(*codexHome, *agentHome), now, readProcessArgs)
	if len(scan.anomalies) == 0 {
		fmt.Println("本次扫描未发现疑似孤儿进程。")
	}
	for _, anomaly := range scan.anomalies {
		fmt.Printf("%s · PID %d · %s\n", anomaly.AgentName, anomaly.PID, "疑似"+anomaly.Type.Label())
	}
	fmt.Println("会话静默检查覆盖 Codex 和 Claude Code 的本地会话目录。无法读取会话活动的进程状态未知。单次采样未评估持续高负载。")
	return 0
}
