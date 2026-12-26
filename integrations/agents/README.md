# MuxGrove Agent Hook Integrations (Claude Code & Codex)

MuxGrove receives agent lifecycle events via CLI hooks (`muxgrove agent hook --provider <claude|codex>`).
Events update **status and conversation IDs only**. Hook payloads never authorize file deletion,
session switching, branch removal, or client switching.

## Verified event fields (whitelist)

Both Claude Code and Codex pass JSON on stdin with common fields `session_id`, `cwd`, `hook_event_name`.
Codex-specific extensions (`model`, `turn_id`) and fields below are read; everything else (`prompt`,
`last_assistant_message`, `message`, `tool_input`, `tool_response`) is **ignored and never persisted**:

- `source` (`SessionStart`), `turn_id` (ordering/dedup), `agent_id` / `agent_type` (subagent detection),
  `notification_type` (Claude `Notification`), `reason` (`SessionEnd`).

## Status mapping

| Event | Main-agent status | Notes |
|---|---|---|
| `SessionStart` | `idle` | Records exact `session_id` for resume |
| `UserPromptSubmit`, `PreToolUse`, `PostToolUse` | `working` | Updates `session_id` for main conversation |
| `Notification` (Claude), `PermissionRequest` (Codex) | `waiting` | Waiting for user permission/input |
| `Stop` (main) | `waiting` | Main turn finished, awaiting user input |
| `Interrupt` | `idle` | Main turn interrupted |
| `SessionEnd` | `stopped` | Keeps last `conversation_id` for exact resume |
| `SubagentStart` / `SubagentStop` or any event with `agent_id` | unchanged | Isolated: never overwrites main status/ID |
| Unknown event name | `unknown` | Explicitly degraded |

Additional guarantees:

- Events are keyed by `(workspace_id, socket, provider, role)` and matched against the **active DB binding**,
  **tmux `@muxgrove_generation`**, and **pane role binding**. Old generations, dead sessions, other sockets'
  panes and duplicate events (same event signature & timestamp) do not overwrite current state.
- Older timestamps (`event_at < stored`) are ignored as stale; identical-timestamp conflicting events
  become `unknown` rather than guessing order.
- Process liveness comes from tmux (`pane_dead`, session verification): when the pane/process is gone,
  status queries report `stopped`; missing hooks or stale records report `unknown`.

## Review & install (manual, user-authorized)

MuxGrove **never** writes to `~/.claude/settings.json`, `~/.codex/hooks.json` or any user dotfile automatically.
Print the proposed snippet with:

```bash
muxgrove agent hook-config --provider claude --json
muxgrove agent hook-config --provider codex --json
```

- **Claude Code**: merge `result.config.hooks` into `~/.claude/settings.json` (or project `.claude/settings.json`).
  The hook command is `muxgrove agent hook --provider claude` (no `--json`), which prints `{}` and exits 0.
- **Codex**: merge into `$CODEX_HOME/hooks.json` (default `~/.codex/hooks.json`). After saving, run `/hooks`
  inside Codex to **review and trust the hook hash**. Codex skips changed untrusted hooks until approved.
  MuxGrove emits `{}` JSON on stdout so Codex `Stop` / `SubagentStop` schemas are satisfied.

## Revoke

Remove only the `muxgrove agent hook` command entries from the settings file you edited (or remove their
matcher groups if they become empty). Existing conversations and SQLite status records remain intact;
no tmux or filesystem side effects occur.

## Conversation resume (R8)

- `muxgrove agent resume-options --workspace <id>` shows per-role options for **the selected socket only**:
  - process alive -> `reuse_process` (default; opening twice never restarts the agent)
  - process stopped + `conversation_id` recorded -> `exact_resume` and `new`
  - process stopped + no `conversation_id` -> **only `new`** (no silent `--continue`, no borrowing another pane's session)
- `muxgrove agent resume --workspace <id> --role <role> --mode exact` resumes `--resume <id>` (Claude) or
  `resume <id>` (Codex) with no task text. If the provider rejects the resume (e.g. deleted conversation),
  MuxGrove reports the failure with a `new` action and does not send any old task.
- `--mode new` starts a fresh conversation without `--continue`.
