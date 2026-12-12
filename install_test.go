package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// harnessctl hook install: cases copied from the TestHookInstall* of hook_test.go in nexus/cmd/nexusctl, limited to
// the sandbox guard (Decision 6). answer and refusal (exceptions_test.go) replace the window; captureStderr is in
// journal_test.go.

const existingSettings = `{
  "model": "opus",
  "hooks": {
    "PostToolUse": [],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "python3 ~/.claude/hooks/sandbox-guard.py",
            "timeout": 10
          }
        ]
      },
      {
        "matcher": "Write",
        "hooks": [
          {
            "type": "command",
            "command": "other <tool> & co"
          }
        ]
      }
    ]
  },
  "env": {
    "B": "1",
    "A": "2"
  }
}
`

func TestHookInstallReplacesThePythonGuardAndKeepsTheRest(t *testing.T) {
	_, home := editProject(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	writeFile(t, settings, existingSettings)
	preview := answer(t, nil)
	if code := cmdHookInstall([]string{"sandbox"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	after := readFile(t, settings)
	for _, s := range []string{`"command": "harnessctl hook sandbox || exit 2"`, `"command": "other <tool> & co"`, `"model": "opus"`, `"PostToolUse": []`, "EnterWorktree"} {
		if !strings.Contains(after, s) {
			t.Errorf("missing from the settings: %s\n%s", s, after)
		}
	}
	if n := strings.Count(after, "harnessctl hook sandbox || exit 2"); n != 1 {
		t.Errorf("the guard is written %d times:\n%s", n, after)
	}
	if strings.Contains(after, "sandbox-guard.py") {
		t.Errorf("the Python guard is still written:\n%s", after)
	}
	// The key order of the file is kept.
	if strings.Index(after, `"model"`) > strings.Index(after, `"hooks"`) || strings.Index(after, `"B"`) > strings.Index(after, `"A"`) {
		t.Errorf("key order lost:\n%s", after)
	}
	if !strings.Contains(*preview, "harnessctl hook sandbox") || !strings.Contains(*preview, "sandbox-guard.py") {
		t.Errorf("the window does not show the change: %q", *preview)
	}
	if _, err := os.Stat(settings + ".avant-harnessctl"); err != nil || readFile(t, settings+".avant-harnessctl") != existingSettings {
		t.Error("the previous version is not kept next to the file")
	}
	// A second install changes nothing and opens no window.
	*preview = ""
	if code := cmdHookInstall([]string{"sandbox"}); code != 0 || *preview != "" || readFile(t, settings) != after {
		t.Errorf("second install: code %d, window %q", code, *preview)
	}
	// --remove takes the guard out and keeps the other hook.
	if code := cmdHookInstall([]string{"sandbox", "--remove"}); code != 0 {
		t.Fatalf("remove: code %d", code)
	}
	if end := readFile(t, settings); strings.Contains(end, "hook sandbox") || !strings.Contains(end, "other <tool> & co") {
		t.Errorf("remove:\n%s", end)
	}
}

func TestHookInstallWithoutSettingsCreatesTheFile(t *testing.T) {
	_, home := editProject(t)
	answer(t, nil)
	if code := cmdHookInstall([]string{"sandbox"}); code != 0 {
		t.Fatalf("code %d", code)
	}
	var d struct {
		Hooks struct {
			Pre []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
					Timeout int    `json:"timeout"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	path := filepath.Join(home, ".claude", "settings.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("settings not written: %v", err)
	}
	must(t, json.Unmarshal([]byte(readFile(t, path)), &d))
	if len(d.Hooks.Pre) != 1 || len(d.Hooks.Pre[0].Hooks) != 1 || d.Hooks.Pre[0].Hooks[0].Command != "harnessctl hook sandbox || exit 2" ||
		d.Hooks.Pre[0].Hooks[0].Timeout != 10 || !strings.Contains(d.Hooks.Pre[0].Matcher, "EnterWorktree") {
		t.Errorf("%+v", d)
	}
}

func TestHookInstallRefusedOrUnreadableWritesNothing(t *testing.T) {
	_, home := editProject(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	writeFile(t, settings, existingSettings)
	answer(t, refusal(t))
	if code := cmdHookInstall([]string{"sandbox"}); code != codeRefused || readFile(t, settings) != existingSettings {
		t.Errorf("refused in the window: code %d", code)
	}
	writeFile(t, settings, "[1, 2]")
	answer(t, nil)
	if code := cmdHookInstall([]string{"sandbox"}); code != 1 || readFile(t, settings) != "[1, 2]" {
		t.Errorf("unreadable settings: code %d", code)
	}
}

func TestHookInstallNexusExitsWithUsageAndNoWindow(t *testing.T) {
	_, home := editProject(t)
	preview := answer(t, nil)
	for _, args := range [][]string{{"nexus"}, {"nexus", "--remove"}} {
		code := -1
		stderr := captureStderr(t, func() { code = cmdHookInstall(args) })
		if code != codeUsage {
			t.Errorf("%v: code %d, want %d", args, code, codeUsage)
		}
		if !strings.Contains(stderr, "usage: harnessctl hook install sandbox") {
			t.Errorf("%v: usage not shown on the standard error: %q", args, stderr)
		}
	}
	if *preview != "" {
		t.Errorf("a window opened: %q", *preview)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Errorf("settings written: %v", err)
	}
}
