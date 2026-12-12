package main

/*
#cgo LDFLAGS: -framework Foundation
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/sysctl.h>
#include <sys/types.h>
#include <stdlib.h>
#include <string.h>


static int processArgs(int pid, char *out, int outLen) {
	int mib[3] = {CTL_KERN, KERN_PROCARGS2, pid};
	size_t size = 0;
	if (sysctl(mib, 3, NULL, &size, NULL, 0) != 0 || size <= 0) { return -1; }
	char *buffer = (char *)malloc(size);
	if (!buffer) { return -1; }
	if (sysctl(mib, 3, buffer, &size, NULL, 0) != 0) { free(buffer); return -1; }
	int argc = *(int *)buffer;
	char *cursor = buffer + sizeof(int);
	char *end = buffer + size;
	while (cursor < end && *cursor) { cursor++; }
	while (cursor < end && !*cursor) { cursor++; }
	int written = 0;
	int count = 0;
	while (cursor < end && count < argc) {
		size_t length = strlen(cursor);
		if (written + (int)length + 1 >= outLen) { break; }
		memcpy(out + written, cursor, length);
		out[written + (int)length] = '\n';
		written += (int)length + 1;
		count++;
		cursor += length;
		while (cursor < end && !*cursor) { cursor++; }
	}
	free(buffer);
	return count;
}

// processState returns the kernel's status code for one pid, or -1 when the
// process is gone. 0 means it exists and is running; SZOMB (5) means it exited and
// is waiting to be collected.
static int processState(int pid) {
	struct proc_bsdinfo bsd;
	if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &bsd, sizeof(bsd)) != sizeof(bsd)) { return -1; }
	return bsd.pbi_status;
}

static int sampleProcesses(int *pids, unsigned long long *cpuNs, unsigned long long *memory, unsigned int *parents, unsigned long long *starts, int *zombies, char *names, char *paths, int cap, int nameLen, int pathLen) {
	int count = proc_listallpids(NULL, 0);
	if (count <= 0) { return -1; }
	int *buffer = (int *)malloc(sizeof(int) * (size_t)count);
	if (!buffer) { return -1; }
	count = proc_listallpids(buffer, sizeof(int) * (size_t)count);
	int written = 0;
	for (int i = 0; i < count && written < cap; i++) {
		char name[64];
		int got = proc_name(buffer[i], name, sizeof(name));
		if (got <= 0) { continue; }
		struct proc_taskinfo info;
		if (proc_pidinfo(buffer[i], PROC_PIDTASKINFO, 0, &info, sizeof(info)) != sizeof(info)) { continue; }
		struct proc_bsdinfo bsd;
		if (proc_pidinfo(buffer[i], PROC_PIDTBSDINFO, 0, &bsd, sizeof(bsd)) == sizeof(bsd)) { parents[written] = bsd.pbi_ppid; starts[written] = bsd.pbi_start_tvsec; zombies[written] = (bsd.pbi_status == SZOMB) ? 1 : 0; } else { parents[written] = 0; starts[written] = 0; zombies[written] = 0; }
		char path[1024];
		if (proc_pidpath(buffer[i], path, sizeof(path)) > 0) { strncpy(paths + (size_t)written * (size_t)pathLen, path, (size_t)pathLen - 1); } else { paths[(size_t)written * (size_t)pathLen] = 0; }
		paths[(size_t)written * (size_t)pathLen + (size_t)pathLen - 1] = 0;
		pids[written] = buffer[i];
		cpuNs[written] = info.pti_total_user + info.pti_total_system;
		memory[written] = info.pti_resident_size;
		strncpy(names + (size_t)written * (size_t)nameLen, name, (size_t)nameLen - 1);
		names[(size_t)written * (size_t)nameLen + (size_t)nameLen - 1] = 0;
		written++;
	}
	free(buffer);
	return written;
}
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/duration"
	"agentisland.local/core/events"
	"agentisland.local/core/installed"
	"agentisland.local/core/plan"
	"agentisland.local/core/report"
	"agentisland.local/core/sessioncatalog"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/settings"
	"agentisland.local/core/tasks"
	"agentisland.local/core/tokens"
	"agentisland.local/core/trees"
	"agentisland.local/desktop/internal/engine"
)

// zombiedStatus is the kernel's SZOMB (pbi_status 5): the process exited and its
// parent has not collected it yet.
const zombiedStatus = 5

// processIsAlive answers the only question the cleanup code should ask of a pid:
// is this process still running?
//
// It is deliberately not kill(pid, 0). A process that exited stays a zombie until
// its parent collects it, and a zombie answers that probe with success -- so a
// cleanup tool built on the raw call spends its grace window and a SIGKILL on a
// process that is already dead, then reports "仍在运行" for a kill that in fact
// worked. The sampler reads the same kernel field, so the CLI and the window cannot
// disagree about whether a process is alive.
func processIsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return aliveFromState(int(C.processState(C.int(pid))))
}

// aliveFromState is the rule itself, apart from the syscall that feeds it.
//
// Splitting it out is not cosmetic: a Go test file cannot use cgo ("use of cgo in
// test ... not supported"), so a rule written inside the C call could only be
// re-tested by calling the same C function, which proves nothing. As a pure
// function it can be pinned directly, including the two answers macOS actually
// gives for a process that already exited.
func aliveFromState(state int) bool {
	switch state {
	case -1:
		// On macOS proc_pidinfo answers -1 for a zombie: it can no longer describe
		// the process. "Cannot classify" is not "alive" -- signalling it would be a
		// guess, and treating it as running is exactly the raw kill(0) behaviour
		// this function replaces.
		return false
	case zombiedStatus:
		// SZOMB: exited, waiting to be collected. It holds no work and no session.
		return false
	default:
		return true
	}
}

type processObservation struct {
	pid   int
	start uint64
	state engine.SustainedObservation
}

type processSampler struct {
	mu           sync.Mutex
	last         map[int]sampleMark
	lastTime     time.Time
	profiles     []agents.AgentProfile
	table        []trees.Hit
	apps         *installed.Apps
	cliNames     []string
	codexHome    string
	claudeHome   string
	agentHome    string
	catalog      sessioncatalog.Store
	catalogAt    time.Time
	lastWrite    map[string]int64
	observations map[string]processObservation
	// memoryGrowth keeps one bounded RSS series per profile so the sustained
	// growth rule can be evaluated. Steady high RSS must never score here.
	memoryGrowth map[string]*engine.MemoryGrowthWindow
	// lastCPUValid says which pids had a usable CPU reading in the last sample.
	// The snapshot's float cannot distinguish an unmeasured 0 from a real one, so
	// a reader that prints "0.0%" for both would claim knowledge it lacks.
	lastCPUValid   map[int]bool
	tokenRoots     map[string][]string
	usageDB        map[string]tokens.Database
	notifyOutbound func(events.Event)
	tokenUsage     map[string]*engine.TokenUsage
	tokenAt        time.Time
	claudePath     string
	claudeMod      int64
	claudeProbe    sessionprobe.Probe
	codexPath      string
	codexMod       int64
	codexProbe     sessionprobe.Probe
	zcodePath      string
	zcodeMod       int64
	zcodeProbe     sessionprobe.Probe
	zcodeAt        int64
	clinePath      string
	clineMod       int64
	clineProbe     sessionprobe.Probe
	rooPath        string
	rooMod         int64
	rooProbe       sessionprobe.Probe
	qoder          qoderTranscript
	dsh            dshTranscript
	antigravity    antigravityTranscript
	taskActivity   taskActivity
	// planCaptures is supplied by the desktop shell: only an enabled runtime
	// returns a cache, and a paused one exposes nothing.
	planCaptures func() *plan.Store
}

func defaultClaudeHome(agentHome string) string {
	if agentHome == "" {
		return ""
	}
	return filepath.Join(agentHome, ".claude")
}

func codexClaudeSessionRoots(codexHome, claudeHome string) map[string][]string {
	roots := make(map[string][]string, 2)
	if codexHome != "" {
		roots["codex"] = []string{filepath.Join(codexHome, "sessions")}
	}
	if claudeHome != "" {
		roots["claude"] = []string{filepath.Join(claudeHome, "projects"), filepath.Join(claudeHome, "sessions")}
	}
	return roots
}

func newProcessSampler(codexHome, agentHome string) *processSampler {
	profiles := agents.BuiltinProfiles()
	processNames := make([][]string, 0, len(profiles))
	for _, profile := range profiles {
		processNames = append(processNames, profile.ProcessNames)
	}
	cliNames := installed.CLINames(processNames)
	claudeHome := defaultClaudeHome(agentHome)
	roots := codexClaudeSessionRoots(codexHome, claudeHome)
	if agentHome != "" {
		roots["dim"] = []string{filepath.Join(agentHome, ".dimcode", "v2", "data", "sessions")}
		roots["zcode"] = []string{filepath.Join(agentHome, ".zcode", "cli", "rollout")}
		roots["workbuddy"] = []string{filepath.Join(agentHome, ".workbuddy", "projects")}
		roots["workbuddy-ai"] = []string{filepath.Join(agentHome, ".workbuddy-ai", "projects")}
		roots["opencode"] = nil
		roots["mimocode"] = nil
		roots["minimaxcode"] = nil
	}
	usageDB := map[string]tokens.Database{}
	if agentHome != "" {
		usageDB["dim"] = tokens.Database{Path: filepath.Join(agentHome, ".dimcode", "v2", "dimcode.sqlite"), Schema: "dim"}
		usageDB["zcode"] = tokens.Database{Path: filepath.Join(agentHome, ".zcode", "cli", "db", "db.sqlite"), Schema: "zcode"}
		usageDB["opencode"] = tokens.Database{Path: filepath.Join(agentHome, ".local", "share", "opencode", "opencode.db"), Schema: "opencode"}
		usageDB["mimocode"] = tokens.Database{Path: filepath.Join(agentHome, ".local", "share", "mimocode", "mimocode.db"), Schema: "opencode"}
		usageDB["minimaxcode"] = tokens.Database{Path: filepath.Join(agentHome, ".minimax", "v2", "sqlite", "runtime-state.sqlite"), Schema: "minimax"}
	}
	return &processSampler{
		last: map[int]sampleMark{}, observations: map[string]processObservation{},
		memoryGrowth: map[string]*engine.MemoryGrowthWindow{},
		profiles:     profiles, cliNames: cliNames, apps: installed.New(cliNames),
		tokenRoots: roots, usageDB: usageDB, tokenUsage: map[string]*engine.TokenUsage{},
		codexHome: codexHome, claudeHome: claudeHome, agentHome: agentHome, lastWrite: map[string]int64{},
		taskActivity: taskActivity{spans: map[string]workSpan{}, durations: duration.NewTracker()},
	}
}

func (s *processSampler) bindEventQueue(queue *events.Queue) {
	s.taskActivity.emit = func(event events.Event) {
		// The sampler mutex keeps the source bound to the probe that emitted this event.
		if profile, ok := agents.Find(event.AgentID); ok {
			var source *string
			if event.AgentID == "codex" && s.codexPath != "" {
				source = &s.codexPath
			}
			event.Target = agents.Resolve(profile, source)
		}
		if added, err := queue.Enqueue(event); err == nil && added && s.notifyOutbound != nil {
			s.notifyOutbound(event)
		}
	}
}

func latestSessionFile(roots []string) (string, int64) {
	bestPath := ""
	var bestMod int64
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
				return nil
			}
			info, statErr := entry.Info()
			if statErr != nil {
				return nil
			}
			if mod := info.ModTime().UnixMilli(); mod > bestMod {
				bestMod = mod
				bestPath = path
			}
			return nil
		})
	}
	return bestPath, bestMod
}

func latestClaudeSession(claudeHome string) (string, int64) {
	if claudeHome == "" {
		return "", 0
	}
	return latestSessionFile([]string{filepath.Join(claudeHome, "projects"), filepath.Join(claudeHome, "sessions")})
}

func latestClineMessages(agentHome string) (string, int64) {
	if agentHome == "" {
		return "", 0
	}
	roots := []string{
		filepath.Join(agentHome, "Library", "Application Support", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks"),
		filepath.Join(agentHome, "Library", "Application Support", "Cursor", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks"),
	}
	return latestTaskMessages(roots)
}

// latestRooMessages locates the Roo Code variant of the same task store.
func latestRooMessages(agentHome string) (string, int64) {
	if agentHome == "" {
		return "", 0
	}
	roots := []string{
		filepath.Join(agentHome, "Library", "Application Support", "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "tasks"),
		filepath.Join(agentHome, "Library", "Application Support", "Cursor", "User", "globalStorage", "rooveterinaryinc.roo-cline", "tasks"),
	}
	return latestTaskMessages(roots)
}

func latestTaskMessages(roots []string) (string, int64) {
	bestPath := ""
	var bestMod int64
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || entry.Name() != "ui_messages.json" {
				return nil
			}
			info, statErr := entry.Info()
			if statErr != nil {
				return nil
			}
			if mod := info.ModTime().UnixMilli(); mod > bestMod {
				bestMod = mod
				bestPath = path
			}
			return nil
		})
	}
	return bestPath, bestMod
}

func sessionModFresh(mod int64, window float64, now time.Time) bool {
	return mod != 0 && float64(max(now.UnixMilli()-mod, 0))/1000 <= window
}

func readSmallFile(path string, maxBytes int64) ([]string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() > maxBytes {
		return nil, false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return []string{string(body)}, true
}

func readSessionTail(path string, maxBytes int64) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil
	}
	start := int64(0)
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}
	buffer := make([]byte, info.Size()-start)
	if _, err := file.ReadAt(buffer, start); err != nil && err.Error() != "EOF" {
		return nil
	}
	text := string(buffer)
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	lines = kept
	if len(lines) > 400 {
		lines = lines[len(lines)-400:]
	}
	return lines
}

func readProcessArgs(pid int) []string {
	buffer := make([]C.char, 8192)
	count := int(C.processArgs(C.int(pid), &buffer[0], C.int(len(buffer))))
	if count <= 0 {
		return nil
	}
	text := C.GoString(&buffer[0])
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func interpreterName(path string) string {
	base := strings.ToLower(filepath.Base(path))
	base = strings.TrimSuffix(base, ".exe")
	if strings.HasPrefix(base, "python") {
		rest := strings.TrimPrefix(base, "python")
		for _, character := range rest {
			if !(character >= '0' && character <= '9') && character != '.' {
				return ""
			}
		}
		return "python"
	}
	if base == "node" || base == "nodejs" || base == "bun" {
		return base
	}
	return ""
}

func readProcessSamples() ([]processSample, time.Time) {
	const capacity = 4096
	const nameLen = 64
	const pathLen = 1024
	pids := make([]C.int, capacity)
	cpu := make([]C.ulonglong, capacity)
	memory := make([]C.ulonglong, capacity)
	parents := make([]C.uint, capacity)
	starts := make([]C.ulonglong, capacity)
	zombies := make([]C.int, capacity)
	names := make([]C.char, capacity*nameLen)
	paths := make([]C.char, capacity*pathLen)
	written := int(C.sampleProcesses(&pids[0], &cpu[0], &memory[0], &parents[0], &starts[0], &zombies[0], &names[0], &paths[0], capacity, nameLen, pathLen))
	if written < 0 {
		return nil, time.Now()
	}
	samples := make([]processSample, 0, written)
	for index := 0; index < written; index++ {
		samples = append(samples, processSample{
			pid:  int(pids[index]),
			ppid: uint32(parents[index]), start: uint64(starts[index]), name: C.GoString((*C.char)(unsafe.Pointer(&names[index*nameLen]))),
			path:  C.GoString((*C.char)(unsafe.Pointer(&paths[index*pathLen]))),
			cpuNs: uint64(cpu[index]), memory: uint64(memory[index]), zombie: zombies[index] != 0,
		})
	}
	return samples, time.Now()
}

func (s *processSampler) snapshotState(current settings.Settings) engine.State {
	samples, now := readProcessSamples()
	return s.snapshotSamples(samples, now, current)
}

func (s *processSampler) snapshotSamples(samples []processSample, now time.Time, current settings.Settings) engine.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastTime.IsZero() {
		s.lastTime = now
	}
	delta := now.Sub(s.lastTime).Seconds()
	n := float64(runtime.NumCPU())
	next := map[int]sampleMark{}
	nextValid := map[int]bool{}
	values := map[int]float64{}
	hits := make([]trees.Hit, 0, len(samples))
	for _, sample := range samples {
		var percent *float64
		if previous, ok := s.last[sample.pid]; ok {
			if value, valid := sampleCPU(previous, sample, delta, n); valid {
				values[sample.pid] = value
				nextValid[sample.pid] = true
				percent = &value
			}
		}
		hits = append(hits, trees.Hit{PID: uint32(sample.pid), PPID: sample.ppid, Name: sample.name, Path: sample.path, CPU: percent, Memory: sample.memory, Zombie: sample.zombie})
	}
	s.table = hits
	s.apps.RefreshIfNeeded(s.cliNames, time.Minute)
	if s.catalogAt.IsZero() || now.Sub(s.catalogAt) >= time.Minute {
		if path, mod := latestClineMessages(s.agentHome); path != s.clinePath || mod != s.clineMod {
			s.clinePath, s.clineMod = path, mod
			s.clineProbe = sessionprobe.Probe{}
			if path != "" {
				if lines, ok := readSmallFile(path, 4*1024*1024); ok {
					s.clineProbe = sessionprobe.ProbeCline(lines, path)
				}
			}
		}
		if path, mod := latestRooMessages(s.agentHome); path != s.rooPath || mod != s.rooMod {
			s.rooPath, s.rooMod = path, mod
			s.rooProbe = sessionprobe.Probe{}
			if path != "" {
				if lines, ok := readSmallFile(path, 4*1024*1024); ok {
					s.rooProbe = sessionprobe.ProbeCline(lines, path)
				}
			}
		}
		catalog := s.catalog.Read(sessioncatalog.Roots(s.codexHome, s.agentHome))
		for _, item := range catalog.Items {
			if item.ModifiedMS == nil {
				continue
			}
			if previous, ok := s.lastWrite[item.Source.AgentID]; !ok || *item.ModifiedMS > previous {
				s.lastWrite[item.Source.AgentID] = *item.ModifiedMS
			}
		}
		if path, mod := latestClaudeSession(s.claudeHome); path != s.claudePath || mod != s.claudeMod {
			s.claudePath, s.claudeMod = path, mod
			s.claudeProbe = sessionprobe.Probe{}
			if path != "" {
				s.claudeProbe = sessionprobe.ProbeClaude(readSessionTail(path, 256*1024), path)
			}
		}
		if s.codexHome != "" {
			if path, mod := latestSessionFile([]string{filepath.Join(s.codexHome, "sessions")}); path != s.codexPath || mod != s.codexMod {
				s.codexPath, s.codexMod = path, mod
				s.codexProbe = sessionprobe.Probe{}
				if path != "" {
					s.codexProbe = sessionprobe.ProbeCodex(readSessionTail(path, 256*1024), path)
				}
			}
		}
		if s.agentHome != "" {
			if path, mod := latestSessionFile([]string{filepath.Join(s.agentHome, ".zcode", "cli", "rollout")}); path != "" {
				stale := now.Sub(time.UnixMilli(s.zcodeAt)) >= time.Minute
				if path != s.zcodePath || mod != s.zcodeMod || (s.zcodeProbe.Signal != nil && stale) || s.zcodeAt == 0 {
					s.zcodePath = path
					s.zcodeMod = mod
					s.zcodeProbe = sessionprobe.ProbeZCode(readSessionTail(path, 256*1024), path, now.UnixMilli())
					s.zcodeAt = now.UnixMilli()
				}
			}
		}
		if s.agentHome != "" {
			paths := qoderPaths(s.agentHome)
			if !slices.Equal(paths, s.qoder.paths) {
				s.qoder = qoderTranscript{paths: paths}
			}
			if path, _ := latestDSHFile(s.agentHome); path != s.dsh.path {
				s.dsh = dshTranscript{path: path}
			}
			antiPaths := antigravityPaths(s.agentHome)
			if !slices.Equal(antiPaths, s.antigravity.paths) {
				s.antigravity = antigravityTranscript{paths: antiPaths}
			}
		}
		s.catalogAt = now
	}
	if len(s.tokenRoots) > 0 && (s.tokenAt.IsZero() || now.Sub(s.tokenAt) >= time.Minute) {
		for agent, roots := range s.tokenRoots {
			report, available := tokens.ReadSourceWindow(roots, s.usageDB[agent], now.UnixMilli(), tokens.WindowMS("day"))
			if available {
				s.tokenUsage[agent] = &engine.TokenUsage{Tokens24h: report.Tokens24h, TokensTotal: report.TokensTotal, Cost24h: report.Cost24h, CostTotal: report.CostTotal, CostEstimated: report.CostEstimated}
			} else {
				delete(s.tokenUsage, agent)
			}
		}
		s.tokenAt = now
	}
	byName := map[string][]processSample{}
	for _, sample := range samples {
		next[sample.pid] = sampleMark{start: sample.start, cpu: sample.cpuNs}
		lower := strings.ToLower(sample.name)
		byName[lower] = append(byName[lower], sample)
	}
	snapshots := make([]engine.Snapshot, 0, 8)
	seen := map[string]bool{}
	for _, profile := range s.profiles {
		if seen[profile.ID] {
			continue
		}
		matched := false
		var sample processSample
		for _, process := range profile.ProcessNames {
			for _, candidate := range byName[strings.ToLower(process)] {
				if cleaner.ProfileMatches(profile, candidate.name, candidate.path) {
					matched = true
					sample = candidate
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched && len(profile.CmdlineHints) > 0 {
			for _, candidate := range samples {
				if interpreterName(candidate.path) == "" {
					continue
				}
				if cleaner.ProfileMatchesArgv(profile, candidate.name, candidate.path, readProcessArgs(candidate.pid)) {
					matched = true
					sample = candidate
					break
				}
			}
		}
		if !matched {
			delete(s.observations, profile.ID)
			// Editor-hosted agents have no process of their own; their session store
			// is the only evidence, and only while it is fresh.
			probe, sessionMod := s.sessionOnlyProbe(profile.ID)
			if probe.Signal != nil && sessionModFresh(sessionMod, current.WorkingWindow, now) {
				snapshot := engine.MakeOffline(profile, nil)
				s.taskActivity.observe(&snapshot, processSample{}, probe, true, now, current.MinWorkingHold)
				seen[profile.ID] = true
				snapshot.WorkStats = s.taskActivity.stats(profile.ID, now)
				snapshots = append(snapshots, snapshot)
				continue
			}
		}
		if !matched {
			continue
		}
		seen[profile.ID] = true
		cpu, cpuValid := values[sample.pid]
		usage := s.tokenUsage[profile.ID]
		var hung *bool
		var observedCPU *float64
		if cpuValid {
			observedCPU = &cpu
			observation := s.observations[profile.ID]
			if observation.pid != sample.pid || observation.start != sample.start {
				observation = processObservation{pid: sample.pid, start: sample.start}
			}
			window := time.Duration(current.RunawayDurationThreshold * float64(time.Second))
			// The wall clock captures a pause across system sleep even if the
			// monotonic clock used by the CPU delta stopped during that pause.
			stamp := now.Round(0)
			observation.state.Observe(stamp, cpu, current.RunawayCPUThreshold, window)
			hung = observation.state.Verdict(stamp, window)
			s.observations[profile.ID] = observation
		} else {
			delete(s.observations, profile.ID)
		}
		window := s.memoryGrowth[profile.ID]
		if window == nil {
			window = &engine.MemoryGrowthWindow{}
			s.memoryGrowth[profile.ID] = window
		}
		growth := window.Observe(sample.pid, sample.memory, now)
		snapshot := engine.MakeSnapshot(profile, profile.Glyph, profile.Emoji, profile.CPUFloor, current.CPUThreshold, sample.pid, cpu, sample.memory, hung, usage)
		snapshot.Health = engine.EvaluateHealthWithGrowth(true, hung, observedCPU, snapshot.MemoryText, growth)
		snapshot.MemoryGrowth = &growth
		var probe sessionprobe.Probe
		var sessionMod int64
		switch profile.ID {
		case "zcode":
			probe, sessionMod = s.zcodeProbe, s.zcodeMod
			if dbProbe, dbMod := sampleStatusIndex(now, s.agentHome, profile.ID); dbMod != 0 {
				if dbMod > sessionMod {
					sessionMod = dbMod
				}
				if dbProbe.Signal != nil || dbProbe.Health != nil {
					probe = dbProbe
				}
			}
		case "codex":
			probe, sessionMod = s.codexProbe, s.codexMod
		case "claude":
			probe, sessionMod = s.claudeProbe, s.claudeMod
		case "qoder":
			probe, sessionMod = s.qoder.sample(now)
		case "dsh":
			probe, sessionMod = s.dsh.sample(now)
		case "antigravity":
			probe, sessionMod = s.antigravity.sample(now)
		case "dim":
			probe, sessionMod = sampleDim(now, s.agentHome)
		case "opencode", "mimocode":
			probe, sessionMod = sampleOpenCode(now, s.agentHome, profile.ID)
		case "minimaxcode":
			probe, sessionMod = sampleMiniMax(now, s.agentHome)
		case "workbuddy", "workbuddy-ai":
			probe, sessionMod = sampleStatusIndex(now, s.agentHome, profile.ID)
		}
		if qoderHealthActive(now, probe.Health) {
			snapshot.SessionProbeHealth = map[string]any{
				"failure": probe.Health.Failure, "path": probe.Health.Path, "observed_at": probe.Health.ObservedAt,
			}
		}
		lastWrite := s.lastWrite[profile.ID]
		switch profile.ID {
		case "zcode", "qoder", "dsh", "antigravity", "dim", "opencode", "mimocode", "minimaxcode", "workbuddy", "workbuddy-ai":
			lastWrite = sessionMod
		}
		if lastWrite != 0 {
			ago := float64(now.UnixMilli()-lastWrite) / 1000
			snapshot.LastActivityText = engine.TimeAgoText(&ago)
			if max(ago, 0) <= current.WorkingWindow {
				snapshot.Level = "working"
				snapshot.LevelLabel = "工作中"
			}
		}
		recentWrite := sessionModFresh(sessionMod, current.WorkingWindow, now)
		s.taskActivity.observe(&snapshot, sample, probe, recentWrite, now, current.MinWorkingHold)
		snapshot.WorkStats = s.taskActivity.stats(profile.ID, now)
		snapshots = append(snapshots, snapshot)
	}
	s.last = next
	s.lastCPUValid = nextValid
	s.lastTime = now
	for _, profile := range s.profiles {
		if !seen[profile.ID] {
			delete(s.observations, profile.ID)
			delete(s.taskActivity.spans, profile.ID)
			installedValue := s.apps.IsInstalled(profile.BundleIDs, profile.ProcessNames)
			offline := engine.MakeOffline(profile, installedValue)
			offline.TokenUsage = s.tokenUsage[profile.ID]
			offline.WorkStats = s.taskActivity.stats(profile.ID, now)
			snapshots = append(snapshots, offline)
		}
	}
	return engine.BuildState(snapshots, current.DockEdge, current.ShellMode, current.SidebarEdge, current.Appearance)
}

// taskChoice shares only the path selected by the sampler. File reads and
// task publication run after releasing the sampler lock.
func (s *processSampler) taskChoice(agent string, state engine.State, current settings.Settings, now time.Time) *tasks.ObservedChoice {
	if slices.Contains(current.DisabledAgents, agent) || !slices.ContainsFunc(state.Snapshots, func(snapshot engine.Snapshot) bool {
		return snapshot.ID == agent && snapshot.PID != nil
	}) {
		return nil
	}
	s.mu.Lock()
	codexPath, claudePath := s.codexPath, s.claudePath
	s.mu.Unlock()
	window := time.Duration(current.WorkingWindow * float64(time.Second))
	var choice tasks.ObservedChoice
	var ok bool
	switch agent {
	case "codex":
		choice, ok = sessioncatalog.ObserveCodexArtifact(s.codexHome, codexPath, now, window)
	case "claude":
		var bind sessioncatalog.ClaudeCaptureBinder
		if s.planCaptures != nil {
			if captures := s.planCaptures(); captures != nil {
				bind = captures.BindSelected
			}
		}
		choice, ok = sessioncatalog.ObserveClaudeArtifactWithCapture(s.claudeHome, claudePath, now, window, bind)
	}
	if !ok {
		return nil
	}
	return &choice
}

// sessionOnlyProbe returns the session evidence for agents that run inside an
// editor rather than as their own process.
func (s *processSampler) sessionOnlyProbe(agentID string) (sessionprobe.Probe, int64) {
	switch agentID {
	case "cline":
		return s.clineProbe, s.clineMod
	case "roo-code":
		return s.rooProbe, s.rooMod
	default:
		return sessionprobe.Probe{}, 0
	}
}

func (s *processSampler) locate(pid int) (trees.Hit, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, hit := range s.table {
		if int(hit.PID) == pid {
			return hit, true
		}
	}
	return trees.Hit{}, false
}
func (s *processSampler) tokenTimeline(rangeValue string) report.Timeline {
	return report.BuildTimelineSources(s.tokenRoots, s.usageDB, rangeValue, time.Now())
}

// tokenReport renders the usage detail of one agent, or of every enabled agent
// when the agent id is empty.
func (s *processSampler) tokenReport(agentID string, disabledAgents []string) tokens.AgentReport {
	now := time.Now()
	sources := s.usageSources(disabledAgents)
	if agentID != "" {
		for _, source := range sources {
			if source.ID == agentID {
				return tokens.BuildAgentReport(source, now)
			}
		}
		return tokens.AgentReport{}
	}
	reports := make([]tokens.AgentReport, 0, len(sources))
	for _, source := range sources {
		reports = append(reports, tokens.BuildAgentReport(source, now))
	}
	return tokens.MergeAgentReports(reports)
}

// usageSources lists the agents whose usage can be read, honouring the
// disabled-agent setting the same way the report page does.
func (s *processSampler) usageSources(disabledAgents []string) []tokens.AgentSource {
	disabled := map[string]bool{}
	for _, id := range disabledAgents {
		disabled[id] = true
	}
	sources := make([]tokens.AgentSource, 0, len(s.tokenRoots))
	for _, profile := range s.profiles {
		if disabled[profile.ID] {
			continue
		}
		roots := s.tokenRoots[profile.ID]
		database, hasDatabase := s.usageDB[profile.ID]
		if len(roots) == 0 && !hasDatabase {
			continue
		}
		source := tokens.AgentSource{ID: profile.ID, Name: profile.Name, Roots: roots}
		if hasDatabase {
			copy := database
			source.Database = &copy
		}
		sources = append(sources, source)
	}
	return sources
}

func (s *processSampler) tree(pid uint32) trees.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return trees.Build(pid, s.table)
}

var _ = fmt.Sprintf

// cpuValidity copies the set of pids that had a usable CPU reading last sample.
func (s *processSampler) cpuValidity() map[int]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int]bool, len(s.lastCPUValid))
	for pid, valid := range s.lastCPUValid {
		out[pid] = valid
	}
	return out
}
