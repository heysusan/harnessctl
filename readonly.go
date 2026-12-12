package main

// Read-only agents: the sub-agent types whose tool list leaves out Write and Edit but keeps Bash. hook sandbox refuses
// their Bash commands that write a file or change the git repository; their reading commands (grep, ls, git log) pass.
//
// ponytail: the command text is read by shell.go; a script (python3 -c, a heredoc, go generate) still writes unseen.
// Only a read-only mount of the project closes that.

import (
	"slices"
	"strings"
)

// readOnlyAgents are the agent_type values Claude Code sends for its built-in reading sub-agents.
var readOnlyAgents = set("Explore", "Plan", "claude-code-guide")

// gitWriters are the git subcommands that change the working tree, the index, the history or a remote.
var gitWriters = set("add", "am", "apply", "checkout", "cherry-pick", "clean", "clone", "commit", "init", "merge",
	"mv", "pull", "push", "rebase", "reset", "restore", "revert", "rm", "stash", "switch", "worktree")

// gitOptionsWithValue take the next word as their value.
var gitOptionsWithValue = set("-C", "-c", "--git-dir", "--work-tree", "--namespace")

// writes tells whether a command segment writes a file that target accepts: through an output redirection, a program
// that writes its arguments, the last argument of cp or rsync, or an in-place edit.
func writes(words []string, prog string, rest []string, target func(string) bool) bool {
	for i, w := range words {
		// Any output redirection: >, >>, >|, &>, &>>.
		if strings.Contains(w, ">") && strings.Trim(w, punctuation) == "" && i+1 < len(words) && target(words[i+1]) {
			return true
		}
	}
	arguments := func() bool {
		return slices.ContainsFunc(rest, func(a string) bool { return !strings.HasPrefix(a, "-") && target(a) })
	}
	switch {
	case writers[prog]:
		return arguments()
	case copiers[prog]:
		return len(rest) > 0 && target(rest[len(rest)-1])
	case inPlaceEditors[prog] && slices.ContainsFunc(rest, func(a string) bool { return a == "--in-place" || patternInPlace.MatchString(a) }):
		return arguments()
	}
	return false
}

// anyFile accepts every write target but the null device, the standard streams and a file descriptor (2>&1).
func anyFile(path string) bool {
	switch path {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty":
		return false
	}
	return !patternDigits.MatchString(strings.TrimPrefix(path, "&"))
}

// gitReaders are the reading actions of a git subcommand that otherwise writes: git worktree list, git stash show.
var gitReaders = map[string]map[string]bool{"worktree": set("list"), "stash": set("list", "show")}

// gitSubcommand returns the subcommand of a git call, past its global options, and the words after it.
func gitSubcommand(rest []string) (string, []string) {
	for i := 0; i < len(rest); i++ {
		switch a := rest[i]; {
		case gitOptionsWithValue[a]:
			i++
		case !strings.HasPrefix(a, "-"):
			return a, rest[i+1:]
		}
	}
	return "", nil
}

// gitWrites tells whether a git call changes the repository.
func gitWrites(rest []string) (string, bool) {
	sub, after := gitSubcommand(rest)
	if !gitWriters[sub] {
		return sub, false
	}
	return sub, len(after) == 0 || !gitReaders[sub][after[0]]
}

// walkCommand calls check on each command segment of a Bash command, including the text run by $(...), `...`,
// "bash -c" and eval, and returns the first reason check gives, or "".
func walkCommand(command string, depth int, check func(seg []string, prog string, rest []string) string) string {
	if depth > 3 {
		return ""
	}
	for _, line := range linesWithoutHeredoc(command) {
		// $(...) and `...` run even inside double quotes.
		for _, m := range patternSubshell.FindAllStringSubmatch(line, -1) {
			if r := walkCommand(m[1]+m[2], depth+1, check); r != "" {
				return r
			}
		}
		for _, seg := range segments(line) {
			prog, rest := program(seg)
			if r := check(seg, prog, rest); r != "" {
				return r
			}
			if c := slices.Index(rest, "-c"); shells[prog] && c >= 0 && c+1 < len(rest) {
				if r := walkCommand(rest[c+1], depth+1, check); r != "" {
					return r
				}
			}
			if prog == "eval" && len(rest) > 0 {
				if r := walkCommand(strings.Join(rest, " "), depth+1, check); r != "" {
					return r
				}
			}
		}
	}
	return ""
}

// readOnlyViolation returns the reason to refuse a Bash command to a read-only agent, or "".
func readOnlyViolation(command string, depth int) string {
	return walkCommand(command, depth, func(seg []string, prog string, rest []string) string {
		if writes(seg, prog, rest, anyFile) {
			if prog == "" {
				prog = "shell"
			}
			return "the command " + prog + " writes a file"
		}
		if sub, w := gitWrites(rest); prog == "git" && w {
			return "git " + sub + " changes the repository"
		}
		return ""
	})
}
