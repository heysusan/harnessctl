package main

// harnessctl hook sandbox: the account guard, a Claude Code PreToolUse hook.
//
// The guard reads the tool call in JSON on standard input. It writes nothing when the call passes, and the PreToolUse
// "deny" decision when it refuses it. The exit code is 0 in both cases. The registered command is
// "harnessctl hook sandbox || exit 2": a missing or broken guard refuses the call instead of letting it through.
// Rule: ~/.claude/rules/sandbox-confinement.md.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// toolCall is what Claude Code passes to a PreToolUse hook.
type toolCall struct {
	Tool  string         `json:"tool_name"`
	Input map[string]any `json:"tool_input"`
	Cwd   string         `json:"cwd"`
	// AgentType is the sub-agent that makes the call; empty in the main session.
	AgentType string `json:"agent_type"`
}

// hookSandbox reads a tool call in JSON on in and writes the PreToolUse "deny" decision on out when the call leaves the
// project; it returns the exit code.
func hookSandbox(in io.Reader, out io.Writer) int {
	var a toolCall
	if err := json.NewDecoder(in).Decode(&a); err != nil {
		return 0 // unreadable input: the guard decides nothing
	}
	if a.Cwd == "" {
		a.Cwd, _ = os.Getwd()
	}
	reason := guardSandbox(a)
	if reason == "" {
		return 0
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.Encode(map[string]any{"hookSpecificOutput": map[string]string{ //nolint:errcheck // the hook's standard output
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}})
	return 0
}

func text(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// registryPath is the exception registry: HARNESSCTL_REGISTRY, else $XDG_CONFIG_HOME/harnessctl/exceptions.jsonl, else
// ~/.config/harnessctl/exceptions.jsonl.
func registryPath() string {
	if v := os.Getenv("HARNESSCTL_REGISTRY"); v != "" {
		return v
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".config")
	}
	return filepath.Join(cfg, "harnessctl", "exceptions.jsonl")
}

// guardedAreas are the user's data areas besides the home folder: a path in one of them is outside the project. System
// paths (/usr, /etc, /dev, /tmp...) are not guarded.
var guardedAreas = []string{"/mnt", "/media", "/srv", "/opt", "/data", "/root"}

const pathChar = "[^\\s'\"`;|&<>()]"

var (
	// Absolute paths or paths relative to the home folder. The first group is a lookbehind: a path glued to a word, to
	// ":" or to "/" is a URL or an option value such as x/y.
	patternPath = regexp.MustCompile(`(^|[^\w:/.@-])(~` + pathChar + `*|\$HOME` + pathChar + `*|\$\{HOME\}` + pathChar + `*|/` + pathChar + `+)`)
	// patternRelative finds a relative path that climbs with "..": main..HEAD, HEAD~3...main and {1..3} are not paths.
	patternRelative = regexp.MustCompile(`(^|[^\w:/.@{~$-])((?:\./)*\.\.(?:/` + pathChar + `*)?)`)
	patternCd       = regexp.MustCompile(`(?:^|[;&|(]\s*|\s)(?:cd|pushd)\s+(['"]?)([^\s'";|&<>()]+)(['"]?)`)
	patternWorktree = regexp.MustCompile(`\bgit\b[^;&|\n]*\bworktree\s+add\b[^;&|\n]*\.claude/worktrees`)
	patternDate     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func under(path, root string) bool {
	root = strings.TrimRight(root, "/")
	return path == root || strings.HasPrefix(path, root+"/")
}

// resolve returns the absolute path with its symbolic links followed up to the last existing folder, so that a link
// neither takes a path out of a folder nor brings it in unseen.
func resolve(path, cwd string) (string, error) {
	if rel, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rel)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	rest := ""
	for {
		r, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", err
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = parent
	}
}

// realPath expands ~ and the environment variables, then follows the links (resolve).
func realPath(path, cwd, home string) string {
	path = os.Expand(path, func(name string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return "$" + name
	})
	if path == "~" {
		path = home
	} else if rel, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rel)
	}
	r, err := resolve(path, cwd)
	if err != nil {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		return filepath.Clean(path)
	}
	return r
}

func gitOutput(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// projectRoots returns the project roots: CLAUDE_PROJECT_DIR, the main repository of the current folder (worktrees
// included) and the top of the working tree of the current folder.
func projectRoots(cwd, home string) []string {
	var out []string
	if env := os.Getenv("CLAUDE_PROJECT_DIR"); env != "" {
		out = append(out, realPath(env, cwd, home))
	}
	if common := gitOutput(cwd, "rev-parse", "--git-common-dir"); common != "" {
		common = realPath(common, cwd, home)
		if filepath.Base(common) == ".git" {
			out = append(out, filepath.Dir(common))
		} else {
			out = append(out, cwd)
		}
	}
	if top := gitOutput(cwd, "rev-parse", "--show-toplevel"); top != "" {
		out = append(out, realPath(top, cwd, home))
	}
	if len(out) == 0 {
		out = append(out, cwd)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// openFolders returns the registry folders whose last event is a grant with a valid expiry date not yet past. An
// unreadable line is skipped; a missing or unreadable registry opens nothing.
func openFolders(home string) []string {
	f, err := os.Open(registryPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	state := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e struct {
			Event  string `json:"evenement"`
			Path   string `json:"chemin"`
			Expire any    `json:"expire"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Path == "" {
			continue
		}
		switch e.Event {
		case "octroi":
			state[e.Path], _ = e.Expire.(string)
		case "revocation":
			delete(state, e.Path)
		}
	}
	today := time.Now().Format("2006-01-02")
	var out []string
	for path, expire := range state {
		if patternDate.MatchString(expire) && expire >= today {
			out = append(out, realPath(path, "/", home))
		}
	}
	return out
}

// auditSandbox appends a line to the audit log, next to the exception registry: outside ~/.claude, where a session
// writes.
func auditSandbox(kind, cwd, tool, path, detail string) {
	dir := filepath.Dir(registryPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return // the audit does not block the decision
	}
	f, err := os.OpenFile(filepath.Join(dir, "sandbox-audit.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return // the audit does not block the decision
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\t%s\t%s\t%s\t%s\n", time.Now().Format("2006-01-02T15:04:05"), kind, cwd, tool, path, detail)
}

// reachedPaths returns the paths a tool call reaches, resolved.
func reachedPaths(a toolCall, cwd, home string) []string {
	var out []string
	if a.Tool != "Bash" {
		for _, key := range []string{"file_path", "path", "notebook_path", "directory"} {
			if v := text(a.Input, key); v != "" {
				out = append(out, realPath(v, cwd, home))
			}
		}
		return out
	}
	command := text(a.Input, "command")
	for _, m := range patternPath.FindAllStringSubmatch(command, -1) {
		word := strings.TrimRight(m[2], ",:")
		if strings.HasPrefix(word, "~") && word != "~" && !strings.HasPrefix(word, "~/") {
			continue // ~user or a word that starts with ~
		}
		out = append(out, realPath(word, cwd, home))
	}
	// Relative paths: outside heredoc bodies, which hold program text full of "../" imports and links.
	// ponytail: a script in a heredoc can still open "../../x"; absolute paths in it are still read.
	line := strings.Join(linesWithoutHeredoc(command), "\n")
	for _, m := range patternRelative.FindAllStringSubmatchIndex(line, -1) {
		// A ".." glued to a name ("..foo") is a name, not the parent folder.
		if end := m[5]; end < len(line) && line[end-1] == '.' && !strings.ContainsRune(" \t\n'\"`;|&<>()", rune(line[end])) {
			continue
		}
		out = append(out, realPath(strings.TrimRight(line[m[4]:m[5]], ",:"), cwd, home))
	}
	// Targets of cd and pushd, relative ones included.
	for _, m := range patternCd.FindAllStringSubmatch(command, -1) {
		if strings.HasPrefix(m[2], "-") || m[1] != m[3] {
			continue
		}
		out = append(out, realPath(m[2], cwd, home))
	}
	return out
}

// worktreeViolation returns the reason to refuse a call that creates a worktree under .claude/worktrees/, or "".
func worktreeViolation(a toolCall) string {
	switch {
	case a.Tool == "EnterWorktree" && (text(a.Input, "name") != "" || text(a.Input, "path") == ""):
		return "EnterWorktree creates its worktree under .claude/worktrees/"
	case (a.Tool == "Agent" || a.Tool == "Task") && text(a.Input, "isolation") == "worktree":
		return `isolation: "worktree" creates the sub-agent's worktree under .claude/worktrees/`
	case a.Tool == "Bash" && patternWorktree.MatchString(text(a.Input, "command")):
		return "`git worktree add` targets .claude/worktrees/"
	}
	return ""
}

// guardSandbox returns the reason to refuse a call that leaves the project, or "".
func guardSandbox(a toolCall) string {
	home, _ := os.UserHomeDir()
	cwd := realPath(a.Cwd, "/", home)
	if readOnlyAgents[a.AgentType] && a.Tool == "Bash" {
		if why := readOnlyViolation(text(a.Input, "command"), 0); why != "" {
			auditSandbox("DENIED-READONLY", cwd, a.Tool, "", a.AgentType+": "+why)
			return "Read-only agent: " + why + ". The " + a.AgentType + " sub-agent reads and reports; it does " +
				"not write files or change the repository. Report what to change to the agent that launched you."
		}
	}
	if why := worktreeViolation(a); why != "" {
		auditSandbox("DENIED-WORKTREE", cwd, a.Tool, "", why)
		return "Worktree: " + why + ". Rule ~/.claude/rules/sandbox-confinement.md: worktrees go under " +
			"`<project>/.worktrees/<name>` only. Create it there (`git worktree add .worktrees/<name> -b <branch>` " +
			"or the project's own command), then enter it with EnterWorktree `path`."
	}
	roots := projectRoots(cwd, home)
	allowed := append([]string{filepath.Join(home, ".claude")}, roots...)
	guarded := append([]string{home}, guardedAreas...)
	opened := openFolders(home)
	in := func(path string, dirs []string) string {
		for _, d := range dirs {
			if under(path, d) {
				return d
			}
		}
		return ""
	}
	for _, path := range reachedPaths(a, cwd, home) {
		if in(path, allowed) != "" || strings.HasPrefix(path, "/tmp/claude-") || in(path, guarded) == "" {
			continue
		}
		if open := in(path, opened); open != "" {
			auditSandbox("exception-used", cwd, a.Tool, path, open)
			continue
		}
		detail, _ := json.Marshal(a.Input)
		auditSandbox("DENIED", cwd, a.Tool, path, truncate(string(detail), 300))
		return "Sandbox: `" + path + "` is outside the project folder (" + strings.Join(roots, ", ") + "). " +
			"Rule ~/.claude/rules/sandbox-confinement.md: stop and ask the user. An exception is " +
			"opened by the user through `harnessctl allow <folder> --reason <text>` (a confirmation window, " +
			"30 days at most) and closed by `harnessctl revoke <folder>`."
	}
	return harnessViolation(a, cwd, home, roots)
}
