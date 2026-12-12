package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Journal of the windows and report: cases copied from consent_test.go and TestRefusDelibereEtFenetreIndisponible in
// nexus/cmd/nexusctl, with the journal path of Decision 5.

// captureStderr runs f and returns what it wrote on the standard error.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	previous := os.Stderr
	r, w, err := os.Pipe()
	must(t, err)
	os.Stderr = w
	defer func() { os.Stderr = previous }()
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	f()
	must(t, w.Close())
	return <-done
}

// exitError returns the error of a process that ended with the given code.
func exitError(t *testing.T, code string) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+code).Run()
	if err == nil {
		t.Fatalf("sh -c 'exit %s' succeeded", code)
	}
	return err
}

// journalLines returns the entries of the journal, a missing journal being empty.
func journalLines(t *testing.T, path string) []entry {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	must(t, err)
	var out []entry
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var e entry
		must(t, json.Unmarshal([]byte(l), &e))
		out = append(out, e)
	}
	return out
}

func TestJournalPathFollowsTheRegistryFolder(t *testing.T) {
	config := tempDir(t)
	for name, c := range map[string]struct {
		registry, journal, xdg, want string
	}{
		"HARNESSCTL_JOURNAL wins":           {"/r/exceptions.jsonl", "/j/journal.jsonl", config, "/j/journal.jsonl"},
		"next to HARNESSCTL_REGISTRY":       {"/r/exceptions.jsonl", "", config, "/r/journal.jsonl"},
		"under XDG_CONFIG_HOME":             {"", "", config, filepath.Join(config, "harnessctl", "journal.jsonl")},
		"under the home folder without XDG": {"", "", "", filepath.Join(config, ".config", "harnessctl", "journal.jsonl")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", config)
			t.Setenv("HARNESSCTL_REGISTRY", c.registry)
			t.Setenv("HARNESSCTL_JOURNAL", c.journal)
			t.Setenv("XDG_CONFIG_HOME", c.xdg)
			if got := journalPath(); got != c.want {
				t.Errorf("journalPath() = %q, want %q", got, c.want)
			}
		})
	}
}

// Spec scenario "Registre et journal hors du binaire", journal part: the test binary, run with XDG_CONFIG_HOME=<c>,
// appends to <c>/harnessctl/journal.jsonl and writes nothing next to the executable.
func TestJournalIsUnderXDGConfigHomeAndNotNextToTheBinary(t *testing.T) {
	_, _, _ = throwawayRegistry(t)
	config := tempDir(t)
	t.Setenv("HARNESSCTL_REGISTRY", "")
	t.Setenv("HARNESSCTL_JOURNAL", "")
	t.Setenv("XDG_CONFIG_HOME", config)
	folder := tempDir(t)
	expire := time.Now().AddDate(0, 0, 1).Format(dateLayout)
	writeFile(t, filepath.Join(config, "harnessctl", "exceptions.jsonl"),
		`{"id":"1","evenement":"octroi","heure":"","chemin":"`+folder+`","expire":"`+expire+`"}`+"\n")

	if code := cmdRevoke([]string{folder}); code != 0 {
		t.Fatalf("revoke: code %d", code)
	}
	var out bytes.Buffer
	if code := cmdList(&out, nil); code != 0 {
		t.Fatalf("list: code %d", code)
	}

	lines := journalLines(t, filepath.Join(config, "harnessctl", "journal.jsonl"))
	if len(lines) < 2 || lines[0].Event != "debut" || lines[0].Tool != "harnessctl" || commandOf(lines[0].Args) != "revoke" {
		t.Errorf("journal under XDG_CONFIG_HOME: %+v", lines)
	}
	exe, err := os.Executable()
	must(t, err)
	for _, name := range []string{"journal.jsonl", ".nexusctl"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s written next to the executable: %v", name, err)
		}
	}
}

func TestJournaledWritesTheStartBeforeTheBodyAndTheEndAfter(t *testing.T) {
	journal := filepath.Join(tempDir(t), "harnessctl", "journal.jsonl")
	t.Setenv("HARNESSCTL_JOURNAL", journal)
	var during []entry
	code := journaled([]string{"edit", "/p/CLAUDE.md", "--token", "s3cret"}, identity{Account: "harnessctl", Source: "fenêtre"}, func(s *session) int {
		during = journalLines(t, journal)
		s.decision("accordee")
		return 7
	})
	if code != 7 {
		t.Errorf("code %d, want the code of the body", code)
	}
	if len(during) != 1 || during[0].Event != "debut" {
		t.Fatalf("the start must be written before the body runs: %+v", during)
	}
	lines := journalLines(t, journal)
	if len(lines) != 3 || lines[1].Event != "decision" || lines[1].Decision != "accordee" || lines[2].Event != "fin" {
		t.Fatalf("debut, decision, fin expected: %+v", lines)
	}
	start := lines[0]
	if start.ID == "" || lines[1].ID != start.ID || lines[2].ID != start.ID {
		t.Errorf("the three lines must share one id: %+v", lines)
	}
	if start.Tool != "harnessctl" || start.Account != "harnessctl" || start.Source != "fenêtre" {
		t.Errorf("start line: %+v", start)
	}
	if strings.Join(start.Args, " ") != "edit /p/CLAUDE.md --token ***" {
		t.Errorf("secret values must be masked in the journal: %v", start.Args)
	}
	if lines[2].ExitCode == nil || *lines[2].ExitCode != 7 || lines[2].DurationMs == nil {
		t.Errorf("end line: %+v", lines[2])
	}
	if raw, _ := os.ReadFile(journal); strings.Contains(string(raw), "kubeconfig") {
		t.Errorf("a harnessctl entry has no kubeconfig field: %s", raw)
	}
}

func TestJournaledRunsNothingWhenTheJournalIsUnreachable(t *testing.T) {
	blocker := filepath.Join(tempDir(t), "file")
	writeFile(t, blocker, "")
	t.Setenv("HARNESSCTL_JOURNAL", filepath.Join(blocker, "journal.jsonl"))
	ran := false
	var code int
	msg := captureStderr(t, func() {
		code = journaled([]string{"edit"}, identity{}, func(*session) int { ran = true; return 0 })
	})
	if code != 1 || ran {
		t.Errorf("code %d, body ran %v: nothing must run without a journal", code, ran)
	}
	if !strings.Contains(msg, ErrJournalUnreachable.Error()) {
		t.Errorf("message %q", msg)
	}
}

func TestWriteEntryReturnsATypedErrorWithTheCause(t *testing.T) {
	blocker := filepath.Join(tempDir(t), "file")
	writeFile(t, blocker, "")
	err := writeEntry(filepath.Join(blocker, "journal.jsonl"), entry{ID: "1", Event: "debut"})
	if !errors.Is(err, ErrJournalUnreachable) {
		t.Fatalf("error %v, want ErrJournalUnreachable", err)
	}
	var cause *os.PathError
	if !errors.As(err, &cause) {
		t.Errorf("the cause must be kept: %v", err)
	}
}

func TestMaskHidesSecretOptionValues(t *testing.T) {
	got := mask([]string{"edit", "--password=x", "--token", "y", "--reason", "r", "--token"})
	if want := "edit --password=*** --token *** --reason r --token"; strings.Join(got, " ") != want {
		t.Errorf("mask: %q, want %q", strings.Join(got, " "), want)
	}
}

func TestZenityCode(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"Allow clicked":       {nil, "accordee"},
		"Refuse clicked":      {exitError(t, "1"), "refusee"},
		"delay elapsed":       {exitError(t, "5"), "indisponible"},
		"zenity not in PATH":  {&exec.Error{Name: "zenity", Err: exec.ErrNotFound}, "indisponible"},
		"no display (code 2)": {exitError(t, "2"), "indisponible"},
	} {
		if got := zenityCode(c.err); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestDeliberateRefusalAndUnavailableWindow(t *testing.T) {
	for name, c := range map[string]struct {
		err       error
		code      int
		message   error
		forbidden error
		decision  string
	}{
		"Refuse clicked":     {exitError(t, "1"), 3, ErrRefusedInWindow, ErrWindowUnavailable, "refusee"},
		"delay elapsed":      {exitError(t, "5"), 4, ErrWindowUnavailable, ErrRefusedInWindow, "indisponible"},
		"zenity not in PATH": {&exec.Error{Name: "zenity", Err: exec.ErrNotFound}, 4, ErrWindowUnavailable, ErrRefusedInWindow, "indisponible"},
	} {
		t.Run(name, func(t *testing.T) {
			journal := filepath.Join(tempDir(t), "journal.jsonl")
			s := &session{journal: journal, id: "1"}
			var code int
			msg := captureStderr(t, func() {
				s.decision(zenityCode(c.err))
				code = s.refusal()
			})
			lines := journalLines(t, journal)
			if code != c.code || !strings.Contains(msg, c.message.Error()) || strings.Contains(msg, c.forbidden.Error()) {
				t.Errorf("code %d (want %d), message %q", code, c.code, msg)
			}
			if len(lines) != 1 || lines[0].Event != "decision" || lines[0].Decision != c.decision || lines[0].ID != "1" {
				t.Errorf("journal: %+v, want one %q decision", lines, c.decision)
			}
		})
	}
}

func TestUnavailableMessageSaysWhatToCheck(t *testing.T) {
	if m := ErrWindowUnavailable.Error(); !strings.Contains(m, "zenity") || !strings.Contains(m, "display") {
		t.Errorf("the message must name zenity and the display: %q", m)
	}
}

const sampleJournal = `{"id":"1","evenement":"debut","outil":"nexusadm","heure":"2026-12-01T10:00:00Z","args":["grant","request"]}
{"id":"1","evenement":"decision","heure":"2026-12-01T10:00:05Z","decision":"accordee"}
{"id":"2","evenement":"debut","outil":"nexusadm","heure":"2026-12-02T10:00:00Z","args":["grant","request"]}
{"id":"2","evenement":"decision","heure":"2026-12-02T10:00:05Z","decision":"refusee"}
{"id":"3","evenement":"debut","outil":"nexusadm","heure":"2026-12-03T10:00:00Z","args":["grant"]}
{"id":"3","evenement":"decision","heure":"2026-12-03T10:00:05Z","decision":"indisponible"}
{"id":"4","evenement":"debut","outil":"nexusctl","heure":"2026-12-03T10:00:00Z","args":["-n","x","delete","pod"]}
{"id":"4","evenement":"decision","heure":"2026-12-03T10:00:05Z","decision":"accordee"}
{"id":"5","evenement":"debut","outil":"harnessctl","heure":"2026-10-01T10:00:00Z","args":["allow","/d"]}
{"id":"5","evenement":"decision","heure":"2026-10-01T10:00:05Z","decision":"accordee"}
{"id":"6","evenement":"debut","outil":"harnessctl","heure":"2026-12-04T10:00:00Z","args":["list"]}
not json
`

func TestDecisionReport(t *testing.T) {
	since := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	rows, skipped, err := decisionReport(strings.NewReader(sampleJournal), since)
	must(t, err)
	if skipped != 1 {
		t.Errorf("skipped lines: %d", skipped)
	}
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	if r := rows[0]; r.Tool != "nexusadm" || r.Command != "grant" || r.Granted != 1 || r.Refused != 1 || r.Unavailable != 1 {
		t.Errorf("grant row: %+v", r)
	}
	if r := rows[1]; r.Tool != "nexusctl" || r.Command != "delete" || r.Granted != 1 {
		t.Errorf("the command skips a flag and its value: %+v", r)
	}
}

func TestAcceptanceRate(t *testing.T) {
	if got := (decisionRow{Granted: 391, Refused: 4, Unavailable: 29}).rate(); got != "99 %" {
		t.Errorf("rate: %s", got)
	}
	if got := (decisionRow{Unavailable: 2}).rate(); got != "-" {
		t.Errorf("rate without a decision: %s", got)
	}
}

func TestCmdReportCodes(t *testing.T) {
	journal := filepath.Join(tempDir(t), "journal.jsonl")
	t.Setenv("HARNESSCTL_JOURNAL", journal)
	var out bytes.Buffer
	var code int
	msg := captureStderr(t, func() { code = cmdReport(&out, nil) })
	if code != 1 || !strings.Contains(msg, ErrJournalUnreachable.Error()) {
		t.Errorf("missing journal: code %d, message %q", code, msg)
	}
	writeFile(t, journal, sampleJournal)
	for _, args := range [][]string{{"--days", "0"}, {"--days", "3651"}, {"--days", "x"}, {"--days"}, {"extra"}} {
		msg := captureStderr(t, func() { code = cmdReport(&out, args) })
		if code != 2 || !strings.Contains(msg, "usage:") {
			t.Errorf("%v: code %d, message %q", args, code, msg)
		}
	}
	if code := cmdReport(&out, []string{"--days", "3650"}); code != 0 {
		t.Errorf("report: code %d", code)
	}
}

// Spec scenario "Rapport des fenêtres".
func TestReportCountsTheDecisionsOfEachCommand(t *testing.T) {
	journal := filepath.Join(tempDir(t), "journal.jsonl")
	t.Setenv("HARNESSCTL_JOURNAL", journal)
	at := time.Now().AddDate(0, 0, -2).UTC().Format(time.RFC3339)
	old := time.Now().AddDate(0, 0, -20).UTC().Format(time.RFC3339)
	writeFile(t, journal, strings.Join([]string{
		`{"id":"a","evenement":"debut","outil":"harnessctl","heure":"` + at + `","args":["edit","/p/CLAUDE.md"]}`,
		`{"id":"a","evenement":"decision","heure":"` + at + `","decision":"accordee"}`,
		`{"id":"b","evenement":"debut","outil":"harnessctl","heure":"` + at + `","args":["edit","/p/CLAUDE.md"]}`,
		`{"id":"b","evenement":"decision","heure":"` + at + `","decision":"refusee"}`,
		`{"id":"c","evenement":"debut","outil":"harnessctl","heure":"` + old + `","args":["edit","/p/CLAUDE.md"]}`,
		`{"id":"c","evenement":"decision","heure":"` + old + `","decision":"accordee"}`,
	}, "\n")+"\n")
	var out bytes.Buffer
	if code := cmdReport(&out, []string{"--days", "7"}); code != 0 {
		t.Fatalf("report: code %d", code)
	}
	var row []string
	for _, l := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(l); len(f) >= 4 && f[0] == "harnessctl" && f[1] == "edit" {
			row = f
		}
	}
	if row == nil || row[2] != "1" || row[3] != "1" {
		t.Errorf("edit must count 1 granted and 1 refused:\n%s", out.String())
	}
}
