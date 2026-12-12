package main

import (
	"bytes"
	"strings"
	"testing"
)

// Command dispatch of main.go: version and unknown commands (slice 2.5.1, Decision 2 and the Version line of design.md).

func TestVersionPrintsDevByDefault(t *testing.T) {
	var out bytes.Buffer
	stderr := captureStderr(t, func() {
		if code := run([]string{"version"}, strings.NewReader(""), &out); code != 0 {
			t.Errorf("code %d, want 0", code)
		}
	})
	if got := strings.TrimSpace(out.String()); got != "dev" {
		t.Errorf("stdout %q, want %q", got, "dev")
	}
	if stderr != "" {
		t.Errorf("stderr %q, want nothing", stderr)
	}
}

func TestUnknownCommandExitsTwoWithUsageOnStderr(t *testing.T) {
	for _, args := range [][]string{nil, {"frobnicate"}, {"hook"}, {"hook", "nexus"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out bytes.Buffer
			stderr := captureStderr(t, func() {
				if code := run(args, strings.NewReader(""), &out); code != 2 {
					t.Errorf("code %d, want 2", code)
				}
			})
			if !strings.Contains(stderr, "usage: harnessctl") {
				t.Errorf("stderr %q, want the usage", stderr)
			}
			if out.Len() != 0 {
				t.Errorf("stdout %q, want nothing", out.String())
			}
		})
	}
}
