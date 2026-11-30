package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"agentisland.local/core/memory"
)

// runMemory is the TASK-10 CLI entry: agentisland-core memory
// <remember|recall|forget|topics> --dir <memory dir>.
//
// Every read names the topics it may see. A missing topic list recalls nothing
// rather than everything: a task that forgot to declare its topics must not be
// handed notes filed by another line of work.
func runMemory(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core memory <remember|recall|forget|topics> --dir <dir>")
		return 2
	}
	command := args[0]
	switch command {
	case "remember":
		return memoryRemember(args[1:])
	case "recall":
		return memoryRecall(args[1:])
	case "forget":
		return memoryForget(args[1:])
	case "topics":
		return memoryTopics(args[1:])
	}
	fmt.Fprintln(os.Stderr, "unknown memory subcommand:", command)
	return 2
}

// memoryRemember writes one note. The text is read from stdin rather than a
// flag so it never lands in a process listing.
func memoryRemember(args []string) int {
	flags := flag.NewFlagSet("memory remember", flag.ContinueOnError)
	dir := flags.String("dir", "", "memory directory")
	topic := flags.String("topic", "", "topic this note belongs to")
	nowMS := flags.Int64("now", 0, "reference time in Unix milliseconds; 0 means the wall clock")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dir == "" || *topic == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core memory remember --dir <dir> --topic <topic>  (text on stdin)")
		return 2
	}
	text, err := readLimited(os.Stdin, memory.MaxEntryBytes)
	if err != nil {
		// The note itself is the problem, not the store: that is the caller's
		// mistake, the same class as a missing flag.
		fmt.Fprintln(os.Stderr, "memory:", err)
		return 2
	}
	at := *nowMS
	if at == 0 {
		at = nowMillis()
	}
	store := memory.New(*dir)
	document, entry, err := store.Remember(*topic, text, at)
	if err != nil {
		fmt.Fprintln(os.Stderr, "memory:", err)
		return 2
	}
	return encodeMemory(struct {
		SchemaVersion int          `json:"schema_version"`
		Entry         memory.Entry `json:"entry"`
		TopicCount    int          `json:"topic_count"`
	}{SchemaVersion: 1, Entry: entry, TopicCount: len(memory.Topics(document))})
}

// memoryRecall returns the notes the named topics allow, newest first.
func memoryRecall(args []string) int {
	flags := flag.NewFlagSet("memory recall", flag.ContinueOnError)
	dir := flags.String("dir", "", "memory directory")
	topics := flags.String("topics", "", "comma separated topics this caller may read")
	limit := flags.Int("limit", 0, "maximum notes to return; 0 means no limit")
	budget := flags.Int("budget", 0, "estimated token budget for the selected text; 0 means no limit")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dir == "" || flags.NArg() != 0 || *limit < 0 || *budget < 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core memory recall --dir <dir> --topics a,b [--limit n] [--budget tokens]")
		return 2
	}
	declared := splitTopics(*topics)
	document, err := memory.New(*dir).Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memory: read:", err)
		return 1
	}
	selection := memory.Fit(memory.Recall(document, declared, *limit), memory.Budget{Tokens: *budget})
	return encodeMemory(struct {
		SchemaVersion int            `json:"schema_version"`
		Topics        []string       `json:"topics"`
		Entries       []memory.Entry `json:"entries"`
		Selected      int            `json:"selected"`
		Dropped       int            `json:"dropped"`
		Estimated     int            `json:"estimated_tokens"`
		OverBudget    bool           `json:"over_budget"`
	}{SchemaVersion: 1, Topics: declared, Entries: selection.Entries,
		Selected: len(selection.Entries), Dropped: selection.Dropped,
		Estimated: selection.Estimated, OverBudget: selection.OverBudget})
}

// memoryForget removes one note by id and reports whether anything went.
func memoryForget(args []string) int {
	flags := flag.NewFlagSet("memory forget", flag.ContinueOnError)
	dir := flags.String("dir", "", "memory directory")
	id := flags.String("id", "", "entry id to remove")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dir == "" || *id == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core memory forget --dir <dir> --id <entry id>")
		return 2
	}
	store := memory.New(*dir)
	document, err := store.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memory: read:", err)
		return 1
	}
	document, err = memory.Forget(document, *id)
	if err != nil {
		fmt.Fprintln(os.Stderr, "memory:", err)
		return 1
	}
	if err := store.Save(document); err != nil {
		fmt.Fprintln(os.Stderr, "memory: write:", err)
		return 1
	}
	return encodeMemory(struct {
		SchemaVersion int    `json:"schema_version"`
		Forgotten     string `json:"forgotten"`
	}{SchemaVersion: 1, Forgotten: *id})
}

// memoryTopics lists the topics with their note counts and no note text.
func memoryTopics(args []string) int {
	flags := flag.NewFlagSet("memory topics", flag.ContinueOnError)
	dir := flags.String("dir", "", "memory directory")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core memory topics --dir <dir>")
		return 2
	}
	document, err := memory.New(*dir).Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memory: read:", err)
		return 1
	}
	counts := memory.Summary(document)
	return encodeMemory(struct {
		SchemaVersion int            `json:"schema_version"`
		Topics        []string       `json:"topics"`
		Counts        map[string]int `json:"counts"`
	}{SchemaVersion: 1, Topics: memory.Topics(document), Counts: counts})
}

// readLimited reads at most limit bytes from r, so an oversized note is refused
// before it is held in memory.
func readLimited(r io.Reader, limit int) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit {
		return "", memory.ErrTooLong
	}
	return strings.TrimSpace(string(data)), nil
}

// nowMillis is the injectable clock the other commands use: tests pass --now
// and production reads the wall clock.
func nowMillis() int64 { return time.Now().UnixMilli() }

func splitTopics(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func encodeMemory(value any) int {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		fmt.Fprintln(os.Stderr, "memory:", err)
		return 1
	}
	return 0
}
