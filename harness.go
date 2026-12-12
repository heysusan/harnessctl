package main

// Harness lists and the harness write rule of the account guard.
//
// The harness is the set of files that configure Claude Code: rules, skills, hooks, settings and instructions. It is the
// union of the built-in list (harness.txt) and, for each project root, of <root>/.claude/harness.txt. The guard refuses
// a direct write to a harness file; harnessctl edit changes one after a confirmation window.

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed harness.txt
var builtInHarness string

// ErrProjectHarnessListUnreadable: <root>/.claude/harness.txt exists but cannot be read.
var ErrProjectHarnessListUnreadable = errors.New("project harness list unreadable")

// ProjectHarnessListError carries the path of the unreadable project list and the read error.
type ProjectHarnessListError struct {
	Path string
	Err  error
}

func (e *ProjectHarnessListError) Error() string { return ErrProjectHarnessListUnreadable.Error() }

func (e *ProjectHarnessListError) Unwrap() []error {
	return []error{ErrProjectHarnessListUnreadable, e.Err}
}

// listEntries returns the entries of a harness list: one per line, "#" opens a comment.
func listEntries(list string) []string {
	var out []string
	for _, l := range strings.Split(list, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

// entryPath returns the absolute path of an entry: "~/" is the home folder, the rest the root; a trailing "/" stays.
func entryPath(entry, root, home string) string {
	base := root
	if rel, ok := strings.CutPrefix(entry, "~/"); ok {
		base, entry = home, rel
	}
	p := filepath.Join(base, entry)
	if strings.HasSuffix(entry, "/") {
		p += "/"
	}
	return p
}

// harnessPaths returns the absolute harness paths for a project root: the built-in list and <root>/.claude/harness.txt.
// A path that ends with "/" is a folder.
func harnessPaths(root, home string) ([]string, error) {
	var out []string
	for _, e := range listEntries(builtInHarness) {
		out = append(out, entryPath(e, root, home))
	}
	list := filepath.Join(root, ".claude", "harness.txt")
	b, err := os.ReadFile(list)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, &ProjectHarnessListError{Path: list, Err: err}
	}
	for _, e := range listEntries(string(b)) {
		// A project protects its own files only.
		if strings.HasPrefix(e, "~/") || strings.HasPrefix(e, "/") || slices.Contains(strings.Split(e, "/"), "..") {
			continue
		}
		out = append(out, entryPath(e, root, home))
	}
	return out, nil
}

// realOr returns the path with its links followed, or the path itself when it does not exist.
func realOr(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// isHarness tells whether the resolved absolute path is a harness file for one of the project roots.
func isHarness(path string, roots []string, home string) (bool, error) {
	for _, root := range roots {
		paths, err := harnessPaths(root, home)
		if err != nil {
			return false, err
		}
		for _, p := range paths {
			// "**/NAME": a file of that name in any folder under the base folder.
			if dir, name, ok := strings.Cut(p, "/**/"); ok {
				if filepath.Base(path) == name && strings.HasPrefix(path, realOr(dir)+"/") {
					return true, nil
				}
				continue
			}
			real := realOr(strings.TrimSuffix(p, "/"))
			if path == real || strings.HasSuffix(p, "/") && strings.HasPrefix(path, real+"/") {
				return true, nil
			}
		}
	}
	return false, nil
}

// writeTools are the tools that write the file of their file_path or notebook_path.
var writeTools = set("Write", "Edit", "MultiEdit", "NotebookEdit")

// harnessViolation returns the reason to refuse a call that writes a harness file, or "". An unreadable project list
// refuses the call too.
func harnessViolation(a toolCall, cwd, home string, roots []string) string {
	var listErr *ProjectHarnessListError
	target := func(word string) bool {
		if word == "" || listErr != nil {
			return listErr != nil
		}
		ok, err := isHarness(realPath(word, cwd, home), roots, home)
		if errors.As(err, &listErr) {
			return true
		}
		return ok
	}
	why := ""
	if a.Tool == "Bash" {
		why = walkCommand(text(a.Input, "command"), 0, func(seg []string, prog string, rest []string) string {
			if writes(seg, prog, rest, target) {
				if prog == "" {
					prog = "shell"
				}
				return "the command " + prog + " writes a harness file"
			}
			return ""
		})
	} else if writeTools[a.Tool] {
		for _, key := range []string{"file_path", "notebook_path"} {
			if target(text(a.Input, key)) {
				why = a.Tool + " writes a harness file"
				break
			}
		}
	}
	switch {
	case listErr != nil:
		auditSandbox("DENIED-HARNESS", cwd, a.Tool, listErr.Path, "project harness list unreadable")
		return "Harness: the project harness list `" + listErr.Path + "` cannot be read, so the guard cannot tell " +
			"whether this call writes a harness file. Make .claude/harness.txt a readable text file (or remove it " +
			"for an empty list), then retry the call."
	case why != "":
		auditSandbox("DENIED-HARNESS", cwd, a.Tool, "", why)
		return "Harness: " + why + ". Rules, skills, hooks, settings and instructions (built-in list harness.txt and " +
			"<root>/.claude/harness.txt) change through `harnessctl edit <path> --old <text> --new <text>`, which " +
			"shows the change in a window and waits for the user's approval. --old \"\" creates a file."
	}
	return ""
}
