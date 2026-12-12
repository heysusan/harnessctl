#!/bin/sh
# Plays the scenarios of make install in a copy of harnessctl/ and temporary PREFIX folders. Exits with code 1 at the
# first scenario that fails.
#   sh harnessctl/test-install.sh
set -u
src=$(cd "$(dirname "$0")" && pwd)
w=$(mktemp -d)
trap 'rm -rf "$w"' EXIT
cp -R "$src/." "$w/src"

fail() {
	echo "test-install: $1" >&2
	[ -f "$w/log" ] && cat "$w/log" >&2
	exit 1
}

# install <prefix> [make arguments...]: runs make install in the copy, output in $w/log.
install() {
	p=$1
	shift
	make -C "$w/src" install PREFIX="$p" "$@" >"$w/log" 2>&1
}

# Scenario 1: install to an absent PREFIX.
p="$w/p1"
install "$p" || fail "install to an absent PREFIX exited with a non-zero code"
[ "$(ls -A "$p")" = harnessctl ] || fail "PREFIX holds something else than harnessctl: $(ls -A "$p")"
[ -f "$p/harnessctl" ] && [ -x "$p/harnessctl" ] && [ ! -L "$p/harnessctl" ] ||
	fail "harnessctl is not an executable file"

# Scenario 2: failed trial. The trialfail tag makes the temporary file of the trial exit 0 without output.
p="$w/p2"
mkdir "$p"
printf 'known harnessctl\n' >"$p/harnessctl"
cp "$p/harnessctl" "$w/known"
cat >"$w/src/trialfail.go" <<'EOF'
//go:build trialfail

package main

import (
	"os"
	"path/filepath"
	"strings"
)

func init() {
	if strings.HasPrefix(filepath.Base(os.Args[0]), ".harnessctl.") {
		os.Exit(0)
	}
}
EOF
(GOFLAGS=-tags=trialfail && export GOFLAGS && install "$p") && fail "install with a failing trial exited with code 0"
grep -q 'failed the trial run' "$w/log" || fail "the error output does not say the trial failed"
cmp -s "$p/harnessctl" "$w/known" || fail "the failed install changed harnessctl"
left=$(ls -A "$p" | grep '^\.harnessctl\.' | grep -vx '\.harnessctl\.previous')
[ -z "$left" ] || fail "the failed install left $left"
rm "$w/src/trialfail.go"

# Scenario 3: previous copy. harnessctl is first a link to a witness file, then the binary of the first install.
p="$w/p3"
mkdir "$p"
printf 'witness\n' >"$w/target"
cp "$w/target" "$w/target.orig"
ln -s "$w/target" "$p/harnessctl"
install "$p" VERSION=trial-a || fail "first install over a link exited with a non-zero code"
[ -L "$p/.harnessctl.previous" ] && [ "$(readlink "$p/.harnessctl.previous")" = "$w/target" ] ||
	fail ".harnessctl.previous is not the link to the witness file"
cmp -s "$w/target" "$w/target.orig" || fail "the first install changed the witness file"
cp "$p/harnessctl" "$w/trial-a"
install "$p" VERSION=trial-b || fail "second install exited with a non-zero code"
[ ! -L "$p/.harnessctl.previous" ] || fail ".harnessctl.previous is still a link after the second install"
cmp -s "$p/.harnessctl.previous" "$w/trial-a" || fail ".harnessctl.previous is not the binary of the first install"
cmp -s "$w/target" "$w/target.orig" || fail "the second install changed the witness file"

echo "test-install: 3 scenarios passed"
