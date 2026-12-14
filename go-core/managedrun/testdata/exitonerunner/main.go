// exitonerunner echoes stdin then exits 1.
package main

import (
	"bufio"
	"fmt"
	"os"
)

func main() {
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() { os.Exit(2) }
	fmt.Println(scanner.Text())
	os.Exit(1)
}
