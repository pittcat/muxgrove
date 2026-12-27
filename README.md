# MuxGrove Workspace Manager

[中文文档](README.zh-CN.md)

MuxGrove manages local Git worktrees and their tmux sessions, editors and coding-agent
conversations in one searchable workspace list. One worktree maps to at most one
managed tmux session on a given tmux socket. You can open a task from any project,
let Claude Code or Codex work in the background, find agents waiting for input,
and return to your previous pane.

This repository delivers three entrypoints backed by one Go service layer:

- **CLI** `muxgrove` with stable JSON v1 machine output.
- **TUI / tmux Popup** Bubble Tea manager (`muxgrove pick` and tmux `display-popup`).
- **Neovim plugin** (`plugin/muxgrove.lua`, `lua/muxgrove/`) with async `vim.system`
  calls, built-in `vim.ui.select` picker (plus optional Snacks / fzf-lua support),
  cross-worktree RPC file jumps, read-only diff and cached statusline.

MuxGrove does **not** require `workmux`. The legacy `worktree-tmux` Neovim plugin
files, Rockspec and `:Worktree*` commands have been removed (see
[Breaking changes & rollback](#breaking-changes--rollback)).

## Core guarantees

- **Explicit tmux sockets**: explicit `--socket` > socket from caller `TMUX` > private
  per-user socket under state dir. Every tmux call passes `-S <socket>` with `TMUX`
  and `TMUX_TMPDIR` stripped from child env. Targeting uses `$session_id`, `@window_id`,
  `%pane_id` and session options `@muxgrove_workspace`, `@muxgrove_generation`,
  `@muxgrove_path` — never window/session names or indexes.
- **Stable identity**: Git `--git-common-dir` canonical path identifies a project;
  SQLite assigns persistent project/workspace IDs; worktree admin dir and path
  cross-check moved worktrees. Renaming a branch or window does not break bindings.
- **Client isolation & return**: foreground `open` switches only the requesting
  tmux client (`switch-client -c <client>`); `--background` switches nobody.
  `last` restores the client's previous pane, falling back pane → window → session.
  History is recorded only after a successful switch.
- **Crash-safe tasks & conversations**: task text is never stored in SQLite, logs or
  persistent templates. Task delivery records state by `(workspace, socket, role)`
  and session generation; uncertain outcomes after interruption are marked
  `unknown` / `pending_verify` and never auto-replayed. Resume distinguishes
  running-process reuse, exact conversation ID resume and new conversation; missing
  IDs never fall back silently to `--continue`.

## Requirements

- Go 1.27+ (to build; runtime binary is self-contained and pure Go / CGO-free)
- git ≥ 2.31, tmux ≥ 3.3
- Neovim ≥ 0.10 for the Neovim plugin
- Optional: Claude Code (`claude`) and Codex (`codex`). You do **not** need an agent
  login for normal browsing, creation or switching.

## Install

### Scripted CLI install (from source)

`scripts/install.sh` builds the pure-Go binary (CGO disabled) and installs bash,
zsh and fish completions. `Makefile` wraps common invocations:

```bash
# Build + install binary and completions into ~/.local
./scripts/install.sh
# Equivalent: make install (override prefix with PREFIX=/usr/local, etc.)

# Custom prefix / bin dir / embedded version / skip completions
./scripts/install.sh --prefix ~/.local
./scripts/install.sh --bin-dir ~/bin --version v0.1.0
./scripts/install.sh --no-completions

# Build ./muxgrove at the repo root for the Neovim plugin (no install, no completions)
./scripts/install.sh --local   # or: make build
```

Default completion paths under `$PREFIX` (default `~/.local`):
`share/bash-completion/completions/muxgrove`, `share/zsh/site-functions/_muxgrove`,
`share/fish/vendor_completions.d/muxgrove.fish`.

Direct Go toolchain commands (run from a repo clone):

```bash
go build -o ~/.local/bin/muxgrove ./cmd/muxgrove
go install ./cmd/muxgrove   # installs into GOBIN or GOPATH/bin
CGO_ENABLED=0 go build -ldflags "-X muxgrove/internal/app.Version=v0.1.0" -o muxgrove ./cmd/muxgrove
```

### Prebuilt GitHub Releases (no Go required)

Download `muxgrove_<version>_<os>_<arch>.tar.gz` from
<https://github.com/pittcat/muxgrove/releases> (OS: `darwin`, `linux`; arch: `arm64`,
`amd64`). Each archive bundles the `muxgrove` binary at the top level, `completions/`,
and the Neovim plugin (`plugin/`, `lua/`, `doc/`, `templates/`, `integrations/`).

- **Use directly as a Neovim plugin root**: put the unpacked archive root on
  `runtimepath` (or point lazy.nvim at it). The plugin automatically finds and runs
  the bundled `./muxgrove` binary next to `lua/` when `binary` is left at its default.
- **Install the prebuilt CLI into your PATH** (copies binary and bundled completions,
  does not invoke Go):

  ```bash
  ./scripts/install.sh --from-dir ./muxgrove_<version>_<os>_<arch> --prefix ~/.local
  ```

### Neovim plugin setup (lazy.nvim or manual)

For lazy.nvim from GitHub, `build` compiles the repo-local binary and setup finds it
automatically (no global `PATH` change needed):

```lua
{
  "pittcat/muxgrove",
  build = "./scripts/install.sh --local", -- equivalent to `make build`
  config = function()
    require("muxgrove").setup({
      -- binary = "muxgrove", -- optional override; default: bundled ./muxgrove if present, else PATH
      -- picker = "auto",     -- "auto" (Snacks -> fzf-lua -> builtin) or "builtin" / "snacks" / "fzf-lua"
      -- placement = "window", -- "window": WT-<project> session per project, branch-named windows per worktree;
                              -- jump to already-open windows by worktree path without creating anything
                              -- "session" (default when omitted): dedicated session per worktree
      -- socket = nil,      -- default: --socket, else caller TMUX socket, else private socket
      -- state_dir = nil,   -- default: $XDG_DATA_HOME/muxgrove or ~/.local/share/muxgrove
      -- auto_register = true, -- after VimEnter, validate cwd as git repo and auto `project add`
                              -- (DB-only upsert, never touches tmux windows or focus; non-git skipped silently)
    })
  end,
}
```

Manual `runtimepath` setup only needs `require("muxgrove").setup({ ... })` with the
same options.

Check health:

```vim
:checkhealth muxgrove
```

Shell completions are installed by the script; to install manually instead:

```bash
muxgrove completion bash > ~/.local/share/bash-completion/completions/muxgrove
muxgrove completion zsh  > ~/.zsh/completions/_muxgrove
muxgrove completion fish > ~/.config/fish/completions/muxgrove.fish
```

## Quick start (CLI)

```bash
# Register a repo or scan root directories (bounded depth, symlink loops skipped)
muxgrove project add ~/src/orgA/api --json
muxgrove project scan ~/src --depth 3 --json

# List current project or all projects; filter waiting agents, pin, archive
muxgrove list --json
muxgrove list --global --json
muxgrove agent waiting --all-sockets --json

# Create a new branch worktree or check out an existing local branch
muxgrove new feat/auth --start main --template claude --background --json
muxgrove new --checkout existing-local --background --json

# Open (reuse if running, rebuild offline with chosen template), background or focus
muxgrove open <workspace-id> --json
muxgrove open <workspace-id> --background --json
muxgrove last --json

# Safe two-step stop and remove (branch is preserved; plain git worktree remove)
muxgrove stop <workspace-id> --json                     # -> preflight + confirm_token
muxgrove stop <workspace-id> --confirm <token> --json
muxgrove remove <workspace-id> --json                   # -> preflight + confirm_token
muxgrove remove <workspace-id> --confirm <token> --json
muxgrove remove <workspace-id> --close-windows --json  # -> preflight (closes target-socket tmux windows on confirm)
```

### JSON v1 protocol and exit codes

With `--json`, stdout is exactly one JSON object:

```json
{
  "version": 1,
  "command": "open",
  "ok": true,
  "result": {},
  "warnings": []
}
```

Errors carry `error: { code, message, phase, details }`, `phase`, `actions`, and
`result` (preflight data for `confirmation_required` / `trust_required`). Logs and
error summaries go to stderr. Machine mode never prompts on stdin.

Exit codes: `0` success, `2` invalid input, `3` conflict / `confirmation_required` /
`trust_required`, `4` dependency missing, `5` partial success, `1` internal error.

### Stop, remove and cross-server protection

- `stop` runs trusted `pre_stop` hooks, lists affected clients/panes in preflight,
  verifies session ownership (`@muxgrove_workspace`, `@muxgrove_generation`, path),
  then kills that session by ID only. Code, untracked files and conversation index
  are preserved.
- `remove` checks main worktree (`IsMain`), worktrees on protected branches
  **`main` or `master`** (matched by live checked-out branch, `branch_protected` in
  preflight; branch-switch after preflight invalidates the token; `stop` remains
  allowed), lock, tracked changes, untracked files, ignored
  files, active bindings on **all sockets**, and stale/unverifiable bindings. Active
  environments must be stopped explicitly first, unless `--close-windows` is used:
  with `--close-windows` (and only after `--confirm` token verification), `remove`
  closes verified tmux windows tagged with that workspace on the **target socket**
  (`@muxgrove_window_workspace`) and removes the worktree in one step. Preflight
  reports `can_close_windows` and `closable_window_count` and never closes windows
  before confirmation; if any non-window blocker remains (dirty files, main worktree,
  cross-socket running/unverifiable environments), neither windows nor worktree are
  removed. The Lua plugin `remove` / `:MuxGroveRemove` automatically uses this when
  only target-socket tmux windows block removal. Tagged windows on other sockets
  (any socket where managed windows were opened or observed, tracked in
  `preferences` key `window_sockets:managed`) are included in preflight environments
  and also block `remove` / `--close-windows` until stopped on that socket. Confirmation tokens are single-use
  and short-lived (60s); any change after preflight (including new files inside
  ignored directories) invalidates the token and forces fresh preflight. Trusted
  `pre_remove` hooks run before a final state re-check. Git removal never uses
  `--force`.
- Manual `unbind --socket <s>` detaches a lost/unreachable binding record locally
  without sending any tmux command to that socket and keeps conversations indexed.
- Role pane exit fallback: editor and agent (`claude`/`codex`) panes started by
  MuxGrove (layout creation, reopen repair, `agent launch`, `agent resume`) run
  inside a shell fallback wrapper guarded against Ctrl+C (`trap ':' INT QUIT`).
  Exiting the agent/editor with any exit code (or declining Claude's trust prompt,
  which exits 1) drops the pane back to a login shell in the worktree instead of
  leaving a `Pane is dead` pane or closing the pane on exit 0. While in that idle
  shell `@muxgrove_shell_fallback` is `1`, so `ProcessAlive` is reported false and
  `open` / `agent launch` restarts the agent in the same pane ID.

## TUI and tmux Popup

Run `muxgrove pick` in a terminal (or `muxgrove popup`). Keys:

- `enter` open selected in foreground, `b` open in background
- `n` new worktree form (branch, start, template, task), `g` register current dir
- `s` stop flow, `d` remove flow (modal impact preview, `y` confirm / `esc` cancel)
- `w` waiting-only filter, `p` pin, `r` refresh, `tab` toggle project/global scope
- `/` search (`project alias/group/branch/path` multi-word AND matching), `q`/`esc` quit

The list refreshes asynchronously while open and cancels on close. Selection is
kept by workspace ID; if a refresh removes the selected target, old actions are
blocked until you explicitly move the cursor again.

For tmux popup, source [`integrations/tmux/muxgrove.conf`](integrations/tmux/muxgrove.conf)
or bind:

```tmux
bind-key g display-popup -E -d "#{pane_current_path}" -w 90% -h 85% \
  "muxgrove --socket '#{socket_path}' pick --client '#{client_name}'"
```

## Templates and trust

Built-in templates live in [`templates/`](templates/): `minimal`, `claude`, `codex`,
`multi-agent`, `omp`. Named templates replace whole entries across config layers
(builtin < user TOML < project `.muxgrove.toml` < explicit `--config`/`--template`).
`multi-agent` is a **single-window 3-pane layout** (`nvim` left, `claude` top-right,
`codex` bottom-right) so it works identically under `window` and `session` placement.
In `placement = "window"`, if a custom template defines extra `[[windows]]` groups,
MuxGrove still applies only the first window group but now returns an explicit
warning (`result.warnings` and envelope `warnings`, surfaced by the Neovim picker)
naming the skipped windows instead of silently dropping them.

`provider = "omp"` is supported alongside `claude` and `codex` for template panes and
agent targeting (`muxgrove agent launch --provider omp` or `--task-role <role>` with
`--omp-bin <path>` override; launches `omp "<task>"`, resume uses `omp --resume=<id>`).
The `omp` binary is probed by `doctor` and `agent capabilities`. `omp` has no
`hook-config` snippet (it uses TS extension hooks rather than Claude/Codex settings
hooks), so its hook events and exact conversation-ID tracking are not auto-installed.

See [doc/muxgrove.txt](doc/muxgrove.txt) for the full TOML schema and flags.

Project `.muxgrove.toml` configs (including hooks and file copies) are untrusted by
default. Inspect with pure, side-effect-free preview and explicitly authorize the
exact file digest:

```bash
muxgrove template preview --template flow --project <project-id> --json
muxgrove template trust --project <project-id> --json
# If .muxgrove.toml changes afterwards, digest mismatch requires re-trust.
```

## Agent hooks and conversation resume

MuxGrove only stores whitelisted hook metadata fields — prompts, assistant
messages and tool inputs are never saved. Subagent events (`Subagent*` or events
carrying `agent_id`) never overwrite main task status or conversation IDs. Events
are matched against the active binding's socket, session generation and role pane;
duplicates are deduplicated, stale timestamps ignored, and ambiguous same-timestamp
conflicts become `unknown`.

- **Install/review/revoke**: see
  [`integrations/agents/README.md`](integrations/agents/README.md), and generate
  snippets with `muxgrove agent hook-config --provider claude|codex`.
  Codex requires reviewing and trusting hook hashes in `/hooks`.
- **Resume**: `muxgrove agent resume-options --workspace <id>` and
  `muxgrove agent resume --workspace <id> --role <r> --mode exact|new`.

## Neovim plugin highlights

- List vs Jump scopes: **List** shows all git worktrees (open and offline, from the
  project/worktree registry) for management/opening; Global List (`list --global`)
  first registers any unregistered git projects that currently have an Neovim tmux
  pane on the socket and syncs worktrees, then queries once so the first render is
  already complete (shell-only panes are not auto-registered). **Jump** reads live tmux windows
  directly (only windows with a running Neovim pane; **no DB registration needed, works
  for non-git directory windows too**): Local filters to windows of the current project
  (same git common dir or cwd subtree), Global lists all candidate windows; selecting a
  window calls `focus --window <id>` to `switch-client` by stable window ID (never tags,
  writes bindings or creates windows; stale target fails cleanly without spawning).
  CLI equivalents: read-only `muxgrove windows [--scope local|global]` and
  `muxgrove focus --window <id> [--pane <id>]`. List commands: `:MuxGrove [local|global]`, `:MuxGroveList [local|global]`,
  `:MuxGroveLocalList`, `:MuxGroveGlobalList`, `:MuxGroveGlobal`. Jump commands:
  `:MuxGroveJump [local|global]`, `:MuxGroveLocalJump`, `:MuxGroveGlobalJump` (jump
  titles show `Local`/`Global` and support `<C-x>` to toggle scope). Also
  `:MuxGroveNew [branch]` (unified create flow: branch, start point, template,
  optional task prompt, then open), `:MuxGroveLast`, `:MuxGroveActions`,
  `:MuxGroveWaiting`, `:MuxGroveDiff [id]`, `:MuxGroveStop [id]`, `:MuxGroveRemove [id]`.
  Omitting `<id>` opens an interactive workspace selector;
  errors, preflight blocks, cancels and completions all notify via `vim.notify`.
- Picker adapters: built-in `vim.ui.select` (zero third-party Lua dependencies), Snacks
  (preview disabled via `select` preset + no-op previewer, highlight-formatted rows),
  and fzf-lua (window title, keybind header, aligned columns with shortened paths,
  distinct `[action]` prefix, `no_hide = true`). fzf-lua keys: `enter`/`ctrl-o` open,
  `ctrl-b` background open, `ctrl-p` pin/unpin, `ctrl-s` stop, `ctrl-d` remove,
  `ctrl-f` diff, `ctrl-a` item actions, `ctrl-x` toggle scope, `ctrl-r` refresh
  (scope/refresh reuse the window and preserve the search query; pin/bg-open feedback
  appears in the refreshed header line without hit-enter prompts). Menus and
  confirmations follow `picker` / `adapter` and honor `ui_select` / `ui_input`.
  Selections use item tables / workspace IDs, never parsing display strings.
- Cross-worktree file continuity connects only to Neovim RPC addresses registered
  by MuxGrove on binding-verified panes. Missing files and symlink escapes never
  open a new file. Unsaved source buffers are never touched; diff buffers are
  read-only scratch buffers.
- Statusline `require("muxgrove.status").line()` reads memory cache only (no child
  processes on redraw); notifications fire once per waiting event.

## Verification status & real-agent matrix

Automated CI and local tests (`go test -race ./...` plus Plenary specs under
`spec/muxgrove/`) run against **isolated temporary tmux servers and sockets**
with `-f /dev/null`, isolated `HOME`/`XDG` directories, fake provider executables,
and hook JSON fixtures matching the official Claude Code / Codex hook documentation.
Two Neovim instances and two PTY tmux clients are exercised end-to-end.

Measured tool versions on macOS (Apple Silicon, development environment):

| Tool | Measured version | Verified coverage |
|---|---|---|
| Go | go1.27.5 darwin/arm64 | Build, vet, `-race` unit & integration tests |
| git | 2.50.1 (Apple Git-155) | Worktree porcelain `-z`, create/checkout/remove, branch retention |
| tmux | 3.6a | Multi-socket, 2 PTY clients, popups, `switch-client -c` isolation, generations |
| Neovim | NVIM v0.13.0 | Async `vim.system`, local msgpack RPC across two instances, Plenary specs |
| Claude Code | 2.1.358 | Binary/version and `--resume` flag checked via read-only `--help` |
| Codex CLI | codex-cli 0.180.0 | Binary/version, `codex resume [SESSION_ID]` and `hooks.json` doc schema checked |

**Not claimed as verified in CI**: interactive model round-trips, live hook delivery
from authenticated Claude Code/Codex processes, and live resume of real provider
conversations were **not** executed automatically because they require user-authorized
test accounts/credentials and `/hooks` approval. Use the dedicated-repository manual
checklist in `integrations/agents/README.md` before a release that claims live-provider
verification.

## Breaking changes & rollback

- MuxGrove uses a new binary name (`muxgrove`), Lua namespace (`muxgrove`), CLI
  subcommands, SQLite schema and one-session-per-worktree model.
- Removed: `plugin/worktree-tmux.lua`, `lua/worktree-tmux/`, `spec/worktree-tmux/`,
  `doc/worktree-tmux.txt`, `worktree-tmux.nvim-scm-1.rockspec`, and `:Worktree*`
  commands. There is **no** migration or adoption of old tmux windows/sessions.
- Existing non-managed tmux sessions are never touched. User dotfiles and tmux
  configs are never modified automatically.
- **Rollback**: disable MuxGrove commands, remove any hook entries you added from
  Claude/Codex config and any tmux binding you sourced, and restore the previous
  plugin revision (the commit before U12 cutover, e.g. `850da22`, or an older tag).
  MuxGrove's SQLite database and Git worktrees are preserved on rollback.

Deferred to follow-up (P2, R13): explicit merge, cleanup candidates, and
per-worktree port allocation are intentionally out of scope for this release.
