package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

var usage = strings.Join([]string{
	"usage: harnessctl <command>",
	"  " + strings.TrimPrefix(usageEdit, "usage: "),
	"  " + strings.TrimPrefix(usageAllow, "usage: "),
	"  " + strings.TrimPrefix(usageRevoke, "usage: "),
	"  " + strings.TrimPrefix(usageList, "usage: "),
	"  " + strings.TrimPrefix(usageImport, "usage: "),
	"  harnessctl hook sandbox",
	"  " + strings.TrimPrefix(usageHookInstall, "usage: "),
	"  " + strings.TrimPrefix(usageReport, "usage: "),
	"  harnessctl version",
}, "\n")

// version is set at build time by -ldflags "-X main.version=...".
var version = "dev"

// run dispatches the command line args (without the program name) and returns the exit code.
func run(args []string, in io.Reader, out io.Writer) int {
	if len(args) > 0 {
		rest := args[1:]
		switch args[0] {
		case "version":
			if len(rest) == 0 {
				fmt.Fprintln(out, version)
				return 0
			}
		case "edit":
			return cmdEdit(rest)
		case "allow":
			return cmdAllow(rest)
		case "revoke":
			return cmdRevoke(rest)
		case "list":
			return cmdList(out, rest)
		case "import":
			return cmdImport(rest)
		case "report":
			return cmdReport(out, rest)
		case "hook":
			if len(rest) == 1 && rest[0] == "sandbox" {
				return hookSandbox(in, out)
			}
			if len(rest) > 0 && rest[0] == "install" {
				return cmdHookInstall(rest[1:])
			}
		}
	}
	fmt.Fprintln(os.Stderr, usage)
	return codeUsage
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout))
}
