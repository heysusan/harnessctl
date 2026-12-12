package main

import (
	"path/filepath"
	"testing"
)

func TestReadOnlyAgentsCannotWriteThroughBash(t *testing.T) {
	project, _ := sandbox(t)
	deny := func(agent, command string) bool {
		t.Helper()
		code, out := runGuard(t, map[string]any{"tool_name": "Bash", "cwd": project, "agent_type": agent,
			"tool_input": map[string]any{"command": command}})
		if code != 0 {
			t.Fatalf("exit code %d", code)
		}
		if out == "" {
			return false
		}
		d, _ := parseDecision(t, out)
		return d == "deny"
	}
	for _, c := range []string{
		"touch " + filepath.Join(project, "x"),
		"echo x > notes.md",
		"echo x >> notes.md",
		"ls | tee out.txt",
		"rm -f go.sum",
		"mv a b",
		"cp a b",
		"touch x",
		"sed -i s/a/b/ f.go",
		"git commit -m x",
		"git -C sub checkout main",
		"git --no-pager stash",
		"git stash pop",
		"git worktree add ../x",
		"git push origin HEAD",
		"bash -c 'echo x > f'",
		"echo $(rm f)",
		"sudo rm -rf build",
	} {
		if !deny("Explore", c) {
			t.Errorf("Explore must not run: %s", c)
		}
	}
	for _, c := range []string{
		"grep -rn foo cmd/",
		"ls -la docs",
		"git log --oneline -5",
		"git --no-pager diff main",
		"git -C sub status",
		"git branch -a",
		"git worktree list | grep cnpg",
		"git stash list",
		"git stash show -p stash@{0}",
		"cat go.mod 2>/dev/null",
		"go vet ./... 2>&1 | head",
		"find . -name '*.go' > /dev/null",
		"sed -n 1,20p f.go",
	} {
		if deny("Plan", c) {
			t.Errorf("Plan must be able to run: %s", c)
		}
	}
	for _, agent := range []string{"", "general-purpose", "claude"} {
		if deny(agent, "echo x > notes.md") {
			t.Errorf("%q is not a read-only agent", agent)
		}
	}
	if !deny("claude-code-guide", "rm notes.md") {
		t.Error("claude-code-guide is read-only")
	}
}
