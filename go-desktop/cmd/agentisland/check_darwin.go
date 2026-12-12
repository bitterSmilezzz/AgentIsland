//go:build darwin && cgo

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/settings"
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
	// profile without roots yields unknown activity, which never authorizes a kill,
	// so adding a root here is the only way to extend the evidence set -- and every
	// root must already exist in the sampler's own tokenRoots so the CLI and the
	// window cannot disagree about where an agent keeps its sessions.
	roots := codexClaudeSessionRoots(codex, defaultClaudeHome(agent))
	if agent == "" {
		return roots
	}
	roots["dim"] = []string{filepath.Join(agent, ".dimcode", "v2", "data", "sessions")}
	roots["zcode"] = []string{filepath.Join(agent, ".zcode", "cli", "rollout")}
	roots["workbuddy"] = []string{filepath.Join(agent, ".workbuddy", "projects")}
	roots["workbuddy-ai"] = []string{filepath.Join(agent, ".workbuddy-ai", "projects")}
	roots["qoder"] = []string{filepath.Join(agent, ".qoder", "projects")}
	roots["dsh"] = []string{
		filepath.Join(agent, ".dsh", "sessions"),
		filepath.Join(agent, ".dsh", "storages", "session_projcache", "sessions"),
	}
	roots["antigravity"] = []string{filepath.Join(agent, ".gemini", "antigravity", "brain")}
	return roots
}

func runCheck(args []string) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	codexHome := flags.String("codex-home", "", "Codex home directory")
	agentHome := flags.String("agent-home", "", "user home for session roots")
	// --observe uses the configured sustained window. Without it, a single sample
	// is taken and the report says the sustained-load half was not evaluated.
	observe := flags.Bool("observe", false, "sample repeatedly over the configured window to judge sustained load")
	settingsDir := flags.String("settings-dir", "", "explicit directory for settings.json")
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
	roots := sessionRoots(*codexHome, *agentHome)
	scan := scanProcesses(samples, agents.BuiltinProfiles(), roots, now, readProcessArgs)
	reportCheck(os.Stdout, scan, roots, *observe, func() {
		reportWithObservation(scan, roots, *settingsDir)
	})
	return 0
}

// reportCheck prints what one scan found.
//
// The orphan half always prints. --observe adds the sustained-load half rather than
// replacing it: the archive's check produced both classes from one scan, and
// splitting them made a run that says "持续高负载" read as if it had also looked for
// orphans -- it had not.
//
// The observation half is a callback so this sequence can be exercised without
// waiting out a real window, and so "does --observe still report orphans" becomes
// an assertion about behaviour rather than about the source text.
func reportCheck(w io.Writer, scan procScan, roots map[string][]string, observe bool, observeHalf func()) {
	reportOrphans(w, scan)
	fmt.Fprintf(w, "会话静默检查覆盖 %d 个档案的本地会话目录%s。未列出会话目录的档案状态未知，不据此判定孤儿。\n", len(roots), coveredAgentList(roots))
	if observe {
		observeHalf()
		return
	}
	fmt.Fprintln(w, "单次采样未评估持续高负载，需要它请加 --observe。")
}

// reportOrphans prints the orphan half. It is one function so the default run and
// the --observe run cannot describe the same scan differently -- and it writes to
// the writer it is given, so what a user reads can be asserted directly.
func reportOrphans(w io.Writer, scan procScan) {
	if len(scan.anomalies) == 0 {
		fmt.Fprintln(w, "本次扫描未发现疑似孤儿进程。")
		return
	}
	for _, anomaly := range scan.anomalies {
		fmt.Fprintf(w, "%s · PID %d · %s\n", anomaly.AgentName, anomaly.PID, "疑似"+anomaly.Type.Label())
	}
}

// coveredAgentList names the agents whose sessions were actually observed, sorted
// so two runs over the same machine print the same sentence.
func coveredAgentList(roots map[string][]string) string {
	ids := make([]string, 0, len(roots))
	for id := range roots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return "（" + strings.Join(ids, "、") + "）"
}

// reportWithObservation runs the sustained-load half.
//
// The window and the CPU threshold come from the operator's settings, and a
// settings read failure falls back to the documented defaults -- the same source
// the workbench uses, so the CLI cannot invent a threshold the app does not have.
func reportWithObservation(scan procScan, roots map[string][]string, settingsDir string) int {
	current, err := settings.NewStore(settingsDir).ReadOnly()
	if err != nil {
		current = settings.Default()
	}
	window := time.Duration(current.RunawayDurationThreshold * float64(time.Second))
	plan := cleaner.ObservationPlanFor(window, current.RunawayCPUThreshold)
	if plan.Duration <= 0 {
		fmt.Println("未声明持续观测窗口，本轮不判持续高负载。")
		return 0
	}
	fmt.Printf("正在观测持续高负载：窗口 %s，每 %s 采一读，共 %d 读。\n", window, plan.Interval, plan.Samples)
	verdicts := observeFrames(pidsOf(scan.table), plan, sampleCPUFrames(), time.Sleep)
	sustained := 0
	for _, verdict := range verdicts {
		if verdict.Verdict != nil && *verdict.Verdict {
			fmt.Printf("持续高负载 · PID %d · %s\n", verdict.PID, verdict.Reason)
			sustained++
		}
	}
	if sustained == 0 {
		fmt.Println("观测窗口内没有持续高于阈值的进程。（「没测到」不等于「没卡死」，读数不足窗口时一律记为未测。）")
	}
	return 0
}

// observeFrames is the sampling loop, with the readings and the wait injected so
// a test can run a whole window in microseconds instead of minutes.
//
// CPU is a difference between two readings of the same process instance. A
// process that restarted in between has a new start instant and the difference is
// refused (sampleCPU returns ok=false) rather than computed across two different
// processes, which would report a spike that never happened.
func observeFrames(pids []int, plan cleaner.ObservationPlan, frame func() (map[int]float64, time.Time), wait func(time.Duration)) []cleaner.HungVerdict {
	observer := cleaner.NewHungObserver(pids, plan)
	var last time.Time
	for step := 0; step < plan.Samples; step++ {
		if step > 0 {
			wait(plan.Interval)
		}
		sample, stamp := frame()
		last = stamp
		observer.Observe(stamp, sample)
	}
	if last.IsZero() {
		last = time.Now()
	}
	// The verdict is asked at the last reading's instant, not at the wall clock
	// after the loop: the window is the span the readings actually cover.
	return observer.Verdicts(last)
}

// sampleCPUFrames reads the process table and converts two consecutive readings
// into CPU percentages.
func sampleCPUFrames() func() (map[int]float64, time.Time) {
	previous := map[int]sampleMark{}
	cpus := float64(runtime.NumCPU())
	var lastAt time.Time
	return func() (map[int]float64, time.Time) {
		samples, now := readProcessSamples()
		delta := 0.0
		if !lastAt.IsZero() {
			delta = now.Sub(lastAt).Seconds()
		}
		lastAt = now
		measured := map[int]float64{}
		for _, sample := range samples {
			mark := sampleMark{start: sample.start, cpu: sample.cpuNs}
			if baseline, ok := previous[sample.pid]; ok {
				if value, valid := sampleCPU(baseline, sample, delta, cpus); valid {
					measured[sample.pid] = value
				}
			}
			previous[sample.pid] = mark
		}
		return measured, now
	}
}

func pidsOf(table []trees.Hit) []int {
	pids := make([]int, 0, len(table))
	for _, hit := range table {
		pids = append(pids, int(hit.PID))
	}
	return pids
}
