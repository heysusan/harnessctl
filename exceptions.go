package main

// Exception registry of the sandbox: the folders outside the project that the user opened to the agent.
//
//	harnessctl allow <folder> --reason <text> [--days 1..30] [--project <name>]   opens a folder (confirmation)
//	harnessctl revoke <folder>                                                   closes a folder
//	harnessctl list [--json]                                                     exceptions in force
//	harnessctl import                                                            takes over the old Markdown registry (confirmation)
//
// One JSONL file (registryPath), one object per event: octroi, revocation, or archive for a line of the old Markdown
// registry. The format, French keys and values included, is the one nexus writes and openFolders reads. The state of a
// folder is its last event; a grant holds until its expiry date (30 days at most).

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrRegistryUnreadable     = errors.New("exception registry unreadable")
	ErrRegistryNotEmpty       = errors.New("the registry already holds events: import only fills an empty registry")
	ErrPathNotAFolder         = errors.New("the path is not an existing folder")
	ErrPathTooBroad           = errors.New("folder too broad: it is or contains the home folder")
	ErrPathSensitive          = errors.New("secrets folder: it is never opened to the agent")
	ErrPathInProject          = errors.New("folder already in the project: no exception is needed")
	ErrNoExceptionInForce     = errors.New("no exception in force for this folder")
	ErrInvalidDays            = errors.New("invalid duration: 1 to 30 days")
	ErrReasonRequired         = errors.New("--reason is required: the window shows it to the user")
	ErrLegacyRegistryNotFound = errors.New("old registry not found")
	ErrInvalidArgument        = errors.New("invalid argument")
)

const (
	maxDays       = 30
	prefix        = "harnessctl:"
	usageAllow    = "usage: harnessctl allow <folder> --reason <text> [--days 1..30] [--project <name>]"
	usageRevoke   = "usage: harnessctl revoke <folder>"
	usageList     = "usage: harnessctl list [--json]"
	usageImport   = "usage: harnessctl import"
	codeUsage     = 2
	codeRefused   = 3
	dateLayout    = "2006-01-02"
	windowTimeout = "300"
)

// exception is an event of the registry. Empty fields are left out.
type exception struct {
	ID        string `json:"id"`
	Event     string `json:"evenement"` // octroi, revocation or archive
	Time      string `json:"heure"`
	Project   string `json:"projet,omitempty"`
	Path      string `json:"chemin,omitempty"`
	Reason    string `json:"motif,omitempty"`
	GrantedBy string `json:"accordee_par,omitempty"`
	Expire    string `json:"expire,omitempty"` // YYYY-MM-DD: last day of validity
	Source    string `json:"source,omitempty"` // fenetre or import
	Text      string `json:"texte,omitempty"`  // archive: the line of the old registry
}

// sensitivePaths are secrets folders, relative to the home folder: no exception covers or contains them.
var sensitivePaths = []string{".kube", ".ssh", ".gnupg", ".config/nexus", ".config/harnessctl", ".local/share/keyrings", ".claude"}

// windowText shows text in a scrolling confirmation window. nil grants; an exit error with code 1 is a refusal.
var windowText = func(title, text string, scroll bool) error {
	cmd := exec.Command("zenity", "--text-info", "--title="+title, "--width=820", "--height=640",
		"--ok-label=Allow", "--cancel-label=Refuse", "--timeout="+windowTimeout)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// confirm opens the window and returns 0 when granted, codeRefused on a refusal, 1 when the window cannot open.
func confirm(title, text string) int {
	err := windowText(title, text, true)
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		fmt.Fprintln(os.Stderr, prefix, "refused in the window: nothing was written.")
		return codeRefused
	}
	fmt.Fprintln(os.Stderr, prefix, "the confirmation window did not open, nothing was written:", err)
	return 1
}

// readRegistry returns the events in file order; a missing file is an empty registry.
func readRegistry(path string) ([]exception, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRegistryUnreadable, err)
	}
	defer f.Close()
	var out []exception
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var e exception
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRegistryUnreadable, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRegistryUnreadable, err)
	}
	return out, nil
}

// inForce returns the grants that neither a revocation nor the date has ended, sorted by path.
func inForce(events []exception, today string) []exception {
	last := map[string]exception{}
	for _, e := range events {
		switch e.Event {
		case "octroi":
			last[e.Path] = e
		case "revocation":
			delete(last, e.Path)
		}
	}
	var out []exception
	for _, e := range last {
		if e.Expire >= today {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b exception) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// appendRegistry writes an event at the end of the file, created with mode 0600 in a 0700 folder.
func appendRegistry(path string, e exception) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// validateFolder rejects what no exception may cover: a non-folder, the home folder and its parents, the secrets
// folders (or a folder that contains one), and the project itself. path is absolute and resolved.
func validateFolder(path string, roots []string, home string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ErrPathNotAFolder
	}
	if under(home, path) {
		return ErrPathTooBroad
	}
	for _, s := range sensitivePaths {
		p := filepath.Join(home, s)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if under(path, p) || under(p, path) {
			return ErrPathSensitive
		}
	}
	for _, root := range roots {
		if r, err := filepath.EvalSymlinks(root); err == nil && under(path, r) {
			return ErrPathInProject
		}
	}
	return nil
}

type allowRequest struct {
	path, reason, project string
	days                  int
}

func parseAllow(args []string) (allowRequest, error) {
	d := allowRequest{days: maxDays}
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return d, ErrInvalidArgument
	}
	d.path = args[0]
	for i := 1; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--reason":
			d.reason = args[i+1]
		case "--project":
			d.project = args[i+1]
		case "--days":
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > maxDays {
				return d, ErrInvalidDays
			}
			d.days = n
		default:
			return d, ErrInvalidArgument
		}
	}
	if len(args)%2 == 0 {
		return d, ErrInvalidArgument
	}
	if strings.TrimSpace(d.reason) == "" {
		return d, ErrReasonRequired
	}
	return d, nil
}

func newID() string { return strconv.FormatInt(time.Now().UnixNano(), 16) }

func allowText(d allowRequest, path, cwd, expire string, existing *exception) string {
	var b strings.Builder
	b.WriteString("Open a folder outside the project to the agent\n\n")
	for _, l := range [][2]string{{"Folder", path}, {"Project", d.project}, {"Working folder", cwd},
		{"Expires", expire + " (" + strconv.Itoa(d.days) + " days at most)"}, {"Reason", d.reason}} {
		fmt.Fprintf(&b, "%-15s %s\n", l[0], l[1])
	}
	if existing != nil {
		fmt.Fprintf(&b, "\nAn exception already covers this folder until %s: it is renewed.\n", existing.Expire)
	}
	b.WriteString("\nThe agent can read, write and run in this folder and its subfolders until that date.\n")
	b.WriteString("The exception goes into the registry; remove it with \"harnessctl revoke\".\n")
	return b.String()
}

// cmdAllow opens a folder after confirmation.
func cmdAllow(args []string) int {
	d, err := parseAllow(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		fmt.Fprintln(os.Stderr, usageAllow)
		return codeUsage
	}
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	path, err := resolve(d.path, cwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, "cannot resolve the folder, check the path:", d.path, err)
		return 1
	}
	roots := projectRoots(cwd, home)
	if err := validateFolder(path, roots, home); err != nil {
		fmt.Fprintln(os.Stderr, prefix, err, "("+path+")")
		return 1
	}
	if d.project == "" {
		d.project = filepath.Base(roots[0])
	}
	registry := registryPath()
	events, err := readRegistry(registry)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	now := time.Now()
	expire := now.AddDate(0, 0, d.days).Format(dateLayout)
	var existing *exception
	for _, e := range inForce(events, now.Format(dateLayout)) {
		if e.Path == path {
			existing = &e
		}
	}
	if code := confirm("harnessctl: open "+filepath.Base(path), allowText(d, path, cwd, expire, existing)); code != 0 {
		return code
	}
	e := exception{ID: newID(), Event: "octroi", Time: now.UTC().Format(time.RFC3339), Project: d.project, Path: path,
		Reason: d.reason, GrantedBy: "utilisateur (fenêtre)", Expire: expire, Source: "fenetre"}
	if err := appendRegistry(registry, e); err != nil {
		fmt.Fprintln(os.Stderr, prefix, "the registry could not be written, the folder stays closed:", err)
		return 1
	}
	fmt.Println(prefix, path, "open until", expire)
	return 0
}

// cmdRevoke closes a folder. It removes a right: no confirmation.
func cmdRevoke(args []string) int {
	return journaled(append([]string{"revoke"}, args...), identity{}, func(*session) int { return revoke(args) })
}

func revoke(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(os.Stderr, usageRevoke)
		return codeUsage
	}
	cwd, _ := os.Getwd()
	path, err := resolve(args[0], cwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, "cannot resolve the folder, check the path:", args[0], err)
		return 1
	}
	registry := registryPath()
	events, err := readRegistry(registry)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	now := time.Now()
	if !slices.ContainsFunc(inForce(events, now.Format(dateLayout)), func(e exception) bool { return e.Path == path }) {
		fmt.Fprintln(os.Stderr, prefix, ErrNoExceptionInForce, "("+path+")")
		return 1
	}
	e := exception{ID: newID(), Event: "revocation", Time: now.UTC().Format(time.RFC3339), Path: path,
		GrantedBy: "utilisateur (harnessctl revoke)", Source: "fenetre"}
	if err := appendRegistry(registry, e); err != nil {
		fmt.Fprintln(os.Stderr, prefix, "the registry could not be written, the folder stays open:", err)
		return 1
	}
	fmt.Println(prefix, path, "closed")
	return 0
}

// cmdList writes the exceptions in force, as text or as JSON (--json, one object per line).
func cmdList(out io.Writer, args []string) int {
	return journaled(append([]string{"list"}, args...), identity{}, func(*session) int { return list(out, args) })
}

func list(out io.Writer, args []string) int {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 1 || (len(args) == 1 && !asJSON) {
		fmt.Fprintln(os.Stderr, usageList)
		return codeUsage
	}
	events, err := readRegistry(registryPath())
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	}
	active := inForce(events, time.Now().Format(dateLayout))
	for _, e := range active {
		if asJSON {
			b, _ := json.Marshal(e)
			fmt.Fprintln(out, string(b))
		} else {
			fmt.Fprintf(out, "%s\texpires %s\t%s\t%s\n", e.Path, e.Expire, e.Project, e.Reason)
		}
	}
	if len(active) == 0 && !asJSON {
		fmt.Fprintln(out, "No exception in force.")
	}
	return 0
}

var (
	patternArchiveLine = regexp.MustCompile(`^- (\d{4}-\d{2}-\d{2})\b`)
	patternProject     = regexp.MustCompile(`projet ([^\s,(]+)`)
)

// importLegacy returns the events that take over the old registry: one archive per line of the Markdown, one grant per
// still valid line of the path list ("YYYY-MM-DD /path"). The archive text stays as it is.
func importLegacy(markdown, list, today string) []exception {
	var out []exception
	now := time.Now().UTC().Format(time.RFC3339)
	for _, l := range strings.Split(markdown, "\n") {
		if patternArchiveLine.FindStringSubmatch(l) == nil {
			continue
		}
		e := exception{ID: newID(), Event: "archive", Time: now, Source: "import", Text: strings.TrimPrefix(l, "- ")}
		if p := patternProject.FindStringSubmatch(l); p != nil {
			e.Project = p[1]
		}
		out = append(out, e)
	}
	for _, l := range strings.Split(list, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		parts := strings.Fields(l)
		// A malformed date compares as a string: "bad" would sort after any date.
		if len(parts) != 2 || !patternDate.MatchString(parts[0]) || !strings.HasPrefix(parts[1], "/") || parts[0] < today {
			continue
		}
		out = append(out, exception{ID: newID(), Event: "octroi", Time: now, Path: parts[1], Expire: parts[0],
			Reason: "repris de l'ancienne liste des chemins", GrantedBy: "utilisateur (ancien registre)", Source: "import"})
	}
	return out
}

// cmdImport takes over the old registry into an empty registry, after confirmation: the grant list restores rights.
func cmdImport(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, usageImport)
		return codeUsage
	}
	home, _ := os.UserHomeDir()
	md, errMd := os.ReadFile(filepath.Join(home, ".claude", "sandbox-exceptions.md"))
	list, errList := os.ReadFile(filepath.Join(home, ".claude", "sandbox-allow.txt"))
	if errMd != nil && errList != nil {
		fmt.Fprintln(os.Stderr, prefix, ErrLegacyRegistryNotFound)
		return 1
	}
	registry := registryPath()
	if events, err := readRegistry(registry); err != nil {
		fmt.Fprintln(os.Stderr, prefix, err)
		return 1
	} else if len(events) > 0 {
		fmt.Fprintln(os.Stderr, prefix, ErrRegistryNotEmpty)
		return 1
	}
	events := importLegacy(string(md), string(list), time.Now().Format(dateLayout))
	archives := 0
	var grants strings.Builder
	for _, e := range events {
		if e.Event == "archive" {
			archives++
		} else {
			fmt.Fprintf(&grants, "  %s (until %s)\n", e.Path, e.Expire)
		}
	}
	text := fmt.Sprintf("Take over the old exception registry\n\n%d history lines archived, without any right.\n\n"+
		"FOLDERS THIS IMPORT OPENS TO THE AGENT\n%s\nThe other lines of the list have expired and open nothing.\n", archives, grants.String())
	if code := confirm("harnessctl: import the old registry", text); code != 0 {
		return code
	}
	for _, e := range events {
		if err := appendRegistry(registry, e); err != nil {
			fmt.Fprintln(os.Stderr, prefix, "the registry could not be written, the import is incomplete:", err)
			return 1
		}
	}
	fmt.Println(prefix, len(events), "events imported into", registry)
	return 0
}
