//go:build darwin

package main

import (
	"os"
	"time"

	"agentisland.local/core/settings"
)

// darwinTopBoard samples the same engine state the workbench window renders.
type darwinTopBoard struct {
	sampler *processSampler
	store   settings.Store
}

func newTopBoard(codexHome, agentHome, settingsDir string) topBoard {
	home, _ := os.UserHomeDir()
	codex, agent := resolveHomes(codexHome, agentHome, home)
	return &darwinTopBoard{sampler: newProcessSampler(codex, agent), store: settings.NewStore(settingsDir)}
}

// Frame samples once. Settings are read read-only: a board must not repair or
// rewrite the operator's configuration just because it looked at it.
func (b *darwinTopBoard) Frame() ([]topRow, time.Time) {
	current, err := b.store.ReadOnly()
	if err != nil {
		current = settings.Default()
	}
	state := b.sampler.snapshotState(current)
	return topRows(state, b.sampler.cpuValidity()), time.Now()
}

func (b *darwinTopBoard) Close() {}
