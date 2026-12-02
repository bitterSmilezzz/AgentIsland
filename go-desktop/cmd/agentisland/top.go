package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"text/tabwriter"
	"time"

	"agentisland.local/desktop/internal/engine"
)

// topRow is one line of the board. Every field is already text except CPU,
// which keeps a pointer so "not measured" stays distinguishable from 0%.
type topRow struct {
	Name   string
	State  string
	CPU    *float64
	Memory string
	Health string
	Tokens string
}

// topBoard supplies frames. It exists so the renderer and the sampling can be
// tested apart: the renderer is where the honesty rules live.
type topBoard interface {
	Frame() ([]topRow, time.Time)
	Close()
}

// topWarmup is how long the board waits before the first frame. CPU is a
// difference between two samples, so the very first sample has no baseline and
// every process would read as "unknown"; sampling twice is what makes the
// column mean something.
const topWarmup = 300 * time.Millisecond

// runTop prints a live board of what the local coding agents are doing.
//
// Read-only by design: it samples the same state the workbench shows, so the
// terminal and the window cannot disagree, and it writes nothing anywhere.
func runTop(args []string) int {
	flags := flag.NewFlagSet("top", flag.ContinueOnError)
	once := flags.Bool("once", false, "print one frame and exit")
	interval := flags.Duration("interval", 2*time.Second, "time between frames")
	codexHome := flags.String("codex-home", "", "explicit Codex home directory")
	agentHome := flags.String("agent-home", "", "explicit user home for skill roots")
	settingsDir := flags.String("settings-dir", "", "explicit directory for settings.json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland top [--once] [--interval 2s] [--settings-dir <dir>]")
		return 2
	}
	if *interval <= 0 {
		fmt.Fprintln(os.Stderr, "agentisland top: --interval must be positive")
		return 2
	}
	board := newTopBoard(*codexHome, *agentHome, *settingsDir)
	if board == nil {
		fmt.Fprintln(os.Stderr, "agentisland top: 本构建没有进程采集器")
		return 2
	}
	defer board.Close()

	// First sample is a baseline only; discarding its frame is what keeps the
	// CPU column from claiming 0% for every process on the first paint.
	board.Frame()
	time.Sleep(topWarmup)

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(interrupt)

	terminal := stdoutIsTerminal()
	for {
		rows, now := board.Frame()
		if terminal && !*once {
			fmt.Print("\x1b[H\x1b[2J")
		}
		fmt.Print(renderTopFrame(rows, now))
		if *once {
			return 0
		}
		if !terminal {
			// Repeating frames into a pipe would fill a log with the same table.
			fmt.Fprintln(os.Stderr, "agentisland top: 非终端输出，只打印一帧；要持续观测请在终端里运行")
			return 0
		}
		select {
		case <-interrupt:
			return 0
		case <-time.After(*interval):
		}
	}
}

func stdoutIsTerminal() bool {
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// renderTopFrame draws one frame.
//
// A process whose CPU was not measured this round prints an em dash, never
// 0.0%: "we did not measure it" and "it is idle" are different facts, and the
// board is read by someone deciding whether an agent is stuck.
func renderTopFrame(rows []topRow, now time.Time) string {
	var buffer bytes.Buffer
	fmt.Fprintf(&buffer, "AgentIsland 看板  %s\n", now.Format("2006-01-02 15:04:05"))
	if len(rows) == 0 {
		buffer.WriteString("没有正在运行的智能体。\n")
		buffer.WriteString("（空表表示本轮没有采到任何智能体进程，不代表它们都健康。）\n")
		return buffer.String()
	}
	writer := tabwriter.NewWriter(&buffer, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "名称\t状态\tCPU\t内存\t健康\t24h token")
	for _, row := range rows {
		cpu := "—"
		if row.CPU != nil {
			cpu = fmt.Sprintf("%.1f%%", *row.CPU)
		}
		health := row.Health
		if health == "" {
			health = "—"
		}
		memory := row.Memory
		if memory == "" {
			memory = "—"
		}
		tokens := row.Tokens
		if tokens == "" {
			tokens = "—"
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n", row.Name, row.State, cpu, memory, health, tokens)
	}
	writer.Flush()
	return buffer.String()
}

// topRows turns one engine snapshot into board rows.
//
// cpuValid is the sampler's answer to "did this pid have a usable CPU reading
// this round" -- the snapshot's float cannot tell an unmeasured 0 from a real
// one, so the caller has to say.
func topRows(state engine.State, cpuValid map[int]bool) []topRow {
	rows := make([]topRow, 0, len(state.Snapshots))
	for _, snapshot := range state.Snapshots {
		row := topRow{
			Name:   snapshot.Name,
			State:  snapshot.LevelLabel,
			Memory: snapshot.MemoryText,
		}
		// A process that is not running has nothing to score: the engine reports
		// 100/健康 for it because "not running" is the healthy state of a tool that
		// sleeps between sessions. On a one-line board that reads as "this agent is
		// fine", which nobody measured, so the column stays empty (= 未观测).
		if snapshot.ProcessRunning {
			row.Health = snapshot.Health.GradeLabel
		}
		if snapshot.ProcessRunning && snapshot.PID != nil && cpuValid[*snapshot.PID] {
			value := snapshot.CPUPercent
			row.CPU = &value
		}
		if snapshot.TokenUsage != nil {
			row.Tokens = formatTokens(snapshot.TokenUsage.Tokens24h)
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

func formatTokens(value int64) string {
	switch {
	case value >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(value)/1_000_000)
	case value >= 1_000:
		return fmt.Sprintf("%.1fK", float64(value)/1_000)
	default:
		return fmt.Sprintf("%d", value)
	}
}
