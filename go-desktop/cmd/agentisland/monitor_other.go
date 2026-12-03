//go:build !darwin

package main

import "agentisland.local/desktop/internal/uiassets"

// Keep the API callbacks unset until a platform sampler is available.
// The bridge reports those operations as unavailable.
func bindLiveMonitor(_ *uiassets.API, _ string) {}
