package main

// harnessctl hook install sandbox [--remove]: writes the sandbox guard into ~/.claude/settings.json after the window,
// or takes it out (Decision 6). The nexus guard stays with nexusadm.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	usageHookInstall = "usage: harnessctl hook install sandbox [--remove]"
	settingsBackup   = ".avant-harnessctl"
	guardCommand     = "harnessctl hook sandbox"
	legacyGuard      = "hooks/sandbox-guard"
	guardMatcher     = "Bash|Read|Write|Edit|MultiEdit|NotebookEdit|Glob|Grep|EnterWorktree|Agent|Task"
)

var ErrSettingsUnreadable = errors.New("settings unreadable: the file is not a JSON object, fix it or move it away")

// field and object keep the key order of a JSON object: the settings are written back without being shuffled.
type field struct {
	key string
	val any
}
type object []field

func (o object) get(key string) any {
	for _, f := range o {
		if f.key == key {
			return f.val
		}
	}
	return nil
}

func (o object) set(key string, val any) object {
	for i, f := range o {
		if f.key == key {
			o[i].val = val
			return o
		}
	}
	return append(o, field{key, val})
}

func readJSON(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := t.(json.Delim)
	if !ok {
		return t, nil
	}
	if d == '[' {
		list := []any{}
		for dec.More() {
			v, err := readJSON(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	}
	o := object{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		v, err := readJSON(dec)
		if err != nil {
			return nil, err
		}
		o = append(o, field{key.(string), v})
	}
	_, err = dec.Token()
	return o, err
}

func writeJSON(b *strings.Builder, v any, indent string) {
	next := indent + "  "
	switch x := v.(type) {
	case object:
		if len(x) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, f := range x {
			b.WriteString(next)
			writeJSON(b, f.key, next)
			b.WriteString(": ")
			writeJSON(b, f.val, next)
			if i < len(x)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString(indent + "}")
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range x {
			b.WriteString(next)
			writeJSON(b, e, next)
			if i < len(x)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString(indent + "]")
	default: // string, json.Number, boolean, nil
		var s strings.Builder
		enc := json.NewEncoder(&s)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(x) // a value read by encoding/json always encodes
		b.WriteString(strings.TrimSuffix(s.String(), "\n"))
	}
}

// loadSettings reads a settings.json keeping its key order; a missing or empty file is an empty object.
func loadSettings(path string) (object, string, os.FileMode, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return object{}, "", 0o644, nil
	}
	if err != nil {
		return nil, "", 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", 0, err
	}
	if strings.TrimSpace(string(b)) == "" {
		return object{}, string(b), info.Mode().Perm(), nil
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	v, err := readJSON(dec)
	if err != nil {
		return nil, "", 0, fmt.Errorf("%w: %w", ErrSettingsUnreadable, err)
	}
	o, ok := v.(object)
	if !ok || dec.More() {
		return nil, "", 0, ErrSettingsUnreadable
	}
	return o, string(b), info.Mode().Perm(), nil
}

// commandsCiting splits the hooks of a PreToolUse block into those whose command cites one of the texts and the others.
func commandsCiting(block any, texts ...string) (cited []string, rest []any) {
	b, _ := block.(object)
	hooks, _ := b.get("hooks").([]any)
	for _, h := range hooks {
		ho, _ := h.(object)
		command, _ := ho.get("command").(string)
		if slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(command, t) }) {
			cited = append(cited, command)
		} else {
			rest = append(rest, h)
		}
	}
	return cited, rest
}

// reinstall takes the guard hooks (old Python script and current command) out of the settings and, unless remove,
// adds the current command. It returns the removed commands and the added one.
func reinstall(settings object, remove bool) (object, []string, string) {
	hooks, _ := settings.get("hooks").(object)
	blocks, _ := hooks.get("PreToolUse").([]any)
	command := guardCommand + " || exit 2"
	var kept []any
	var removed []string
	for _, block := range blocks {
		cited, rest := commandsCiting(block, legacyGuard, guardCommand)
		if len(cited) == 0 {
			kept = append(kept, block)
			continue
		}
		removed = append(removed, cited...)
		if len(rest) > 0 {
			kept = append(kept, block.(object).set("hooks", rest))
		}
	}
	added := ""
	if !remove {
		added = command
		kept = append(kept, object{{"matcher", guardMatcher}, {"hooks", []any{object{
			{"type", "command"}, {"command", command}, {"timeout", json.Number("10")}, {"statusMessage", "sandbox guard"}}}}})
	}
	if kept == nil {
		kept = []any{}
	}
	return settings.set("hooks", hooks.set("PreToolUse", kept)), removed, added
}

// cmdHookInstall runs the arguments that follow "hook install": 0 written or unchanged, 1 error, 2 usage, 3 refused,
// 4 window unavailable.
func cmdHookInstall(args []string) int {
	if len(args) == 0 || len(args) > 2 || args[0] != "sandbox" || (len(args) == 2 && args[1] != "--remove") {
		fmt.Fprintln(os.Stderr, usageHookInstall)
		return codeUsage
	}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".claude", "settings.json")
	remove := len(args) == 2
	settings, current, mode, err := loadSettings(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, prefix, path, err)
		return 1
	}
	settings, removed, added := reinstall(settings, remove)
	if (remove && len(removed) == 0) || (!remove && len(removed) == 1 && removed[0] == added) {
		fmt.Println(prefix, path, "unchanged")
		return 0
	}
	var b strings.Builder
	writeJSON(&b, settings, "")
	b.WriteString("\n")
	preview := "File: " + path + "\n"
	for _, r := range removed {
		preview += "\nPreToolUse hook removed:\n  " + r + "\n"
	}
	if added != "" {
		preview += "\nPreToolUse hook added (tools: " + guardMatcher + "):\n  " + added + "\n"
	}
	return journaled(append([]string{"hook", "install"}, args...), identity{Account: "harnessctl", Source: "fenetre"}, func(s *session) int {
		s.decision(zenityCode(windowText("harnessctl: hooks of "+filepath.Base(filepath.Dir(filepath.Dir(path))), preview, true)))
		if s.last != "accordee" {
			return s.refusal()
		}
		// The file has not moved since the preview: otherwise the window did not show what gets written.
		if now, _ := os.ReadFile(path); string(now) != current {
			fmt.Fprintln(os.Stderr, prefix, path, ErrFileChanged)
			return 1
		}
		if _, err := os.Stat(path + settingsBackup); errors.Is(err, os.ErrNotExist) && current != "" {
			if err := os.WriteFile(path+settingsBackup, []byte(current), mode); err != nil {
				fmt.Fprintln(os.Stderr, prefix, path+settingsBackup, err)
				return 1
			}
		}
		if err := writeAtomically(path, b.String(), mode); err != nil {
			fmt.Fprintln(os.Stderr, prefix, path, "not written:", err)
			return 1
		}
		fmt.Println(prefix, path, "changed")
		return 0
	})
}
