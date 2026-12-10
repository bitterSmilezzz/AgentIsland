package main

import (
	"log"
	"sync"
	"time"

	"agentisland.local/desktop/internal/uiassets"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const shutdownFlushTimeout = 2 * time.Second

func desktopApplicationOptions(api *uiassets.API) application.Options {
	return application.Options{
		Name:        "AgentIsland",
		Description: "Agent 会话灵动岛监控器",
		Assets:      application.AssetOptions{Handler: uiassets.Handler(api)},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		OnShutdown: sync.OnceFunc(func() {
			// main installs the queue after constructing the application. Read
			// it at shutdown, which Wails waits for on the main thread.
			if queue := api.TaskEvents; queue != nil && !queue.ClosePersistence(shutdownFlushTimeout) {
				log.Print("notification ledger did not finish saving before shutdown")
			}
		}),
	}
}
