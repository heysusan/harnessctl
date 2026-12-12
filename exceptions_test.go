package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exception registry: cases copied from exceptions_test.go in nexus/cmd/nexusctl.

// throwawayRegistry prepares a throwaway home folder and project (sandbox), moves into the project, and points
// HARNESSCTL_REGISTRY to an empty registry. sandbox pre-fills the default registry with guard fixtures: this one is fresh.
func throwawayRegistry(t *testing.T) (registry, project, home string) {
	t.Helper()
	project, home = sandbox(t)
	t.Chdir(project)
	registry = filepath.Join(tempDir(t), "harnessctl", "exceptions.jsonl")
	t.Setenv("HARNESSCTL_REGISTRY", registry)
	return registry, project, home
}

// answer replaces the confirmation window: nil grants, an exit error with code 1 refuses. It returns the shown text.
func answer(t *testing.T, err error) (preview *string) {
	t.Helper()
	preview = new(string)
	previous := windowText
	windowText = func(_, text string, _ bool) error { *preview = text; return err }
	t.Cleanup(func() { windowText = previous })
	return preview
}

func refusal(t *testing.T) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit 1").Run()
	if err == nil {
		t.Fatal("sh -c 'exit 1' succeeded")
	}
	return err
}

func listJSON(t *testing.T) []exception {
	t.Helper()
	var out bytes.Buffer
	if code := cmdList(&out, []string{"--json"}); code != 0 {
		t.Fatalf("list --json: code %d", code)
	}
	var got []exception
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var e exception
		must(t, json.Unmarshal([]byte(l), &e))
		got = append(got, e)
	}
	return got
}

func TestExceptionsInForce(t *testing.T) {
	events := []exception{
		{Event: "octroi", Path: "/a", Expire: "2026-12-01"},
		{Event: "octroi", Path: "/b", Expire: "2026-11-01"},                                    // expired
		{Event: "octroi", Path: "/c", Expire: "2026-12-01"}, {Event: "revocation", Path: "/c"}, // revoked
		{Event: "octroi", Path: "/d", Expire: "2026-11-15"}, {Event: "octroi", Path: "/d", Expire: "2026-12-20"}, // renewed
		{Event: "archive", Text: "old line"},
		{Event: "octroi", Path: "/e", Expire: "2026-11-10"}, // last day of validity
	}
	var got []string
	for _, e := range inForce(events, "2026-11-10") {
		got = append(got, e.Path+"@"+e.Expire)
	}
	if strings.Join(got, " ") != "/a@2026-12-01 /d@2026-12-20 /e@2026-11-10" {
		t.Errorf("exceptions in force: %v", got)
	}
}

func TestUnreadableRegistry(t *testing.T) {
	registry, _, _ := throwawayRegistry(t)
	writeFile(t, registry, "{not json\n")
	if _, err := readRegistry(registry); !errors.Is(err, ErrRegistryUnreadable) {
		t.Errorf("corrupt registry: %v", err)
	}
	if events, err := readRegistry(filepath.Join(tempDir(t), "missing")); err != nil || events != nil {
		t.Errorf("missing registry: %v %v", events, err)
	}
}

func TestValidateFolder(t *testing.T) {
	_, project, home := throwawayRegistry(t)
	ok := tempDir(t)
	for _, d := range []string{".kube", ".ssh", ".config/nexus", ".claude", "work"} {
		must(t, os.MkdirAll(filepath.Join(home, d), 0o755))
	}
	writeFile(t, filepath.Join(ok, "file"), "x")
	must(t, os.MkdirAll(filepath.Join(project, "docs"), 0o755))
	roots := []string{project}
	cases := []struct {
		path string
		err  error
	}{
		{ok, nil},
		{filepath.Join(home, "work"), nil},
		{filepath.Join(ok, "file"), ErrPathNotAFolder},
		{filepath.Join(ok, "missing"), ErrPathNotAFolder},
		{home, ErrPathTooBroad},
		{filepath.Dir(home), ErrPathTooBroad},
		{filepath.Join(home, ".kube"), ErrPathSensitive},
		{filepath.Join(home, ".ssh"), ErrPathSensitive},
		{filepath.Join(home, ".config"), ErrPathSensitive}, // contains .config/nexus
		{filepath.Join(home, ".config", "nexus"), ErrPathSensitive},
		{filepath.Join(home, ".claude"), ErrPathSensitive},
		{project, ErrPathInProject},
		{filepath.Join(project, "docs"), ErrPathInProject},
	}
	for _, c := range cases {
		if err := validateFolder(c.path, roots, home); !errors.Is(err, c.err) {
			t.Errorf("%s: %v, want %v", c.path, err, c.err)
		}
	}
}

func TestSensitivePathsAreUnchanged(t *testing.T) {
	want := ".kube .ssh .gnupg .config/nexus .config/harnessctl .local/share/keyrings .claude"
	if got := strings.Join(sensitivePaths, " "); got != want {
		t.Errorf("sensitivePaths: %q, want %q", got, want)
	}
}

func TestAllowWritesTheRegistryAfterConsent(t *testing.T) {
	registry, _, _ := throwawayRegistry(t)
	folder := tempDir(t)
	preview := answer(t, nil)
	if code := cmdAllow([]string{folder, "--reason", "merge a project", "--days", "10", "--project", "susan"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	events, err := readRegistry(registry)
	must(t, err)
	if len(events) != 1 {
		t.Fatalf("events: %+v", events)
	}
	e := events[0]
	want := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	if e.Event != "octroi" || e.Path != folder || e.Reason != "merge a project" || e.Project != "susan" || e.Expire != want || e.Source != "fenetre" {
		t.Errorf("grant: %+v", e)
	}
	for _, s := range []string{folder, "merge a project", want} {
		if !strings.Contains(*preview, s) {
			t.Errorf("the window does not show %q:\n%s", s, *preview)
		}
	}
	b, err := os.ReadFile(registry)
	must(t, err)
	if !strings.Contains(string(b), `"evenement":"octroi"`) || !strings.Contains(string(b), `"chemin":`) {
		t.Errorf("registry format changed: %s", b)
	}
	info, err := os.Stat(registry)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("registry mode: %v", info.Mode().Perm())
	}
	// The same folder a second time: the window announces a renewal.
	cmdAllow([]string{folder, "--reason", "follow-up"})
	if !strings.Contains(*preview, "renewed") {
		t.Errorf("renewal not announced:\n%s", *preview)
	}
}

func TestAllowRefusedInTheWindowWritesNothing(t *testing.T) {
	registry, _, _ := throwawayRegistry(t)
	folder := tempDir(t)
	answer(t, refusal(t))
	if code := cmdAllow([]string{folder, "--reason", "trial"}); code != 3 {
		t.Errorf("refusal: code %d, want 3", code)
	}
	if _, err := os.Stat(registry); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the registry was written despite the refusal: %v", err)
	}
}

func TestAllowRejectsForbiddenFoldersWithoutAWindow(t *testing.T) {
	registry, project, home := throwawayRegistry(t)
	preview := answer(t, nil)
	must(t, os.MkdirAll(filepath.Join(home, ".kube"), 0o755))
	for _, d := range []string{home, filepath.Join(home, ".kube"), project} {
		if code := cmdAllow([]string{d, "--reason", "trial"}); code != 1 {
			t.Errorf("%s: code %d, want 1", d, code)
		}
	}
	if *preview != "" {
		t.Error("an invalid request opened a window")
	}
	if _, err := os.Stat(registry); !errors.Is(err, os.ErrNotExist) {
		t.Error("the registry exists")
	}
}

func TestParseAllow(t *testing.T) {
	cases := []struct {
		args []string
		err  error
	}{
		{[]string{"/d", "--reason", "x"}, nil},
		{[]string{"/d"}, ErrReasonRequired},
		{[]string{"/d", "--reason", " "}, ErrReasonRequired},
		{[]string{"/d", "--reason", "x", "--days", "31"}, ErrInvalidDays},
		{[]string{"/d", "--reason", "x", "--days", "0"}, ErrInvalidDays},
		{[]string{"/d", "--reason", "x", "--days", "abc"}, ErrInvalidDays},
		{[]string{"/d", "--reason"}, ErrInvalidArgument},
		{[]string{"/d", "--nope", "x"}, ErrInvalidArgument},
		{[]string{}, ErrInvalidArgument},
		{[]string{"--reason", "x"}, ErrInvalidArgument},
	}
	for _, c := range cases {
		if _, err := parseAllow(c.args); !errors.Is(err, c.err) {
			t.Errorf("%v: %v, want %v", c.args, err, c.err)
		}
	}
	d, err := parseAllow([]string{"/d", "--reason", "x", "--days", "7", "--project", "p"})
	if err != nil || d.path != "/d" || d.reason != "x" || d.days != 7 || d.project != "p" {
		t.Errorf("request: %+v %v", d, err)
	}
	if d, _ := parseAllow([]string{"/d", "--reason", "x"}); d.days != maxDays {
		t.Errorf("default duration: %d, want %d", d.days, maxDays)
	}
}

func TestRevokeClosesAFolderOnce(t *testing.T) {
	registry, _, _ := throwawayRegistry(t)
	folder := tempDir(t)
	answer(t, nil)
	cmdAllow([]string{folder, "--reason", "trial"})
	if code := cmdRevoke([]string{folder}); code != 0 {
		t.Fatalf("revoke: code %d", code)
	}
	events, _ := readRegistry(registry)
	if n := len(inForce(events, time.Now().Format("2006-01-02"))); n != 0 || len(events) != 2 || events[1].Event != "revocation" {
		t.Errorf("after revoke: %d in force, %+v", n, events)
	}
	// A second revocation has nothing to remove and writes nothing.
	if code := cmdRevoke([]string{folder}); code != 1 {
		t.Errorf("revoke of a closed folder: code %d, want 1", code)
	}
	if again, _ := readRegistry(registry); len(again) != 2 {
		t.Errorf("event written for nothing: %+v", again)
	}
}

func TestListShowsTheExceptionsInForce(t *testing.T) {
	_, _, _ = throwawayRegistry(t)
	folder := tempDir(t)
	answer(t, nil)
	if code := cmdAllow([]string{folder, "--reason", "trial", "--project", "p"}); code != 0 {
		t.Fatalf("allow: code %d", code)
	}
	got := listJSON(t)
	if len(got) != 1 || got[0].Path != folder || got[0].Project != "p" {
		t.Errorf("list --json: %+v", got)
	}
	var out bytes.Buffer
	if code := cmdList(&out, nil); code != 0 || !strings.Contains(out.String(), folder) {
		t.Errorf("list: code %d\n%s", code, out.String())
	}
	if code := cmdList(&out, []string{"--yaml"}); code != 2 {
		t.Errorf("list --yaml: code %d, want 2", code)
	}
}

func TestImportLegacy(t *testing.T) {
	md := "# Registry\n\n- 2026-11-08 : projet park, `~/folder`, read. Audit: done.\n- 2026-11-09 : projet sofrep, VM.\nfree line\n"
	list := "# comment\n2026-12-09 /srv/ok\n2026-10-28 /srv/expired\nbad line\n"
	var archives, grants []exception
	for _, e := range importLegacy(md, list, "2026-11-10") {
		if e.Event == "archive" {
			archives = append(archives, e)
		} else {
			grants = append(grants, e)
		}
	}
	if len(archives) != 2 || archives[0].Project != "park" || archives[1].Project != "sofrep" || !strings.HasPrefix(archives[0].Text, "2026-11-08 : projet park") {
		t.Errorf("archives: %+v", archives)
	}
	if len(grants) != 1 || grants[0].Path != "/srv/ok" || grants[0].Expire != "2026-12-09" || grants[0].Source != "import" {
		t.Errorf("grants: %+v", grants)
	}
}

func TestImportOnlyIntoAnEmptyRegistry(t *testing.T) {
	registry, _, home := throwawayRegistry(t)
	writeFile(t, filepath.Join(home, ".claude", "sandbox-exceptions.md"), "- 2026-11-08 : projet park, trial.\n")
	writeFile(t, filepath.Join(home, ".claude", "sandbox-allow.txt"), "2099-01-01 /srv/ok\n")
	preview := answer(t, nil)
	if code := cmdImport(nil); code != 0 {
		t.Fatalf("import: code %d", code)
	}
	events, err := readRegistry(registry)
	must(t, err)
	if len(events) != 2 || !strings.Contains(*preview, "/srv/ok") {
		t.Errorf("import: %+v\n%s", events, *preview)
	}
	if code := cmdImport(nil); code != 1 {
		t.Errorf("second import: code %d, want 1", code)
	}
	if again, _ := readRegistry(registry); len(again) != 2 {
		t.Errorf("the second import wrote: %+v", again)
	}
}

func TestAnEventIsOneJSONLine(t *testing.T) {
	registry, _, _ := throwawayRegistry(t)
	must(t, appendRegistry(registry, exception{ID: "1", Event: "octroi", Path: "/a", Reason: "line\non two"}))
	b, err := os.ReadFile(registry)
	if err != nil {
		t.Fatalf("registry not written: %v", err)
	}
	if strings.Count(string(b), "\n") != 1 || !json.Valid([]byte(strings.TrimSpace(string(b)))) {
		t.Errorf("an event must fit on one line: %q", b)
	}
}

// Spec scenario "Registre et journal hors du binaire", registry part: without HARNESSCTL_REGISTRY, the registry is
// under XDG_CONFIG_HOME, never next to the executable, and the old HARNESSCTL_REGISTRE variable is not read.
func TestRegistryFollowsXDGConfigHomeAndIgnoresHarnessctlRegistre(t *testing.T) {
	_, _, _ = throwawayRegistry(t)
	config := tempDir(t)
	old := filepath.Join(tempDir(t), "exceptions.jsonl")
	t.Setenv("HARNESSCTL_REGISTRY", "")
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HARNESSCTL_REGISTRE", old)
	expire := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	writeFile(t, filepath.Join(config, "harnessctl", "exceptions.jsonl"), `{"id":"1","evenement":"octroi","heure":"","chemin":"/srv/xdg","expire":"`+expire+`"}`+"\n")
	writeFile(t, old, `{"id":"2","evenement":"octroi","heure":"","chemin":"/srv/old","expire":"`+expire+`"}`+"\n")

	got := listJSON(t)
	if len(got) != 1 || got[0].Path != "/srv/xdg" {
		t.Errorf("list must read only $XDG_CONFIG_HOME/harnessctl/exceptions.jsonl: %+v", got)
	}

	folder := tempDir(t)
	answer(t, nil)
	if code := cmdAllow([]string{folder, "--reason", "trial"}); code != 0 {
		t.Fatalf("allow: code %d", code)
	}
	if code := cmdRevoke([]string{folder}); code != 0 {
		t.Fatalf("revoke: code %d", code)
	}
	events, err := readRegistry(filepath.Join(config, "harnessctl", "exceptions.jsonl"))
	must(t, err)
	if len(events) != 3 {
		t.Errorf("events under XDG_CONFIG_HOME: %+v", events)
	}
	if b, _ := os.ReadFile(old); strings.Count(string(b), "\n") != 1 {
		t.Errorf("HARNESSCTL_REGISTRE was written: %s", b)
	}
	exe, err := os.Executable()
	must(t, err)
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "exceptions.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a registry was written next to the executable: %v", err)
	}
}
