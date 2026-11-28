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

// AddRoots scans every JSONL file under the roots.
func (c *Collector) AddRoots(roots []string) {
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
				return nil
			}
			c.addFile(path)
			return nil
		})
	}
}

// AddDatabase reads a recorded SQLite ledger.
func (c *Collector) AddDatabase(path, schema string) {
	for _, row := range ScanDatabaseRows(path, schema) {
		c.series.Add(row, c.cutoff24, c.cutoffWin)
	}
}

func (c *Collector) addFile(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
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
}
