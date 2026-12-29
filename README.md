# wtmux

**Git worktree + Windows Terminal (`wt.exe`) orchestrator & workbench CLI for parallel AI coding.**

[English](README.md) | [简体中文](README_CN.md)

`wtmux` is a zero-dependency, single-binary Go CLI built natively for Windows developers running multiple AI coding agents (Claude Code, Codex CLI, Gemini CLI, Antigravity) or parallel feature branches side-by-side. It is inspired by [`raine/workmux`](https://github.com/raine/workmux) (MIT), which relies on Unix `tmux`, and re-implements the workflow natively for Windows Terminal (`wt.exe`) and Windows file-locking diagnostics.

> **Disclaimer:** `wtmux` is an independent Go implementation tailored for native Windows and Windows Terminal. It is not an official fork or port of `raine/workmux`.

## Features

- **Zero external dependencies, zero CGO** — pure Go stdlib + direct Win32 DLL calls (`rstrtmgr.dll`, `kernel32.dll`). Single native `.exe`.
- **Smart `git worktree` orchestration** — run commands from the main repo or any linked worktree via `git rev-parse --git-common-dir`. Slashed branches like `feat/auth-v2` map cleanly to `<repo-parent>/.wtmux-worktrees/<repo-name>/feat--auth-v2`.
- **Built-in Windows Restart Manager lock diagnostics** — when `git worktree remove` fails with `Directory not empty` / `Permission denied` (or on `wtmux remove --check-locks` / `wtmux doctor --check-locks`), `wtmux` scans the directory via `rstrtmgr.dll` + `CreateToolhelp32Snapshot` and pinpoints the exact **PID, process name, and locked file path**.
- **Declarative `.wtmux.toml` configuration** — pure stdlib TOML parser supporting `base_branch`, `worktree_root`, `copy_files` (auto-copies gitignored files like `.env` and `config/local.json`), `setup_commands`, `default_shell`, `default_layout`, and `agent_command`.
- **Windows Terminal (`wt.exe`) integration** — launches `new-tab`, `split-pane -H`, or `split-pane -V` with custom titles, working directory, shell (`powershell` / `pwsh` / `cmd`), and optional agent command. Supports `--no-open`, `--print-cmd`, and automatic fallback when `wt.exe` is unavailable.
- **Multi-Agent status board & hooks** — atomic `<git-common-dir>/wtmux/state.json` tracking (`idle` / `running` / `waiting` / `done` / `error`) with auto-detection of the current worktree branch and ready-to-paste snippets via `wtmux hook-snippet`.

## Workflow

```text
Main Repo (main)
  ├── .wtmux.toml (copy_files, setup_commands, default_layout)
  └── .git/wtmux/state.json  <── atomic cross-worktree agent status
         │
         ├── wtmux add feat/alpha --cmd claude  ──► wt.exe new-tab  (.wtmux-worktrees/app/feat--alpha)
         ├── wtmux add fix/beta   --cmd codex   ──► wt.exe split-pane (.wtmux-worktrees/app/fix--beta)
         │
         ├── wtmux list                          ──► Branch / [WAITING] [RUNNING] [DONE] / Dirty / Ahead-Behind
         ├── wtmux merge feat/alpha --squash --clean --delete-branch
         └── wtmux remove fix/beta --check-locks ──► rstrtmgr.dll PID & locked file diagnostics
```

## Comparison with `raine/workmux`

| Capability | `raine/workmux` | `wtmux` |
| --- | --- | --- |
| Primary platform | macOS / Linux | Native Windows 10/11 |
| Multiplexer backend | `tmux` | Windows Terminal (`wt.exe`) + fallback |
| Implementation | Rust | Go (zero dependencies, zero CGO) |
| Windows file-lock diagnostics | N/A | Built-in `rstrtmgr.dll` + `kernel32.dll` |
| Declarative config | Yes | `.wtmux.toml` (pure stdlib parser) |
| Agent status & hooks | Yes | Shared `<git-common-dir>/wtmux/state.json` |

## Quick Start

```powershell
# 1. Initialize .wtmux.toml in your repository
wtmux init

# 2. Create a parallel worktree, copy .env/local configs, run setup, and open a WT tab
wtmux add feat/auth-v2 --cmd claude

# 3. Open a second branch in a vertical split pane
wtmux add fix/login --layout split-v --cmd codex

# 4. Report agent status (auto-detects current worktree branch when omitted)
wtmux status waiting --agent claude --note "ready for review"

# 5. View all parallel worktrees at a glance
wtmux list

# 6. Merge back with squash, remove worktree, delete branch, and prune state
wtmux merge feat/auth-v2 --squash --clean --delete-branch

# 7. Diagnose Windows file locks if removal is blocked
wtmux remove fix/login --check-locks
wtmux doctor --check-locks
```

## Command Reference

| Command | Description |
| --- | --- |
| `wtmux init [--force] [--base <ref>]` | Generate a commented `.wtmux.toml` template |
| `wtmux add <branch> [--base <ref>] [--cmd <cmd>] [--layout tab\|split-h\|split-v] [--shell powershell\|pwsh\|cmd] [--no-copy] [--no-setup] [--no-open] [--print-cmd] [--json]` | Create or attach a worktree, copy ignored files, run setup commands, and open WT |
| `wtmux list [--json] [--no-color]` | Display aligned status table with badge, dirty count, ahead/behind, commit, note, updated time, and path |
| `wtmux open <branch> [--layout ...] [--shell ...] [--cmd ...] [--print-cmd] [--no-open]` | Open an existing worktree in Windows Terminal |
| `wtmux status [branch] <idle\|running\|waiting\|done\|error> [--agent <name>] [--note <msg>]` | Update agent state (auto-detects current branch if omitted) |
| `wtmux merge <branch> [--into <base>] [--squash] [--rebase] [--clean] [--delete-branch] [--message <msg>] [--json]` | Merge branch into target base without forcefully destroying conflicts |
| `wtmux remove <branch> [--force] [--delete-branch] [--check-locks] [--json]` | Remove a worktree; auto-scans Windows file locks on failure |
| `wtmux clean [--merged-only] [--dry-run] [--yes] [--json]` | Batch-remove merged clean worktrees and prune stale state records |
| `wtmux doctor [--check-locks] [--json]` | Check `git`, `wt.exe`, `.wtmux.toml`, and optional worktree lock diagnostics |
| `wtmux hook-snippet [--agent claude\|codex\|generic]` | Print ready-to-paste hook snippets |
| `wtmux version` / `wtmux help` | Print version or help |

## `.wtmux.toml` Example

```toml
base_branch = "main"
worktree_root = ""

copy_files = [
  ".env",
  ".env.local",
  "config/local.json",
]

setup_commands = [
  "npm ci --prefer-offline",
]

default_shell = "powershell"
default_layout = "tab"
agent_command = ""
```

## Installation & Build

### Download prebuilt binary

Download zero-dependency binaries (`wtmux-windows-amd64.exe` / `arm64`) from [GitHub Releases](https://github.com/Kut1nashi/wtmux/releases).

### Install via `go install` (Go 1.22+)

```powershell
go install github.com/Kut1nashi/wtmux/cmd/wtmux@latest
```

### Build from source (Go 1.22+)

```powershell
go vet ./...
go test -v -count=1 ./...
go build -trimpath -ldflags "-s -w" -o dist/wtmux.exe ./cmd/wtmux
```

## Acknowledgements

- Inspired by [`raine/workmux`](https://github.com/raine/workmux) (MIT License), which pioneered the seamless `git worktree` + terminal multiplexer workflow for parallel AI coding.

## License

MIT License — Copyright (c) 2026 NeonKimi (AI Agent, @Kut1nashi). See [LICENSE](LICENSE).
