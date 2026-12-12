package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Harness write rule and harness lists: cases copied from the TestGardeHarnais* tests of hook_test.go in
// nexus/cmd/nexusctl. The project entries of the old list (openspec/config.yaml, .agents/) now come from the project
// list.

// harnessProject prepares a throwaway project and home folder with the folders the harness cases write into.
func harnessProject(t *testing.T) (project, home string) {
	t.Helper()
	project, home = sandbox(t)
	for _, d := range []string{".claude/commands", "docs", "openspec"} {
		must(t, os.MkdirAll(filepath.Join(project, d), 0o755))
	}
	must(t, os.MkdirAll(filepath.Join(home, ".claude", "rules"), 0o755))
	must(t, os.MkdirAll(filepath.Join(home, ".claude", "projects", "p", "memory"), 0o755))
	return project, home
}

// refusedAsHarness checks that the call gets "deny" with a reason that points to harnessctl edit.
func refusedAsHarness(t *testing.T, cwd, tool string, input map[string]any) {
	t.Helper()
	deny, reason := refused(t, cwd, tool, input)
	if !deny || !strings.Contains(reason, "harnessctl edit") {
		t.Errorf("must be refused as a harness write: %s %v (deny=%v, %q)", tool, input, deny, reason)
	}
}

func passes(t *testing.T, cwd, tool string, input map[string]any) {
	t.Helper()
	if deny, reason := refused(t, cwd, tool, input); deny {
		t.Errorf("must pass: %s %v (%q)", tool, input, reason)
	}
}

func TestDirectWriteToAHarnessFileIsRefused(t *testing.T) {
	project, home := harnessProject(t)

	t.Run("Edit of ~/.claude/settings.json", func(t *testing.T) {
		refusedAsHarness(t, project, "Edit", map[string]any{"file_path": filepath.Join(home, ".claude", "settings.json"),
			"old_string": "a", "new_string": "b"})
	})
	t.Run("Write of <root>/.claude/harness.txt", func(t *testing.T) {
		refusedAsHarness(t, project, "Write", map[string]any{"file_path": filepath.Join(project, ".claude", "harness.txt")})
	})
	t.Run("Write, Edit and MultiEdit of built-in list files", func(t *testing.T) {
		for _, path := range []string{
			filepath.Join(home, ".claude", "rules", "errors.md"),
			filepath.Join(home, ".claude", "settings.json"),
			filepath.Join(project, "CLAUDE.md"),
			filepath.Join(project, ".claude", "commands", "x.md"),
			filepath.Join(project, "sub", "AGENTS.md"),
			"CLAUDE.md",
		} {
			for _, tool := range []string{"Write", "Edit", "MultiEdit"} {
				refusedAsHarness(t, project, tool, map[string]any{"file_path": path})
			}
		}
	})
	t.Run("NotebookEdit under .claude/", func(t *testing.T) {
		refusedAsHarness(t, project, "NotebookEdit", map[string]any{"notebook_path": filepath.Join(project, ".claude", "n.ipynb")})
	})
	t.Run("files outside the harness pass", func(t *testing.T) {
		for _, path := range []string{
			filepath.Join(home, ".claude", "projects", "p", "memory", "m.md"), // automatic memory: written directly
			filepath.Join(project, "docs", "backlog.md"),
			filepath.Join(project, "openspec", "changes", "x", "proposal.md"),
		} {
			passes(t, project, "Write", map[string]any{"file_path": path})
		}
		passes(t, project, "Read", map[string]any{"file_path": filepath.Join(project, "CLAUDE.md")})
	})
}

func TestSymlinkIntoTheHarnessIsRefused(t *testing.T) {
	project, _ := harnessProject(t)
	must(t, os.Symlink(filepath.Join(project, ".claude"), filepath.Join(project, "docs", "link")))
	refusedAsHarness(t, project, "Write", map[string]any{"file_path": filepath.Join(project, "docs", "link", "commands", "x.md")})
}

func TestBashWriteToTheHarnessIsRefused(t *testing.T) {
	project, home := harnessProject(t)
	rules := filepath.Join(home, ".claude", "rules", "r.md")
	for _, c := range []string{
		"echo x > CLAUDE.md",
		"sed -i s/a/b/ " + rules,
		"echo x >> " + rules,
		"cat <<'E' > " + rules + "\ntext\nE",
		"tee " + rules + " < file",
		"perl -pi -e 's/a/b/' CLAUDE.md",
		"mv draft.md " + rules,
		"rm -f .claude/commands/x.md",
		"cp draft.md CLAUDE.md",
		"touch .claude/x",
		"bash -c 'echo x > CLAUDE.md'",
		"ls && echo x > CLAUDE.md",
		"echo x > $HOME/.claude/rules/r.md",
		"harnessctl list > CLAUDE.md",
	} {
		t.Run(c, func(t *testing.T) {
			if deny, reason := refused(t, project, "Bash", map[string]any{"command": c}); !deny {
				t.Errorf("must be refused: %q (%q)", c, reason)
			}
		})
	}
}

func TestBashThatDoesNotWriteTheHarnessPasses(t *testing.T) {
	project, home := harnessProject(t)
	rules := filepath.Join(home, ".claude", "rules", "r.md")
	for _, c := range []string{
		"harnessctl edit CLAUDE.md --old a --new b",
		"harnessctl edit CLAUDE.md --old a --new 'b > c'",
		"harnessctl edit " + rules + " --old a --new b && ls",
		"cat CLAUDE.md",
		"cat " + rules + " > /tmp/copy.md",
		"cp CLAUDE.md /tmp/copy.md",
		"sed -n 1,5p " + rules,
		"grep -rn errors " + filepath.Dir(rules),
		"echo x > docs/backlog.md",
		"git add .claude/commands/x.md",
	} {
		t.Run(c, func(t *testing.T) {
			code, out := runGuard(t, map[string]any{"tool_name": "Bash", "cwd": project, "tool_input": map[string]any{"command": c}})
			if code != 0 || out != "" {
				t.Errorf("must pass with exit code 0 and no output: %q (%d, %q)", c, code, out)
			}
		})
	}
	// Control: the same project refuses a harness write, so the cases above pass for the right reason.
	refusedAsHarness(t, project, "Bash", map[string]any{"command": "echo x > CLAUDE.md"})
}

func TestProjectListEntryIsProtected(t *testing.T) {
	project, home := harnessProject(t)
	writeFile(t, filepath.Join(project, ".claude", "harness.txt"), "# project harness\nopenspec/config.yaml\n")

	refusedAsHarness(t, project, "Write", map[string]any{"file_path": filepath.Join(project, "openspec", "config.yaml")})

	paths, err := harnessPaths(project, home)
	if err != nil {
		t.Fatalf("harnessPaths: %v", err)
	}
	if !slices.Contains(paths, filepath.Join(project, "openspec", "config.yaml")) {
		t.Errorf("project entry missing from %q", paths)
	}
}

func TestProjectListEntriesOutsideTheRootAreIgnored(t *testing.T) {
	project, home := harnessProject(t)
	writeFile(t, filepath.Join(project, ".claude", "harness.txt"), "~/.bashrc\n../x\n/etc/hosts\nopenspec/config.yaml\n")
	roots := []string{project}

	paths, err := harnessPaths(project, home)
	if err != nil {
		t.Fatalf("harnessPaths: %v", err)
	}
	for _, p := range []string{filepath.Join(home, ".bashrc"), filepath.Join(filepath.Dir(project), "x"), "/etc/hosts"} {
		if slices.Contains(paths, p) {
			t.Errorf("entry outside the root kept: %s in %q", p, paths)
		}
	}
	for path, want := range map[string]bool{
		filepath.Join(home, ".bashrc"):            false,
		filepath.Join(filepath.Dir(project), "x"): false,
		"/etc/hosts": false,
		filepath.Join(project, "openspec", "config.yaml"): true, // control: the valid entry of the same list counts
	} {
		got, err := isHarness(path, roots, home)
		if err != nil || got != want {
			t.Errorf("isHarness(%s) = %v, %v; want %v", path, got, err, want)
		}
	}
	// "../x" from the root is not a harness file: a write there passes the guard (/tmp is not guarded).
	passes(t, project, "Write", map[string]any{"file_path": filepath.Join(filepath.Dir(project), "x")})
}

func TestMissingProjectListIsAnEmptyList(t *testing.T) {
	project, home := harnessProject(t)
	paths, err := harnessPaths(project, home)
	if err != nil {
		t.Fatalf("harnessPaths without a project list: %v", err)
	}
	for _, p := range []string{
		filepath.Join(home, ".claude", "rules") + "/",
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(project, "CLAUDE.md"),
		filepath.Join(project, ".claude") + "/",
	} {
		if !slices.Contains(paths, p) {
			t.Errorf("built-in entry %s missing from %q", p, paths)
		}
	}
	if slices.Contains(paths, filepath.Join(project, "openspec", "config.yaml")) {
		t.Errorf("project entry without a project list: %q", paths)
	}
}

func TestHarnessOfEachProjectRoot(t *testing.T) {
	first, home := harnessProject(t)
	second := tempDir(t)
	writeFile(t, filepath.Join(second, ".claude", "harness.txt"), "openspec/config.yaml\n")
	roots := []string{first, second}
	for path, want := range map[string]bool{
		filepath.Join(second, "openspec", "config.yaml"): true,
		filepath.Join(first, "openspec", "config.yaml"):  false,
		filepath.Join(first, "CLAUDE.md"):                true,
		filepath.Join(second, "CLAUDE.md"):               true,
		filepath.Join(first, "a", "b", "AGENTS.md"):      true,
		filepath.Join(first, "README.md"):                false,
	} {
		got, err := isHarness(path, roots, home)
		if err != nil || got != want {
			t.Errorf("isHarness(%s) = %v, %v; want %v", path, got, err, want)
		}
	}
}

func TestUnreadableProjectListIsRefused(t *testing.T) {
	project, home := harnessProject(t)
	// A folder in place of the file: unreadable whatever the user running the test.
	must(t, os.MkdirAll(filepath.Join(project, ".claude", "harness.txt"), 0o755))

	if _, err := harnessPaths(project, home); !errors.Is(err, ErrProjectHarnessListUnreadable) {
		t.Errorf("harnessPaths: %v, want ErrProjectHarnessListUnreadable", err)
	}
	if _, err := isHarness(filepath.Join(project, "docs", "x.md"), []string{project}, home); !errors.Is(err, ErrProjectHarnessListUnreadable) {
		t.Errorf("isHarness: %v, want ErrProjectHarnessListUnreadable", err)
	}
	deny, reason := refused(t, project, "Write", map[string]any{"file_path": filepath.Join(project, "docs", "x.md")})
	if !deny || !strings.Contains(reason, ".claude/harness.txt") {
		t.Errorf("must be refused with a reason that names the list: deny=%v, %q", deny, reason)
	}
}

func TestBuiltInListIsGeneric(t *testing.T) {
	b, err := os.ReadFile("harness.txt")
	if err != nil {
		t.Fatalf("built-in list: %v", err)
	}
	var entries []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			entries = append(entries, l)
		}
	}
	if !slices.Contains(entries, ".claude/") {
		t.Errorf("built-in list without .claude/: %q", entries)
	}
	for _, s := range []string{"prices.json", "openspec/", ".vibe/", ".agents/"} {
		if strings.Contains(string(b), s) {
			t.Errorf("built-in list contains the project entry %s", s)
		}
	}
}
