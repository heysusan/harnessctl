# Changelog

## v0.1.0

First published version. `harnessctl` was until now a mode of the nexus binary of `heysusan/susan-dev`; it becomes a standalone Go module, `github.com/heysusan/harnessctl`, with no dependency outside the standard library.

### Commands

- `harnessctl hook sandbox`: the account guard, a `PreToolUse` hook that returns `deny` for a path outside the project roots, a worktree under `.claude/worktrees/`, a write by a read-only sub-agent, and a write to a file of the harness.
- `harnessctl hook install sandbox [--remove]`: registers or removes the guard in `~/.claude/settings.json`.
- `harnessctl allow`, `revoke`, `list [--json]` and `import`: the registry of exceptions.
- `harnessctl edit`: changes a file of the harness after a confirmation window.
- `harnessctl report [--days N]`: summary of the window decisions.
- `harnessctl version`: the version set at build time.
- `make install`: tests, builds, tries the built guard, keeps the replaced binary as `.harnessctl.previous`, then installs.

### Harness lists

- Built-in list, `harness.txt`, embedded in the binary, with generic entries only: `~/.claude/rules/`, `~/.claude/skills/`, `~/.claude/hooks/`, `~/.claude/commands/`, `~/.claude/CLAUDE.md`, `~/.claude/settings.json`, `~/.claude/settings.local.json`, `CLAUDE.md`, `.claude/`, `**/AGENTS.md`.
- Project list, `<root>/.claude/harness.txt`, added for each project root. Entries that start with `~/` or `/`, or contain `..`, are ignored.

### Changes from the version built into nexus

- Messages, usage and window texts are in English. The registry and journal formats are unchanged, French keys included.
- The registry path is set by `HARNESSCTL_REGISTRY`. `HARNESSCTL_REGISTRE` is no longer read: rename it in your environment.
- The window journal is `journal.jsonl` in the folder of the registry (`~/.config/harnessctl/` by default), or `HARNESSCTL_JOURNAL`. The shared nexus journal is no longer written, and `report` does not show the windows recorded there.
- The rule against direct writes to the harness moves into the account guard: it applies to every session that runs `harnessctl hook sandbox`, not only to projects that register the nexus guard.
- The project roots add the top of the working tree of the current folder, and no longer depend on where the binary is installed: `edit` in a worktree changes the file of that worktree.
- `hook install` registers the account guard only. `hook install nexus` exits with code 2 and the usage; the nexus guard is registered by `nexusadm hook install nexus`.
- Project-specific entries leave the built-in list and go into the project list of their repository.
