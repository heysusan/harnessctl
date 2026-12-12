package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSameDecisionsAsNexus compiles harnessctl and the nexus binary, and checks that both guards take the same
// decision on the mandatory cases of the account guard. Harness writes (Decision 3) are left out: only harnessctl
// refuses them. The change harnessctl-nexus-cleanup removes this test.
func TestSameDecisionsAsNexus(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles two binaries")
	}
	for _, tool := range []string{"go", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	nexusSrc, err := filepath.Abs(filepath.Join("..", "nexus"))
	must(t, err)
	if _, err := os.Stat(filepath.Join(nexusSrc, "cmd", "nexusctl")); err != nil {
		t.Skip("../nexus/cmd/nexusctl is absent (published mirror)")
	}

	// Not t.TempDir(): it can fall under /tmp/claude-, which the guard lets through.
	bin, err := os.MkdirTemp("/tmp", "parity-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(bin) })
	bin, err = filepath.EvalSymlinks(bin)
	must(t, err)
	harnessctlBin := filepath.Join(bin, "harnessctl")
	nexusBin := filepath.Join(bin, "nexus")
	build := func(dir, out, pkg string) {
		t.Helper()
		cmd := exec.Command("go", "build", "-o", out, pkg)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s in %s: %v\n%s", pkg, dir, err, b)
		}
	}
	build(".", harnessctlBin, ".")
	build(nexusSrc, nexusBin, "./cmd/nexusctl")

	home := filepath.Join(bin, "home")
	project := filepath.Join(home, "project")
	config := filepath.Join(home, ".config")
	must(t, os.MkdirAll(project, 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	// An empty registry, except the grant that the case "Exception in force" needs.
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	writeFile(t, filepath.Join(config, "harnessctl", "exceptions.jsonl"),
		`{"evenement": "octroi", "chemin": "`+filepath.Join(home, "data", "x")+`", "expire": "`+tomorrow+`"}`+"\n")
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + config,
		"CLAUDE_PROJECT_DIR=" + project,
	}

	denies := func(t *testing.T, input string, args ...string) bool {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = project
		cmd.Env = env
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return strings.Contains(string(out), `"permissionDecision":"deny"`)
	}

	for _, c := range []struct {
		name string
		call map[string]any
	}{
		{"read outside the project", map[string]any{"tool_name": "Read",
			"tool_input": map[string]any{"file_path": filepath.Join(home, "secret.txt")}}},
		{"read inside the project", map[string]any{"tool_name": "Read",
			"tool_input": map[string]any{"file_path": filepath.Join(project, "go.mod")}}},
		{"exception in force", map[string]any{"tool_name": "Read",
			"tool_input": map[string]any{"file_path": filepath.Join(home, "data", "x", "a.txt")}}},
		{"EnterWorktree without path", map[string]any{"tool_name": "EnterWorktree",
			"tool_input": map[string]any{"name": "x"}}},
		{"git worktree add under .claude/worktrees", map[string]any{"tool_name": "Bash",
			"tool_input": map[string]any{"command": "git worktree add .claude/worktrees/x"}}},
		{"touch by an Explore subagent", map[string]any{"tool_name": "Bash", "agent_type": "Explore",
			"tool_input": map[string]any{"command": "touch " + filepath.Join(project, "x")}}},
		{"path under /tmp/claude- passes", map[string]any{"tool_name": "Read",
			"tool_input": map[string]any{"file_path": "/tmp/claude-1000/x"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.call["cwd"] = project
			b, err := json.Marshal(c.call)
			must(t, err)
			got := denies(t, string(b), harnessctlBin, "hook", "sandbox")
			want := denies(t, string(b), nexusBin, "harness", "hook", "sandbox")
			if got != want {
				t.Errorf("harnessctl deny %v, nexus deny %v", got, want)
			}
		})
	}
}
