# harnessctl

`harnessctl` confines Claude Code to the folder of the current project. It runs as a `PreToolUse` hook, the account guard, and returns a `deny` decision for any tool call that reaches a path outside the project roots, under your home folder or a data mount point. It also keeps the registry of exceptions (folders outside the project that you open for 30 days at most) and changes the files of the harness (the rules, skills, hooks and settings that configure Claude Code) only after you accept the change in a confirmation window.

The code of `harnessctl` lives in the `harnessctl/` folder of `heysusan/susan-dev`; `heysusan/harnessctl` is a read-only mirror of it. Open issues and pull requests on `heysusan/susan-dev`.

## Requirements

- Linux.
- Go, at the version of `go.mod`, to build and install.
- git: the guard reads the project roots from the repository of the current folder.
- zenity, for the confirmation windows of `allow`, `revoke`, `import`, `edit` and `hook install`. Without it, these commands write nothing and exit with code 1 or 4. The guard itself opens no window.

## Install

To build, try and install the binary as `~/.local/bin/harnessctl`, run from this folder:

```sh
make install
```

`make install` runs `go vet` and `go test`, builds into a temporary file of the destination folder, then tries that file as a guard: a `Read` of `go.mod` in this folder must pass, and a `Read` of `$HOME/.harnessctl-trial` must receive `deny`. When the trial fails, make prints `make: the built harnessctl failed the trial run; the installed one is unchanged.`, removes the temporary file and exits with a non-zero code. When it succeeds, make prints `harnessctl <version> installed to <path>`, keeps the replaced binary or link as `.harnessctl.previous` when it differs, and renames the new file over `harnessctl` in a single step.

To install in another folder, set `PREFIX`:

```sh
make install PREFIX=/usr/local/bin
```

The other targets: `make build` builds `./harnessctl`, `make test` runs `go vet` and `go test`, `make uninstall` removes `$(PREFIX)/harnessctl`.

The folder of `PREFIX` must be in the `PATH` of your Claude Code sessions: the hook calls `harnessctl` by its bare name.

### Register the account guard

To register the guard in `~/.claude/settings.json`, run:

```sh
harnessctl hook install sandbox
```

A window shows the change; once you accept it, the file holds this `PreToolUse` entry, next to your other hooks:

```json
{
  "matcher": "Bash|Read|Write|Edit|MultiEdit|NotebookEdit|Glob|Grep|EnterWorktree|Agent|Task",
  "hooks": [
    {
      "type": "command",
      "command": "harnessctl hook sandbox || exit 2",
      "timeout": 10,
      "statusMessage": "sandbox guard"
    }
  ]
}
```

`|| exit 2` turns any failure of the guard into a blocked tool call. The first write saves the previous file as `~/.claude/settings.json.avant-harnessctl`. When the line is already there, the command prints `unchanged` and opens no window. `harnessctl hook install sandbox --remove` takes the entry out.

You can also add the entry by hand. Claude Code reads its hooks when a session starts: open a new session to use the guard.

### Roll back

If a newly installed guard blocks your sessions, run from a terminal, without `harnessctl`:

```sh
mv -fT ~/.local/bin/.harnessctl.previous ~/.local/bin/harnessctl
```

This restores the binary or link that the last `make install` replaced. Replace `~/.local/bin` with your `PREFIX` if you set one.

## Commands

| Command | Effect | Window |
|---|---|---|
| `harnessctl hook sandbox` | Reads a tool call as JSON on standard input, writes a `deny` decision or nothing, exits with code 0. | no |
| `harnessctl hook install sandbox [--remove]` | Registers or removes the account guard in `~/.claude/settings.json`. | yes |
| `harnessctl allow <folder> --reason <text> [--days 1..30] [--project <name>]` | Opens a folder outside the project for `--days` days, 30 by default. | yes |
| `harnessctl revoke <folder>` | Closes a folder opened by `allow`. | yes |
| `harnessctl list [--json]` | Prints the exceptions in force, one per line. | no |
| `harnessctl import` | Fills an empty registry from the old Markdown registry `~/.claude/sandbox-exceptions.md`. | yes |
| `harnessctl edit <path> --old <text> --new <text> [--replace-all] [--reason <text>]` | Replaces `--old` with `--new` in a file of the harness. | yes |
| `harnessctl report [--days N]` | Summarises the decisions of the windows of the last `N` days (30 by default, 1 to 3650), per command: granted, refused, no answer. | no |
| `harnessctl version` | Prints the version set at build time, `dev` for a plain `go build`. | no |

Exit codes: 0 success, 1 error, 2 usage (printed on standard error), 3 refused in the window, 4 window unavailable.

### `hook sandbox`

The guard returns `deny` for:

- a path outside the project roots, under the home folder or under `/mnt`, `/media`, `/srv`, `/opt`, `/data` or `/root`, unless an exception in force covers it. `~/.claude` and paths under `/tmp/claude-` pass. For `Bash`, the guard reads the paths cited in the command text: absolute paths, paths that start with `~`, `$HOME` or `${HOME}`, targets of `cd` and `pushd`, and relative paths that climb with `..` outside heredoc bodies;
- a worktree created under `.claude/worktrees/`: `EnterWorktree` with a `name` or without a `path`, `Agent` or `Task` with `isolation: "worktree"`, and a `git worktree add` that targets `.claude/worktrees`;
- a `Bash` command that writes, launched by a read-only sub-agent (`Explore`, `Plan`, `claude-code-guide`);
- a write to a file of the harness: `Write`, `Edit`, `MultiEdit` and `NotebookEdit`, and a `Bash` command that writes it by redirection, by a program that writes its arguments, or by in-place editing. The message points to `harnessctl edit`. The arguments of `harnessctl` itself do not count as a write.

Each `deny` adds a line to `sandbox-audit.log`, and so does each use of an exception.

The project roots are `CLAUDE_PROJECT_DIR`, the top of the working tree of the current folder (`git rev-parse --show-toplevel`) and the main repository of that folder (parent of `git rev-parse --git-common-dir`), or the current folder outside a repository.

### `allow`

`allow` does not open the home folder, a folder that contains it, a folder already in the project, or a secrets folder of the home folder: `.kube`, `.ssh`, `.gnupg`, `.config/nexus`, `.config/harnessctl`, `.local/share/keyrings`, `.claude`. `--reason` is required: the window shows it.

### `edit`

`edit` resolves the path from the current folder, against the project roots. A path outside the harness exits with code 1 and opens no window. In a worktree, `harnessctl edit CLAUDE.md ...` changes the `CLAUDE.md` of that worktree. `--old ""` on a missing file creates it. A value `@file` reads the text from a file of the project; `@@` starts a text with `@`. After you accept the window, `edit` writes the file by an atomic rename.

## Harness lists

The harness is the union of two lists in the same format.

- The built-in list, [`harness.txt`](harness.txt), embedded in the binary: `~/.claude/rules/`, `~/.claude/skills/`, `~/.claude/hooks/`, `~/.claude/commands/`, `~/.claude/CLAUDE.md`, `~/.claude/settings.json`, `~/.claude/settings.local.json`, `CLAUDE.md`, `.claude/` and `**/AGENTS.md`.
- The project list, `<root>/.claude/harness.txt`, read for each project root when it exists. It is under `.claude/`, so in the built-in list: you change it with `harnessctl edit`.

Format:

- one entry per line; `#` starts a comment;
- `~/` is the home folder; any other entry is relative to the project root;
- a trailing `/` is a folder and everything in it; without it, a file;
- `**/NAME` is a file of that name in any folder under the root.

An entry of the project list that starts with `~/` or `/`, or that contains `..`, is ignored: a project protects its own files only. An unreadable project list makes `edit` exit with code 1, and the guard returns `deny` for the call, with a message that names the file.

Example of `<root>/.claude/harness.txt`:

```
# Files of this project that change only through harnessctl edit.
openspec/config.yaml
.agents/
```

## Files

| File | Default path | Content |
|---|---|---|
| Registry | `~/.config/harnessctl/exceptions.jsonl` | Exceptions, one JSON object per event. |
| Audit log | `sandbox-audit.log`, in the folder of the registry | One line per `deny` and per use of an exception. |
| Journal | `journal.jsonl`, in the folder of the registry | Sessions and window decisions, read by `report`. |

These paths do not depend on where the binary is installed.

### Registry format

Each line of `exceptions.jsonl` is an event. The keys and values are in French; they stay compatible with registries written before v0.1.0.

| Key | Value |
|---|---|
| `id` | Event identifier. |
| `evenement` | `octroi` (grant), `revocation` or `archive` (a line of the old Markdown registry). |
| `heure` | Time of the event, RFC 3339, UTC. |
| `projet` | Project name given by `--project`, optional. |
| `chemin` | Absolute path of the folder. |
| `motif` | Reason given by `--reason`. |
| `accordee_par` | Who granted or revoked it. |
| `expire` | Last day of validity, `YYYY-MM-DD`, at most 30 days after the grant. |
| `source` | `fenetre` (window) or `import`. |
| `texte` | For `archive`, the line of the old registry. |

The state of a folder is its last event. A folder is open while its last event is an `octroi` whose `expire` date has not passed. An unreadable registry opens nothing.

```json
{"id":"7f3c...","evenement":"octroi","heure":"2026-12-12T09:30:00Z","projet":"demo","chemin":"/home/you/data/demo","motif":"read the fixtures","accordee_par":"...","expire":"2027-01-11","source":"fenetre"}
```

### Audit log format

One line per event, fields separated by tabs: local time, kind (`DENIED`, `DENIED-WORKTREE`, `DENIED-READONLY`, `exception-used`), current folder, tool, path, detail.

## Environment variables

| Variable | Effect |
|---|---|
| `HARNESSCTL_REGISTRY` | Path of the registry. Its folder also holds `sandbox-audit.log` and, unless `HARNESSCTL_JOURNAL` is set, `journal.jsonl`. |
| `XDG_CONFIG_HOME` | Without `HARNESSCTL_REGISTRY`, the registry is `$XDG_CONFIG_HOME/harnessctl/exceptions.jsonl`. |
| `HARNESSCTL_JOURNAL` | Path of the window journal. |
| `CLAUDE_PROJECT_DIR` | First project root. Claude Code sets it for hooks. |

## License

Apache License 2.0, see [LICENSE](LICENSE).
