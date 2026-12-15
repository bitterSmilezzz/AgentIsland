// Command termonerunner prints "ready" once its signal handler is installed,
// then waits for SIGTERM and exits 0. The ready line matters: a stop sent before
// the handler exists is the default SIGTERM action, which would look like a
// graceful exit that never happened.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM)
	fmt.Println("ready")
	<-ch
	os.Exit(0)
}
