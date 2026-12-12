package main

// Journal of the confirmation windows, and the report on the decisions taken in them.
//
//	harnessctl report [--days N]   decisions taken in the windows over the last N days (30 by default)
//
// One JSONL file (journalPath), one object per event: debut, decision, fin. The format, French keys and values
// included, is the one nexus writes; the outil field is harnessctl.

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const usageReport = "usage: harnessctl report [--days N]"

var (
	ErrJournalUnreachable  = errors.New("the journal of the windows cannot be written or read: check that its folder exists and is writable")
	ErrRefusedInWindow     = errors.New("refused in the window: nothing was done")
	ErrWindowUnavailable   = errors.New("the confirmation window did not open or got no answer in time: nothing was done; check that zenity is installed and that a graphical display is available")
	ErrInvalidReportPeriod = errors.New("invalid period: --days takes a number of days, from 1 to 3650")
)

// identity is who runs a command, for the journal.
type identity struct {
	Account string `json:"compte"`
	Source  string `json:"source"`
}

// entry is a line of the journal. Empty fields are left out.
type entry struct {
	ID         string   `json:"id"`
	Event      string   `json:"evenement"` // debut, decision, fin
	Tool       string   `json:"outil,omitempty"`
	Time       string   `json:"heure"`
	OSUser     string   `json:"utilisateur_os,omitempty"`
	Account    string   `json:"compte,omitempty"`
	Source     string   `json:"source_compte,omitempty"`
	Folder     string   `json:"dossier,omitempty"`
	Args       []string `json:"args,omitempty"`
	Decision   string   `json:"decision,omitempty"` // accordee, refusee, indisponible
	ExitCode   *int     `json:"code_sortie,omitempty"`
	DurationMs *int64   `json:"duree_ms,omitempty"`
}

// journalPath is the journal of the windows: HARNESSCTL_JOURNAL, else journal.jsonl in the folder of the registry.
func journalPath() string {
	if v := os.Getenv("HARNESSCTL_JOURNAL"); v != "" {
		return v
	}
	return filepath.Join(filepath.Dir(registryPath()), "journal.jsonl")
}

func writeEntry(path string, e entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrJournalUnreachable, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrJournalUnreachable, err)
	}
	defer f.Close()
	line, _ := json.Marshal(e)
	if _, err := f.Write(append(line, '\n')); err != nil { // one write: concurrent appends stay line by line
		return fmt.Errorf("%w: %w", ErrJournalUnreachable, err)
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

type session struct {
	journal string
	id      string
	last    string // last decision written: accordee, refusee or indisponible
}

// refusal writes the message of the last decision and returns the exit code: 3 for a refusal in the window, 4 when
// the window did not open or got no answer.
func (s *session) refusal() int {
	if s.last == "refusee" {
		fmt.Fprintln(os.Stderr, prefix, ErrRefusedInWindow)
		return codeRefused
	}
	fmt.Fprintln(os.Stderr, prefix, ErrWindowUnavailable)
	return 4
}

func (s *session) decision(d string) {
	s.last = d
	if err := writeEntry(s.journal, entry{ID: s.id, Event: "decision", Time: now(), Decision: d}); err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
	}
}

// journaled writes the start before the body (journal unreachable: nothing runs), runs the body, writes the end.
func journaled(args []string, id identity, body func(*session) int) int {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	s := &session{journal: journalPath(), id: hex.EncodeToString(b)}
	osUser := ""
	if u, err := user.Current(); err == nil {
		osUser = u.Username
	}
	cwd, _ := os.Getwd()
	start := time.Now()
	if err := writeEntry(s.journal, entry{ID: s.id, Event: "debut", Tool: "harnessctl", Time: now(), OSUser: osUser,
		Account: id.Account, Source: id.Source, Folder: cwd, Args: mask(args)}); err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	code := body(s)
	ms := time.Since(start).Milliseconds()
	// The end cannot be written: reported, without hiding the code of the command.
	if err := writeEntry(s.journal, entry{ID: s.id, Event: "fin", Time: now(), ExitCode: &code, DurationMs: &ms}); err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
	}
	return code
}

var secretOptions = map[string]bool{"--password": true, "--token": true}

// mask replaces the value of the secret options. A value that follows the option (--token x) is masked too.
func mask(args []string) []string {
	out := slices.Clone(args)
	for i := 0; i < len(out); i++ {
		name, _, inline := strings.Cut(out[i], "=")
		switch {
		case !secretOptions[name]:
		case inline:
			out[i] = name + "=***"
		case i+1 < len(out):
			i++
			out[i] = "***"
		}
	}
	return out
}

// decisionRow counts the decisions of one command.
type decisionRow struct {
	Tool, Command                 string
	Granted, Refused, Unavailable int
}

// rate is the share of granted among the windows answered; an unavailable window took no decision.
func (r decisionRow) rate() string {
	total := r.Granted + r.Refused
	if total == 0 {
		return "-"
	}
	return strconv.Itoa((r.Granted*100+total/2)/total) + " %"
}

// commandOf returns the first argument that is neither a flag nor a flag's value.
// ponytail: a flag without "=" is taken to carry a value; a boolean flag before the command hides the command.
func commandOf(args []string) string {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case strings.HasPrefix(a, "-") && !strings.Contains(a, "="):
			i++
		case !strings.HasPrefix(a, "-"):
			return a
		}
	}
	return "?"
}

// decisionReport joins the decisions of the journal to the start of their command, from since on. It returns the rows
// sorted by tool and command, and the number of lines it could not read.
func decisionReport(r io.Reader, since time.Time) ([]decisionRow, int, error) {
	starts := map[string]entry{}
	var decisions []entry
	skipped := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			skipped++ // counted and reported: one torn line must not hide the rest of the journal
			continue
		}
		switch e.Event {
		case "debut":
			starts[e.ID] = e
		case "decision":
			decisions = append(decisions, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, skipped, fmt.Errorf("%w: %w", ErrJournalUnreachable, err)
	}
	rows := map[[2]string]*decisionRow{}
	for _, d := range decisions {
		s, ok := starts[d.ID]
		if !ok {
			continue
		}
		if at, err := time.Parse(time.RFC3339, s.Time); err != nil || at.Before(since) {
			continue
		}
		k := [2]string{s.Tool, commandOf(s.Args)}
		row := rows[k]
		if row == nil {
			row = &decisionRow{Tool: k[0], Command: k[1]}
			rows[k] = row
		}
		switch d.Decision {
		case "accordee":
			row.Granted++
		case "refusee":
			row.Refused++
		default:
			row.Unavailable++
		}
	}
	out := make([]decisionRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b decisionRow) int {
		return strings.Compare(a.Tool+" "+a.Command, b.Tool+" "+b.Command)
	})
	return out, skipped, nil
}

// cmdReport writes the decisions taken in the windows over a period, from the journal.
func cmdReport(out io.Writer, args []string) int {
	days := 30
	switch {
	case len(args) == 2 && args[0] == "--days":
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 || n > 3650 {
			fmt.Fprintln(os.Stderr, prefix, ErrInvalidReportPeriod)
			fmt.Fprintln(os.Stderr, usageReport)
			return codeUsage
		}
		days = n
	case len(args) != 0:
		fmt.Fprintln(os.Stderr, usageReport)
		return codeUsage
	}
	journal := journalPath()
	f, err := os.Open(journal)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, fmt.Errorf("%w: %w", ErrJournalUnreachable, err))
		return 1
	}
	defer f.Close()
	rows, skipped, err := decisionReport(f, time.Now().AddDate(0, 0, -days))
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	fmt.Fprintf(out, "Decisions taken in the windows, last %d days (%s)\n\n", days, journal)
	fmt.Fprintf(out, "%-11s %-12s %8s %8s %12s %9s\n", "TOOL", "COMMAND", "GRANTED", "REFUSED", "UNANSWERED", "ACCEPTED")
	for _, r := range rows {
		fmt.Fprintf(out, "%-11s %-12s %8d %8d %12d %9s\n", r.Tool, r.Command, r.Granted, r.Refused, r.Unavailable, r.rate())
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "No window over the period.")
	}
	fmt.Fprintln(out, "\nACCEPTED: granted over granted and refused. UNANSWERED: window not shown or delay elapsed, left out of the rate.")
	if skipped > 0 {
		fmt.Fprintf(out, "%d unreadable lines of the journal skipped.\n", skipped)
	}
	return 0
}
