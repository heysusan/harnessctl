package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// harnessctl edit: cases copied from harness_test.go in nexus/cmd/nexusctl. The isHarness cases of TestEstHarnais and
// TestEstHarnaisSuitLesLiens are in harness_list_test.go. answer and refusal (exceptions_test.go) replace the window;
// harnessProject is in harness_list_test.go.

// editProject prepares a throwaway project and home folder (harnessProject) and moves into the project.
func editProject(t *testing.T) (project, home string) {
	t.Helper()
	project, home = harnessProject(t)
	t.Chdir(project)
	return project, home
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.org",
		"-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestReplaceText(t *testing.T) {
	cases := []struct {
		name                      string
		content, old, replacement string
		all                       bool
		want                      string
		n                         int
		err                       error
	}{
		{"one occurrence is replaced", "a b c", "b", "X", false, "a X c", 1, nil},
		{"several occurrences without --replace-all are ambiguous", "a b b", "b", "X", false, "", 0, ErrOldTextAmbiguous},
		{"--replace-all replaces every occurrence", "a b b", "b", "X", true, "a X X", 2, nil},
		{"a missing text is not found", "a b c", "z", "X", false, "", 0, ErrOldTextNotFound},
		{"a replacement equal to the old text changes nothing", "a b c", "b", "b", false, "", 0, ErrNoChange},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, n, err := replaceText(c.content, c.old, c.replacement, c.all)
			if !errors.Is(err, c.err) || got != c.want || n != c.n {
				t.Errorf("got %q %d %v, want %q %d %v", got, n, err, c.want, c.n, c.err)
			}
		})
	}
}

func TestEditWritesAfterApproval(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, "CLAUDE.md")
	writeFile(t, f, "# Title\n\nold text\n")
	preview := answer(t, nil)
	if code := cmdEdit([]string{f, "--old", "old text", "--new", "new text", "--reason", "trial"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := readFile(t, f); got != "# Title\n\nnew text\n" {
		t.Errorf("content: %q", got)
	}
	for _, want := range []string{f, "trial", "- old text", "+ new text"} {
		if !strings.Contains(*preview, want) {
			t.Errorf("the window does not show %q:\n%s", want, *preview)
		}
	}
}

// Atomic write: the file keeps its mode, and no temporary file stays in its folder.
func TestEditWritesAtomicallyAndKeepsTheMode(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, ".claude", "settings.json")
	writeFile(t, f, `{"a": 1}`)
	must(t, os.Chmod(f, 0o600))
	answer(t, nil)
	if code := cmdEdit([]string{f, "--old", "1", "--new", "2"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := readFile(t, f); got != `{"a": 2}` {
		t.Errorf("content: %q", got)
	}
	info, err := os.Stat(f)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(f))
	must(t, err)
	for _, e := range entries {
		if e.Name() != "settings.json" && e.Name() != "commands" {
			t.Errorf("leftover entry %q in the folder", e.Name())
		}
	}
}

func TestEditRefusedInTheWindowWritesNothing(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, "CLAUDE.md")
	writeFile(t, f, "old\n")
	answer(t, refusal(t))
	if code := cmdEdit([]string{f, "--old", "old", "--new", "new"}); code != 3 {
		t.Errorf("code %d, want 3", code)
	}
	if got := readFile(t, f); got != "old\n" {
		t.Errorf("the file changed despite the refusal: %q", got)
	}
}

func TestEditWithTheWindowUnavailableWritesNothing(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, "CLAUDE.md")
	writeFile(t, f, "old\n")
	answer(t, &exec.Error{Name: "zenity", Err: exec.ErrNotFound})
	if code := cmdEdit([]string{f, "--old", "old", "--new", "new"}); code != 4 {
		t.Errorf("code %d, want 4", code)
	}
	if got := readFile(t, f); got != "old\n" {
		t.Errorf("the file changed: %q", got)
	}
}

// Spec scenario "Édition hors du harnais".
func TestEditOutsideTheHarnessExitsWithoutWindow(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, "README.md")
	writeFile(t, f, "a\n")
	opened := false
	previous := windowText
	windowText = func(_, _ string, _ bool) error { opened = true; return nil }
	t.Cleanup(func() { windowText = previous })
	if code := cmdEdit([]string{"README.md", "--old", "a", "--new", "b"}); code != 1 {
		t.Errorf("code %d, want 1", code)
	}
	if opened {
		t.Error("a window opened for a file outside the harness")
	}
	if got := readFile(t, f); got != "a\n" {
		t.Errorf("the file changed: %q", got)
	}
}

// Spec scenario "Édition dans un worktree": the roots are the project roots of the current folder, so the file of the
// worktree changes and the one of the main checkout does not, even with CLAUDE_PROJECT_DIR on the main checkout.
func TestEditInAWorktreeChangesTheWorktreeFile(t *testing.T) {
	editProject(t)
	main := tempDir(t)
	git(t, main, "init", "-q")
	writeFile(t, filepath.Join(main, "CLAUDE.md"), "old text\n")
	git(t, main, "add", "CLAUDE.md")
	git(t, main, "commit", "-q", "-m", "init")
	worktree := filepath.Join(main, ".worktrees", "w")
	git(t, main, "worktree", "add", "-q", "-b", "w", worktree)
	t.Setenv("CLAUDE_PROJECT_DIR", main)
	t.Chdir(worktree)
	answer(t, nil)
	if code := cmdEdit([]string{"CLAUDE.md", "--old", "old text", "--new", "new text"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := readFile(t, filepath.Join(worktree, "CLAUDE.md")); got != "new text\n" {
		t.Errorf("worktree CLAUDE.md: %q", got)
	}
	if got := readFile(t, filepath.Join(main, "CLAUDE.md")); got != "old text\n" {
		t.Errorf("main checkout CLAUDE.md changed: %q", got)
	}
}

func TestEditCreatesAMissingFile(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, ".claude", "commands", "new.md")
	preview := answer(t, nil)
	if code := cmdEdit([]string{f, "--old", "", "--new", "# New\n"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := readFile(t, f); got != "# New\n" || !strings.Contains(*preview, "Create a harness file") {
		t.Errorf("creation: %q / %s", got, *preview)
	}
	// An existing file is not rewritten by an empty --old.
	if code := cmdEdit([]string{f, "--old", "", "--new", "other"}); code != 1 || readFile(t, f) != "# New\n" {
		t.Errorf("empty --old on an existing file: code %d, content %q", code, readFile(t, f))
	}
}

func TestEditFileChangedDuringTheWindowWritesNothing(t *testing.T) {
	project, _ := editProject(t)
	f := filepath.Join(project, "CLAUDE.md")
	writeFile(t, f, "old\n")
	previous := windowText
	windowText = func(_, _ string, _ bool) error { writeFile(t, f, "old\nslipped in\n"); return nil }
	t.Cleanup(func() { windowText = previous })
	if code := cmdEdit([]string{f, "--old", "old", "--new", "new"}); code != 1 {
		t.Errorf("code %d, want 1", code)
	}
	if got := readFile(t, f); got != "old\nslipped in\n" {
		t.Errorf("the file was rewritten: %q", got)
	}
}

func TestValueFromAFile(t *testing.T) {
	project, _ := editProject(t)
	roots := []string{project}
	writeFile(t, filepath.Join(project, "docs", "text.md"), "line 1\nline 2\n")
	t.Run("@file reads a file under a project root", func(t *testing.T) {
		if got, err := value("@docs/text.md", project, roots); err != nil || got != "line 1\nline 2\n" {
			t.Errorf("got %q %v", got, err)
		}
	})
	t.Run("@@ starts a text with @", func(t *testing.T) {
		if got, err := value("@@mention", project, roots); err != nil || got != "@mention" {
			t.Errorf("got %q %v", got, err)
		}
	})
	t.Run("a plain value is returned as is", func(t *testing.T) {
		if got, err := value("plain", project, roots); err != nil || got != "plain" {
			t.Errorf("got %q %v", got, err)
		}
	})
	t.Run("@file outside the project roots is refused", func(t *testing.T) {
		outside := filepath.Join(tempDir(t), "secret")
		writeFile(t, outside, "key")
		if _, err := value("@"+outside, project, roots); !errors.Is(err, ErrValueOutsideProject) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("@file missing is unreadable", func(t *testing.T) {
		if _, err := value("@docs/missing.md", project, roots); !errors.Is(err, ErrValueUnreadable) {
			t.Errorf("got %v", err)
		}
	})
}

func TestParseEditRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"x", "--old", "a"},
		{"x", "--old", "a", "--new"},
		{"x", "--unknown", "a", "--new", "b"},
	} {
		if _, err := parseEdit(args, "/", []string{"/"}); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestParseEditReadsTheOptions(t *testing.T) {
	got, err := parseEdit([]string{"CLAUDE.md", "--old", "a", "--new", "b", "--replace-all", "--reason", "why"}, "/", []string{"/"})
	want := editRequest{path: "CLAUDE.md", old: "a", replacement: "b", reason: "why", all: true}
	if err != nil || got != want {
		t.Errorf("got %+v %v, want %+v", got, err, want)
	}
}
