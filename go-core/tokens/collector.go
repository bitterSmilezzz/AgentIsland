package tokens

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// Collector scans JSONL usage roots and SQLite ledgers into one series. The
// identity rules follow the Rust ledger: revisable lines collapse to their most
// complete revision per file, ordinary ids dedupe per file, and cross-file ids
// dedupe for the whole scan.
type Collector struct {
	nowMS     int64
	windowMS  int64
	cutoff24  int64
	cutoffWin int64
	series    *Series
	seenCross map[string]bool
}

// NewCollector returns a collector for the given clock and report window.
func NewCollector(nowMS int64, windowMS int64) *Collector {
	return &Collector{
		nowMS:     nowMS,
		windowMS:  windowMS,
		cutoff24:  Cutoff(nowMS, 24*3_600_000),
		cutoffWin: Cutoff(nowMS, windowMS),
		series:    NewSeries(),
		seenCross: map[string]bool{},
	}
}

// Series returns the accumulated series.
func (c *Collector) Series() *Series {
	return c.series
}

// AddRoots scans every JSONL file under the roots. It reports whether a source
// was found and its walk completed without read errors. Missing alternative
// roots do not invalidate a successful walk.
//
// Roots may repeat or nest — a caller that lists both ~/.claude and
// ~/.claude/projects walks the same file twice. Deduping the roots alone would
// not help (nested roots are different strings), so each file is claimed once by
// its resolved path: a second visit contributes nothing. Without this the
// local-id usage lines (Claude writes those) are counted twice, because the
// per-file dedupe table is rebuilt for every addFile call, while the cross-file
// table only catches ids that are marked crossFile.
func (c *Collector) AddRoots(roots []string) bool {
	return scanUsageFiles(roots, c.addFile)
}

// scanUsageFiles shares file identity and readability rules across the two
// usage scanners. A failed read can still leave usable rows in the caller.
func scanUsageFiles(roots []string, scan func(string) bool) bool {
	claimed := newFileClaim()
	found, failed := false, false
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				if path != root || !os.IsNotExist(err) {
					failed = true
				}
				return nil
			}
			if entry.IsDir() {
				found = true
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
				return nil
			}
			if !claimed.take(path) {
				return nil
			}
			found = true
			if !scan(path) {
				failed = true
			}
			return nil
		})
	}
	return found && !failed
}

// AddDatabase reads a recorded SQLite ledger.
func (c *Collector) AddDatabase(path, schema string) {
	c.addDatabaseRows(ScanDatabaseRows(path, schema))
}

func (c *Collector) addDatabaseRows(rows []UsageLine) {
	for _, row := range rows {
		c.series.Add(row, c.cutoff24, c.cutoffWin)
	}
}

func (c *Collector) addFile(path string) bool {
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
	cursor := &ContextCursor{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		text := scanner.Text()
		cursor.Observe(text)
		parsed, ok := ParseUsageLine(text, c.nowMS)
		if !ok {
			continue
		}
		if fact := cursor.FactFor(text); fact != nil {
			parsed.Context = fact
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
				if c.seenCross[*parsed.ID] {
					continue
				}
				c.seenCross[*parsed.ID] = true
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
		c.series.Add(item.line, c.cutoff24, c.cutoffWin)
	}
	return scanner.Err() == nil
}

// fileClaim answers "has this file already contributed to this scan?".
//
// Roots may repeat, nest, or reach one file through a different name. The key
// is the resolved path so those forms agree.
type fileClaim map[string]bool

func newFileClaim() fileClaim { return fileClaim{} }

// take records the file and reports whether the caller should process it.
func (c fileClaim) take(path string) bool {
	key := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		key = resolved
	}
	if c[key] {
		return false
	}
	c[key] = true
	return true
}
