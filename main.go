package main

import (
	"fmt"
	"os"
)

const usage = "usage: harnessctl hook sandbox"

// ponytail: only "hook sandbox" for now; slice 2.5.1 adds the other commands and version.
func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == "hook" && args[1] == "sandbox" {
		os.Exit(hookSandbox(os.Stdin, os.Stdout))
	}
	fmt.Fprintln(os.Stderr, usage)
	os.Exit(2)
}
