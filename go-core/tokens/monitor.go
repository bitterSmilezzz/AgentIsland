package tokens

import (
	"bufio"
	"os"
)

type ModelUsage struct {
	Model         string  `json:"model"`
	Tokens        int64   `json:"tokens"`
	Cost          float64 `json:"cost"`
	CostEstimated bool    `json:"cost_estimated"`
}

type Report struct {
	Tokens24h     int64
	TokensTotal   int64
	Cost24h       float64
	CostTotal     float64
	CostEstimated bool
	Models        map[string]ModelUsage
	Models24h     map[string]ModelUsage
	Hourly        map[int64]int64
}

// ReadSourceWindow reads a tool's usage and reports whether any source could
// be measured. ZCode's rollout is used only if its ledger cannot be read.
func ReadSourceWindow(roots []string, database Database, nowMS, windowMS int64) (Report, bool) {
	if database.Path == "" {
		return readRootsWindow(roots, nowMS, windowMS)
	}
	ledger, readable := ReadDatabaseWindow(database.Path, database.Schema, nowMS, windowMS)
	if readable && database.replacesRollout() {
		return ledger, true
	}
	rootReport, rootsReadable := readRootsWindow(roots, nowMS, windowMS)
	return MergeReports(rootReport, ledger), rootsReadable || readable
}

// ScanRoots sums every JSONL usage line under the roots for the 24h window.
func ScanRoots(roots []string, nowMS int64) Report {
	return ScanRootsWindow(roots, nowMS, 24*3600*1000)
}

// ScanRootsWindow sums lines newer than nowMS-windowMS. Identity rules follow
// the Rust ledger: revisable lines collapse to their most complete revision per
// file, ordinary ids dedupe per file, and cross-file ids dedupe for the whole scan.
func ScanRootsWindow(roots []string, nowMS, windowMS int64) Report {
	report, _ := readRootsWindow(roots, nowMS, windowMS)
	return report
}

func readRootsWindow(roots []string, nowMS, windowMS int64) (Report, bool) {
	report := Report{Models: map[string]ModelUsage{}, Models24h: map[string]ModelUsage{}, Hourly: map[int64]int64{}}
	cutoff := nowMS - windowMS
	seenCrossFile := map[string]bool{}
	add := func(parsed UsageLine) {
		report.TokensTotal += parsed.Tokens
		report.CostTotal += parsed.Cost
		if parsed.TSMS >= cutoff {
			report.Tokens24h += parsed.Tokens
			report.Cost24h += parsed.Cost
			report.Hourly[parsed.TSMS-parsed.TSMS%3_600_000] += parsed.Tokens
			fresh := report.Models24h[parsed.Model]
			fresh.Model = parsed.Model
			fresh.Tokens += parsed.Tokens
			fresh.Cost += parsed.Cost
			report.Models24h[parsed.Model] = fresh
		}
		if parsed.Cost > 0 {
			report.CostEstimated = true
		}
		model := report.Models[parsed.Model]
		model.Model = parsed.Model
		model.Tokens += parsed.Tokens
		model.Cost += parsed.Cost
		report.Models[parsed.Model] = model
	}
	readable := scanUsageFiles(roots, func(path string) bool {
		return processUsageFile(path, add, seenCrossFile)
	})
	if !readable && len(report.Models) > 0 {
		// A scan that stops early cannot publish a total for this source.
		return Report{Models: map[string]ModelUsage{}, Models24h: map[string]ModelUsage{}, Hourly: map[int64]int64{}}, false
	}
	return report, readable
}

func processUsageFile(path string, add func(UsageLine), seenCrossFile map[string]bool) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	type entry struct {
		line  UsageLine
		order int
	}
	var entries []entry
	positions := map[string]int{}
	seenLocal := map[string]bool{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		parsed, ok := ParseUsageLine(scanner.Text(), 0)
		if !ok {
			continue
		}
		if parsed.Revisable && parsed.ID != nil && *parsed.ID != "" {
			if index, ok := positions[*parsed.ID]; ok {
				if parsed.Tokens > entries[index].line.Tokens {
					entries[index].line = parsed
				}
				continue
			}
		}
		if parsed.ID != nil && *parsed.ID != "" {
			if parsed.CrossFile {
				if seenCrossFile[*parsed.ID] {
					continue
				}
				seenCrossFile[*parsed.ID] = true
			} else {
				if seenLocal[*parsed.ID] {
					continue
				}
				seenLocal[*parsed.ID] = true
			}
		}
		if parsed.Revisable && parsed.ID != nil {
			positions[*parsed.ID] = len(entries)
		}
		entries = append(entries, entry{line: parsed, order: len(entries)})
	}
	for _, item := range entries {
		add(item.line)
	}
	return scanner.Err() == nil
}
