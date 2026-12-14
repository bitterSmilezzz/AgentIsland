// Command sleeprunner reads stdin and never writes (for handshake timeout tests).
package main

import (
	"io"
	"os"
)

func main() {
	_, _ = io.Copy(io.Discard, os.Stdin)
}
