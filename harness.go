package main

// Harness lists and the harness write rule of the account guard.
//
// The harness is the set of files that configure Claude Code: rules, skills, hooks, settings and instructions. It is the
// union of the built-in list (harness.txt) and, for each project root, of <root>/.claude/harness.txt. The guard refuses
// a direct write to a harness file; harnessctl edit changes one after a confirmation window.

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

// Errors of harnessctl edit.
var (
	ErrNotHarness          = errors.New("file outside the harness: edit it directly")
	ErrOldTextNotFound     = errors.New("the text to replace is not in the file")
	ErrOldTextAmbiguous    = errors.New("the text to replace appears more than once: lengthen it or add --replace-all")
	ErrNoChange            = errors.New("the replacement changes nothing")
	ErrFileExists          = errors.New("the file already exists: an empty --old only creates a file")
	ErrFileChanged         = errors.New("the file changed during the confirmation: nothing was written")
	ErrValueUnreadable     = errors.New("@file value unreadable")
	ErrValueOutsideProject = errors.New("@file value outside the project roots: only project files are read")
)

// editRequest is a parsed harnessctl edit command.
type editRequest struct {
	path, old, replacement, reason string
	all                            bool
}

// replaceText applies the replacement as the Edit tool does: one occurrence, or all of them with all.
func replaceText(content, old, replacement string, all bool) (string, int, error) {
	if old == replacement {
		return "", 0, ErrNoChange
	}
	n := strings.Count(content, old)
	switch {
	case n == 0:
		return "", 0, ErrOldTextNotFound
	case n > 1 && !all:
		return "", 0, ErrOldTextAmbiguous
	}
	if all {
		return strings.ReplaceAll(content, old, replacement), n, nil
	}
	return strings.Replace(content, old, replacement, 1), 1, nil
}

// underRoot tells whether folder is the root or one of its subfolders, links followed.
func underRoot(root, folder string) bool {
	r, err1 := filepath.EvalSymlinks(root)
	d, err2 := filepath.EvalSymlinks(folder)
	return err1 == nil && err2 == nil && under(d, r)
}

// value reads an option value: @file reads a file under one of the project roots, @@ starts a text with @.
func value(v, cwd string, roots []string) (string, error) {
	if strings.HasPrefix(v, "@@") {
		return v[1:], nil
	}
	f, ok := strings.CutPrefix(v, "@")
	if !ok {
		return v, nil
	}
	f, err := resolve(f, cwd)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrValueUnreadable, err)
	}
	// A file of another folder (key, kubeconfig) must not end up in the harness.
	if !slices.ContainsFunc(roots, func(r string) bool { return underRoot(r, filepath.Dir(f)) }) {
		return "", ErrValueOutsideProject
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrValueUnreadable, err)
	}
	return string(b), nil
}

// parseEdit parses the arguments that follow "edit": <path> --old <text> --new <text> [--replace-all] [--reason <text>].
func parseEdit(args []string, cwd string, roots []string) (editRequest, error) {
	var d editRequest
	if len(args) < 1 {
		return d, ErrInvalidArgument
	}
	d.path = args[0]
	var hasOld, hasNew bool
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--replace-all" {
			d.all = true
			continue
		}
		if i+1 >= len(args) {
			return d, ErrInvalidArgument
		}
		i++
		var err error
		switch a {
		case "--old":
			d.old, err = value(args[i], cwd, roots)
			hasOld = true
		case "--new":
			d.replacement, err = value(args[i], cwd, roots)
			hasNew = true
		case "--reason":
			d.reason = args[i]
		default:
			return d, ErrInvalidArgument
		}
		if err != nil {
			return d, err
		}
	}
	if !hasOld || !hasNew {
		return d, ErrInvalidArgument
	}
	return d, nil
}

const usageEdit = "usage: harnessctl edit <path> --old <text> --new <text> [--replace-all] [--reason <text>]\n" +
	"       --old \"\" on a missing file creates it; @file reads the value from a project file, @@ starts a text with @."

// prefixLines puts mark before every line of the text.
func prefixLines(text, mark string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		b.WriteString(mark + " " + l + "\n")
	}
	return b.String()
}

// editText composes what the window shows: the file, the removed and added lines, then the reason.
// ponytail: plain text; slice 2.3.1 brings the warnings on removed guards and the quoting of the agent text.
func editText(d editRequest, path, cwd string, occurrences int, creation bool) string {
	var b strings.Builder
	if creation {
		b.WriteString("Create a harness file\n\n")
	} else {
		b.WriteString("Change a harness file\n\n")
	}
	fmt.Fprintf(&b, "%-11s %s\n%-11s %s\n", "File", path, "Folder", cwd)
	if !creation {
		fmt.Fprintf(&b, "%-11s %d\n\nREMOVED\n%s", "Occurrences", occurrences, prefixLines(d.old, "-"))
	}
	b.WriteString("\nADDED\n" + prefixLines(d.replacement, "+"))
	if d.reason != "" {
		b.WriteString("\nReason given by the agent, not checked:\n" + prefixLines(d.reason, "  |"))
	}
	return b.String()
}

// readHarness returns the content and the mode of the file, and tells whether it is a creation (empty --old, missing file).
func readHarness(path string, d editRequest) (string, os.FileMode, bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) && d.old == "" {
		return "", 0o644, true, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if d.old == "" {
		return "", 0, false, ErrFileExists
	}
	b, err := os.ReadFile(path)
	return string(b), info.Mode().Perm(), false, err
}

// writeAtomically writes the file through a temporary file of the same folder and a rename, keeping the mode.
func writeAtomically(path, content string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	t, err := os.CreateTemp(filepath.Dir(path), ".harnessctl-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	if _, err := t.WriteString(content); err != nil {
		t.Close()
		return err
	}
	if err := t.Close(); err != nil {
		return err
	}
	if err := os.Chmod(t.Name(), mode); err != nil {
		return err
	}
	return os.Rename(t.Name(), path)
}

// cmdEdit runs harnessctl edit with the arguments that follow "edit": 0 written, 1 error, 2 usage, 3 refused, 4 window
// unavailable.
func cmdEdit(args []string) int {
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	roots := projectRoots(cwd, home)
	d, err := parseEdit(args, cwd, roots)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		fmt.Fprintln(os.Stderr, usageEdit)
		return codeUsage
	}
	path, err := resolve(d.path, cwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, "cannot resolve the path, check it:", d.path, err)
		return 1
	}
	ok, err := isHarness(path, roots, home)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	if !ok {
		fmt.Fprintln(os.Stderr, prefix, ErrNotHarness, "("+path+")")
		return 1
	}
	current, mode, creation, err := readHarness(path, d)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, path, err)
		return 1
	}
	result, n := d.replacement, 0
	if !creation {
		if result, n, err = replaceText(current, d.old, d.replacement, d.all); err != nil {
			fmt.Fprintln(os.Stderr, prefix, path, err)
			return 1
		}
	}
	if err := windowText("harnessctl: change "+filepath.Base(path), editText(d, path, cwd, n, creation), true); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			fmt.Fprintln(os.Stderr, prefix, "refused in the window: nothing was written.")
			return codeRefused
		}
		fmt.Fprintln(os.Stderr, prefix, "the confirmation window did not open, nothing was written:", err)
		return 4
	}
	// The file has not moved since the preview: otherwise the window did not show what gets written.
	if now, _, _, err := readHarness(path, d); err != nil || now != current {
		fmt.Fprintln(os.Stderr, prefix, path, ErrFileChanged)
		return 1
	}
	if err := writeAtomically(path, result, mode); err != nil {
		fmt.Fprintln(os.Stderr, prefix, path, "not written:", err)
		return 1
	}
	fmt.Println(prefix, path, "changed")
	return 0
}
