// Command echorunner is a test helper: it reads one stdin line and prints it.
package main
import ("bufio"; "fmt"; "os")
func main() {
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() { os.Exit(2) }
	fmt.Println(scanner.Text())
}
