//go:build darwin && cgo

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/trees"
)

const cleanAvailable = true

const terminateGrace = 300 * time.Millisecond

// runClean previews or terminates the processes a check would report.
//
// The plan is computed once and printed before anything is signalled, so "-n" and
// the real run describe the same decisions. Without a positional target it is a
// batch run, and Plan refuses every orphan in one -- an orphan has to be named,
// because ppid==1 cannot distinguish a terminal's leftover from a service
// launchd is deliberately keeping alive.
func runClean(args []string) int {
	flags := flag.NewFlagSet("clean", flag.ContinueOnError)
	dryRun := flags.Bool("n", false, "print the plan without signalling")
	dryRunLong := flags.Bool("dry-run", false, "print the plan without signalling")
	codexHome := flags.String("codex-home", "", "Codex home directory")
	agentHome := flags.String("agent-home", "", "user home for session roots")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	preview := *dryRun || *dryRunLong
	targets := flags.Args()

	samples, now := readProcessSamples()
	if len(samples) == 0 {
		fmt.Fprintln(os.Stderr, "进程表不可用，未做任何改动。")
		return 1
	}
	roots := sessionRoots(*codexHome, *agentHome)
	scan := scanProcesses(samples, agents.BuiltinProfiles(), roots, now, readProcessArgs)
	if len(scan.anomalies) == 0 {
		fmt.Fprintln(os.Stdout, emptyCleanReport(noFloorProfiles(agents.BuiltinProfiles())))
		return 0
	}
	selected, err := selectAnomalies(scan.anomalies, targets)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ %v\n", err)
		return 2
	}
	if len(selected) == 0 {
		fmt.Println("没有可批量清理的异常（孤儿必须逐条点名：agentisland clean <pid>）。")
		return 0
	}

	// The re-check table is read immediately before planning: that gap is exactly
	// the window in which a pid can change owner.
	freshSamples, freshNow := readProcessSamples()
	plan := cleaner.Plan(cleaner.PlanInput{
		Anomalies: selected,
		Scanned:   scan.table,
		Fresh:     hitsOf(freshSamples),
		Own:       cleaner.SelfAndAncestors(),
		Activity:  activityOf(roots, freshNow),
		Batch:     len(targets) == 0,
	})

	fmt.Printf("%s %d 条异常，计划涉及 %d 个进程：\n", previewLabel(preview), len(selected), len(plan.Steps))
	for _, step := range plan.Steps {
		identity := step.Identity
		if identity == "" {
			identity = "—"
		}
		fmt.Printf("  %s · pid %d · %s · %s\n", step.Action.Label(), step.PID, identity, step.Anomaly)
	}
	signalled := plan.SignalledSteps()
	if len(signalled) == 0 {
		fmt.Println()
		fmt.Println("没有可以动手的进程——上面每一条都说明了为什么跳过。")
		return 0
	}
	if !cleanShouldSignal(preview, signalled) {
		fmt.Println()
		fmt.Println("预览不发任何信号。去掉 -n 才会终止。")
		return 0
	}

	terminate := func(pid int) {
		cleaner.Terminate(pid, func(target, signal int) error {
			return syscall.Kill(target, syscall.Signal(signal))
		}, processIsAlive, terminateGrace)
	}
	result, readFailed := executeAndVerify(plan, terminate, scan.memory, time.Sleep, readProcessSamples)

	fmt.Println()
	fmt.Printf("发出终止信号 %d 个；复核后确认退出 %d 个。\n", len(signalled), len(result.Confirmed))
	if len(result.StillRunning) > 0 {
		parts := make([]string, 0, len(result.StillRunning))
		for _, pid := range result.StillRunning {
			parts = append(parts, fmt.Sprint(pid))
		}
		fmt.Printf("⚠️ 仍在运行：%s\n", strings.Join(parts, " "))
	}
	if readFailed {
		// The re-check could not read the table, so nothing can be confirmed. That
		// is not "the kill failed" and not "it succeeded": it is an unknown result,
		// and it has to say so instead of printing the zero it happened to compute.
		fmt.Println("复核无法读取进程表，本次终止结果未知（已发出的信号不撤回）。")
		return 1
	}
	if len(result.Confirmed) == 0 {
		// Nothing was confirmed gone, so the run did not clean anything up. Saying
		// it succeeded would make a failed kill look like a completed one.
		return 1
	}
	fmt.Printf("回收内存约 %d MB（只统计确认退出的那些）\n", result.ReclaimedMemoryBytes/(1024*1024))
	return 0
}

// executeAndVerify signals the plan, waits out the grace plus the re-check delay,
// then reads the table again and compares.
//
// The read is reported as a separate outcome instead of being discarded: an
// unreadable table leaves every target unconfirmed, and "confirmed 0" prints the
// same number whether the processes survived or nothing could be observed. The
// caller must be able to tell those apart, so this returns the failure rather than
// folding it into an empty result.
func executeAndVerify(plan cleaner.KillPlan, terminate func(int), memory map[int]uint64, wait func(time.Duration), read func() ([]processSample, time.Time)) (cleaner.CleanVerification, bool) {
	cleaner.Execute(plan, terminate)
	wait(time.Duration(cleaner.RecheckDelay) * time.Millisecond)
	after, _ := read()
	if len(after) == 0 {
		return cleaner.CleanVerification{}, true
	}
	return cleaner.Verify(hitsOf(after), plan.SignalledSteps(), memory), false
}

// cleanShouldSignal is the one place that decides whether this run may send a
// signal. A preview never does, and an empty target list never does -- both are
// "nothing happened" answers, not a quieter kind of kill.
func cleanShouldSignal(preview bool, signalled []cleaner.KillStep) bool {
	return !preview && len(signalled) > 0
}

// emptyCleanReport is what a run with nothing to clean says.
//
// "No anomalies" would overstate what this run looked for. The scan answers one
// question -- orphaned processes -- and sustained load is not part of it: that needs
// a continuous window (check --observe), and a profile with no declared CPU floor can
// never produce the verdict at all. Naming the uncovered profiles is the honest form:
// it tells the operator which agents were never candidates instead of letting a
// blanket "nothing to clean" stand for a wider claim.
func emptyCleanReport(noFloor []string) string {
	report := "本次扫描未发现疑似孤儿进程。持续高负载不在本次判据范围内：它需要连续观测，用 agentisland check --observe 判。"
	if len(noFloor) > 0 {
		report += fmt.Sprintf("下列档案未声明 CPU 下限，本就不产出该项：%s。", strings.Join(noFloor, "、"))
	}
	return report
}

// noFloorProfiles names the profiles that cannot produce a sustained-load verdict,
// sorted so two runs print the same sentence.
func noFloorProfiles(profiles []agents.AgentProfile) []string {
	var ids []string
	for _, profile := range profiles {
		if profile.CPUFloor == nil && len(profile.ProcessNames) > 0 {
			ids = append(ids, profile.ID)
		}
	}
	sort.Strings(ids)
	return ids
}
func previewLabel(preview bool) string {
	if preview {
		return "【预览】"
	}
	return "将要终止"
}

// selectAnomalies applies the operator's targets. A pid, a profile id or a type
// label all name the same row, and an unmatched target is an error rather than an
// empty run: silently doing nothing would look like there was nothing to do.
func selectAnomalies(anomalies []cleaner.Anomaly, targets []string) ([]cleaner.Anomaly, error) {
	if len(targets) == 0 {
		out := make([]cleaner.Anomaly, 0, len(anomalies))
		for _, anomaly := range anomalies {
			if anomaly.BatchCleanable() {
				out = append(out, anomaly)
			}
		}
		return out, nil
	}
	wanted := make(map[string]bool, len(targets))
	for _, target := range targets {
		wanted[strings.ToLower(strings.TrimSpace(target))] = true
	}
	var out []cleaner.Anomaly
	for _, anomaly := range anomalies {
		if wanted[fmt.Sprint(anomaly.PID)] || wanted[strings.ToLower(anomaly.ProfileID)] || wanted[strings.ToLower(anomaly.Type.Label())] {
			out = append(out, anomaly)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有匹配的可清理目标：%s（可按 pid、档案 id 或类型名指定）", strings.Join(targets, " "))
	}
	return out, nil
}

func hitsOf(samples []processSample) []trees.Hit {
	hits := make([]trees.Hit, 0, len(samples))
	for _, sample := range samples {
		hits = append(hits, trees.Hit{
			PID: uint32(sample.pid), PPID: sample.ppid, Name: sample.name, Path: sample.path,
			Memory: sample.memory, Zombie: sample.zombie,
		})
	}
	return hits
}

// activityOf observes every profile named by a session root. The order is fixed so
// two runs over the same tree cannot produce a different map for the same input.
func activityOf(roots map[string][]string, now time.Time) map[string]cleaner.SessionActivity {
	ids := make([]string, 0, len(roots))
	for id := range roots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make(map[string]cleaner.SessionActivity, len(ids))
	for _, id := range ids {
		out[id] = cleaner.ObserveSessionActivity(roots[id], now)
	}
	return out
}
