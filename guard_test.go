package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Account guard: cases copied from the sandbox part of hook_test.go in nexus/cmd/nexusctl.

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(content), 0o644))
}

// tempDir is a folder under /tmp that never starts with /tmp/claude-, which the guard lets through.
func tempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "harnessctl-test-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(d) })
	d, err = filepath.EvalSymlinks(d)
	must(t, err)
	return d
}

// runGuard passes a tool call to hook sandbox and returns the exit code and the standard output.
func runGuard(t *testing.T, call any) (int, string) {
	t.Helper()
	in, ok := call.(string)
	if !ok {
		b, err := json.Marshal(call)
		must(t, err)
		in = string(b)
	}
	var out bytes.Buffer
	code := hookSandbox(strings.NewReader(in), &out)
	return code, out.String()
}

func parseDecision(t *testing.T, out string) (string, string) {
	t.Helper()
	var d struct {
		H struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	must(t, json.Unmarshal([]byte(out), &d))
	if d.H.Event != "PreToolUse" {
		t.Fatalf("event %q", d.H.Event)
	}
	return d.H.Decision, d.H.Reason
}

// sandbox prepares a throwaway home folder and project, and the exception registry.
func sandbox(t *testing.T) (project, home string) {
	t.Helper()
	home = tempDir(t)
	project = tempDir(t)
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	lines := []string{
		"not json",
		`{"evenement": "octroi", "chemin": "/srv/ouvert", "expire": "` + tomorrow + `"}`,
		`{"evenement": "octroi", "chemin": "/srv/expire", "expire": "` + yesterday + `"}`,
		`{"evenement": "octroi", "chemin": "/srv/revoque", "expire": "` + tomorrow + `"}`,
		`{"evenement": "revocation", "chemin": "/srv/revoque"}`,
		`{"evenement": "octroi", "chemin": "/srv/datefolle", "expire": "bad"}`,
		`{"evenement": "octroi", "chemin": "/srv/renouvele", "expire": "` + yesterday + `"}`,
		`{"evenement": "octroi", "chemin": "/srv/renouvele", "expire": "` + tomorrow + `"}`,
		`{"evenement": "octroi", "chemin": "` + filepath.Join(home, "data", "x") + `", "expire": "` + tomorrow + `"}`,
		`{"evenement": "archive", "texte": "old line"}`,
	}
	writeFile(t, filepath.Join(home, ".config", "harnessctl", "exceptions.jsonl"), strings.Join(lines, "\n")+"\n")
	must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HARNESSCTL_REGISTRY", "")
	t.Setenv("HARNESSCTL_REGISTRE", "")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	return project, home
}

func refused(t *testing.T, cwd, tool string, input map[string]any) (bool, string) {
	t.Helper()
	code, out := runGuard(t, map[string]any{"tool_name": tool, "cwd": cwd, "tool_input": input})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if out == "" {
		return false, ""
	}
	d, reason := parseDecision(t, out)
	return d == "deny", reason
}

func auditLines(t *testing.T, home string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, ".config", "harnessctl", "sandbox-audit.log"))
	if os.IsNotExist(err) {
		return 0
	}
	must(t, err)
	return strings.Count(string(b), "\n")
}

func TestReadOutsideTheProjectIsRefused(t *testing.T) {
	project, home := sandbox(t)
	before := auditLines(t, home)
	code, out := runGuard(t, map[string]any{"tool_name": "Read", "cwd": project,
		"tool_input": map[string]any{"file_path": filepath.Join(home, "secret.txt")}})
	if code != 0 || !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Fatalf("deny expected: %d %q", code, out)
	}
	if after := auditLines(t, home); after != before+1 {
		t.Errorf("sandbox-audit.log: %d lines, %d expected", after, before+1)
	}
}

func TestReadInsideTheProjectPasses(t *testing.T) {
	project, home := sandbox(t)
	code, out := runGuard(t, map[string]any{"tool_name": "Read", "cwd": project,
		"tool_input": map[string]any{"file_path": filepath.Join(project, "go.mod")}})
	if code != 0 || out != "" {
		t.Errorf("empty output expected: %d %q", code, out)
	}
	// The same read in a sibling folder of the home is outside the project.
	if r, _ := refused(t, project, "Read", map[string]any{"file_path": filepath.Join(home, "other", "go.mod")}); !r {
		t.Error("a sibling folder of the project must be refused")
	}
}

func TestExceptionInForcePasses(t *testing.T) {
	project, home := sandbox(t)
	code, out := runGuard(t, map[string]any{"tool_name": "Read", "cwd": project,
		"tool_input": map[string]any{"file_path": filepath.Join(home, "data", "x", "a.txt")}})
	if code != 0 || out != "" {
		t.Errorf("empty output expected: %d %q", code, out)
	}
	// The exception opens ~/data/x only, not its neighbours.
	if r, _ := refused(t, project, "Read", map[string]any{"file_path": filepath.Join(home, "data", "y", "a.txt")}); !r {
		t.Error("a folder without an exception must be refused")
	}
}

func TestPathUnderTmpClaudePasses(t *testing.T) {
	project, home := sandbox(t)
	if r, reason := refused(t, project, "Read", map[string]any{"file_path": "/tmp/claude-1000/x"}); r {
		t.Errorf("must pass: %s", reason)
	}
	if r, _ := refused(t, project, "Bash", map[string]any{"command": "cp /tmp/claude-1000/x " + filepath.Join(home, "x")}); !r {
		t.Error("a command that also reaches the home folder must be refused")
	}
}

func TestRegistryExceptions(t *testing.T) {
	project, home := sandbox(t)
	reads := func(path string) bool {
		r, _ := refused(t, project, "Read", map[string]any{"file_path": path})
		return r
	}
	for _, path := range []string{"/srv/ouvert/f", "/srv/ouvert", "/srv/renouvele/sous/f", filepath.Join(project, "README.md"),
		filepath.Join(home, ".claude", "rules", "x.md"), "/usr/lib/x", "/tmp/claude-1000/x"} {
		if reads(path) {
			t.Errorf("must pass: %s", path)
		}
	}
	for _, path := range []string{"/srv/expire/f", "/srv/revoque/f", "/srv/datefolle/f", "/srv/jamais/f", "/srv/ouvert-autre/f",
		// The registry is under ~/.config, a guarded area: the agent neither reads nor writes it.
		filepath.Join(home, ".config", "harnessctl", "exceptions.jsonl")} {
		if !reads(path) {
			t.Errorf("must be refused: %s", path)
		}
	}
	_, reason := refused(t, project, "Read", map[string]any{"file_path": "/srv/jamais/f"})
	if !strings.Contains(reason, "harnessctl allow") {
		t.Errorf("the reason does not point to harnessctl allow: %s", reason)
	}
	auditPath := filepath.Join(home, ".config", "harnessctl", "sandbox-audit.log")
	audit, _ := os.ReadFile(auditPath)
	if !strings.Contains(string(audit), "\tDENIED\t") || !strings.Contains(string(audit), "\texception-used\t") {
		t.Errorf("incomplete audit: %s", audit)
	}
	if fi, err := os.Stat(auditPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the audit log must exist with mode 0600: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "sandbox-audit.log")); err == nil {
		t.Error("the old audit log under .claude is still written")
	}
}

func TestWithoutRegistryEverythingIsRefused(t *testing.T) {
	project, home := sandbox(t)
	must(t, os.Remove(filepath.Join(home, ".config", "harnessctl", "exceptions.jsonl")))
	if r, _ := refused(t, project, "Read", map[string]any{"file_path": "/srv/ouvert/f"}); !r {
		t.Error("without a registry, /srv/ouvert must be refused")
	}
}

func TestBashCommands(t *testing.T) {
	project, home := sandbox(t)
	bash := func(c string) bool {
		r, _ := refused(t, project, "Bash", map[string]any{"command": c})
		return r
	}
	for _, c := range []string{
		"cat /srv/jamais/f",
		"ls ~/Documents",
		"ls ~",
		"cat $HOME/.ssh/id_ed25519",
		"cd /srv/jamais && ls",
		"cd " + home + "/Documents && ls",
		"echo x > '/srv/jamais/f'",
		"ls;cat /srv/jamais/f",
		"git worktree add .claude/worktrees/x -b x",
		"git worktree add .claude/worktrees/x",
	} {
		if !bash(c) {
			t.Errorf("must be refused: %s", c)
		}
	}
	for _, c := range []string{
		"ls docs",
		"cat /srv/ouvert/f",
		"cat /etc/hosts",
		"cd docs && ls",
		"curl https://example.test/srv/jamais",
		"git log origin/main --oneline",
		"ls ~/.claude/rules",
		"git worktree add .worktrees/x -b x",
		"cd - && ls",
	} {
		if bash(c) {
			t.Errorf("must pass: %s", c)
		}
	}
}

// TestRelativeAndBracedPaths covers a relative path that climbs out of the project with "..", and $HOME written ${HOME}.
func TestRelativeAndBracedPaths(t *testing.T) {
	project, home := sandbox(t)
	bash := func(c string) bool {
		r, _ := refused(t, project, "Bash", map[string]any{"command": c})
		return r
	}
	up, err := filepath.Rel(project, filepath.Join(home, ".ssh", "id_ed25519"))
	must(t, err)
	if !strings.HasPrefix(up, "..") {
		t.Fatalf("fixture: %s", up)
	}
	for _, c := range []string{
		"cat ${HOME}/.ssh/id_ed25519",
		"cat " + up,
		"cat ./" + up,
		"cat '" + up + "'",
		"echo $(cat " + up + ")",
		"wc -l <" + up,
		"cp x " + up + " && ls",
		"tar cf x.tar --directory=" + up,
		"python3 - " + up + " <<'EOF'\nprint(1)\nEOF",
		"cat <<EOF\nx\nEOF\ncat " + up,
	} {
		if !bash(c) {
			t.Errorf("must be refused: %s", c)
		}
	}
	for _, c := range []string{
		"git diff main..HEAD",
		"git log HEAD~3...main",
		"echo {1..3}",
		"ls ./docs",
		"ls docs/../docs",
		"python3 - <<'EOF'\nimport x from '../domain/run'\nEOF",
		"cat > f.md <<-EOF\n\tsee ../setups/\n\tEOF",
	} {
		if bash(c) {
			t.Errorf("must pass: %s", c)
		}
	}
}

func TestWorktreesUnderClaudeWorktreesAreRefused(t *testing.T) {
	project, _ := sandbox(t)
	for _, a := range []struct {
		tool  string
		input map[string]any
		deny  bool
	}{
		{"EnterWorktree", map[string]any{"name": "x"}, true},
		{"EnterWorktree", map[string]any{}, true},
		{"EnterWorktree", map[string]any{"path": filepath.Join(project, ".worktrees", "x")}, false},
		{"Agent", map[string]any{"isolation": "worktree"}, true},
		{"Task", map[string]any{"isolation": "worktree"}, true},
		{"Agent", map[string]any{"prompt": "x"}, false},
		{"Bash", map[string]any{"command": "git worktree add .claude/worktrees/x"}, true},
	} {
		if r, _ := refused(t, project, a.tool, a.input); r != a.deny {
			t.Errorf("%s %v: deny %v, expected %v", a.tool, a.input, r, a.deny)
		}
	}
}

// TestWorkingTreeTopIsAProjectRoot: a worktree outside the main checkout is a project root when the current folder is in
// it, even with CLAUDE_PROJECT_DIR unset.
func TestWorkingTreeTopIsAProjectRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	_, home := sandbox(t)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	mainTree := filepath.Join(home, "main")
	worktree := filepath.Join(home, "wt")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", mainTree},
		{"-C", mainTree, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", mainTree, "worktree", "add", "-q", worktree, "-b", "wt"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	sub := filepath.Join(worktree, "sub")
	must(t, os.MkdirAll(sub, 0o755))
	if r, reason := refused(t, sub, "Read", map[string]any{"file_path": filepath.Join(worktree, "go.mod")}); r {
		t.Errorf("a file of the working tree must pass: %s", reason)
	}
	if r, reason := refused(t, sub, "Read", map[string]any{"file_path": filepath.Join(mainTree, "go.mod")}); r {
		t.Errorf("a file of the main checkout must pass: %s", reason)
	}
	if r, _ := refused(t, sub, "Read", map[string]any{"file_path": filepath.Join(home, "secret.txt")}); !r {
		t.Error("a file of the home folder outside both trees must be refused")
	}
}

func TestUnreadableInputDecidesNothing(t *testing.T) {
	project, _ := sandbox(t)
	if code, out := runGuard(t, "not json"); code != 0 || out != "" {
		t.Errorf("unreadable input: %d %q", code, out)
	}
	if r, _ := refused(t, project, "Read", map[string]any{"file_path": "/srv/jamais/f"}); !r {
		t.Error("a readable call outside the project must still be refused")
	}
}
