// Command ignorerunner prints "ready" once its handler is installed, then
// ignores SIGTERM and keeps running. It exists for the escalation test: a runner
// that does not honour the graceful request must be killed when the grace window
// closes. The ready line keeps the test from racing the handler's installation.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM)
	fmt.Println("ready")
	for {
		select {
		case <-ch:
			// Deliberately ignore: only SIGKILL ends this process.
		case <-time.After(time.Hour):
		}
	}
}
