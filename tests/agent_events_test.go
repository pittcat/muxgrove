package tests

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
	"muxgrove/internal/agent"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func sendHook(t *testing.T, env *support.Env, socket string, args []string, payload map[string]any) agent.EventOutcome {
	t.Helper()
	raw, _ := json.Marshal(payload)
	res, code, _ := env.RunCLI(t, append([]string{"hook"}, args...), support.CLIOptions{Socket: socket, Stdin: string(raw)})
	if code != 0 {
		t.Fatalf("hook failed code=%d err=%+v", code, res.Error)
	}
	b, _ := json.Marshal(res.Result)
	var out agent.EventOutcome
	json.Unmarshal(b, &out)
	return out
}

func setupTwoAgentWorkspace(t *testing.T, env *support.Env) (string, string) {
	t.Helper()
	repo := env.NewRepo("ev-proj")
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(`
default_template = "two"
[templates.two]
[[templates.two.windows]]
name = "agents"
[[templates.two.windows.panes]]
role = "claude"
command = ["sleep", "600"]
[[templates.two.windows.panes]]
role = "codex"
command = ["sleep", "600"]
[templates.two.windows.panes.split]
target = "claude"
direction = "right"
`), 0o644)
	wsID := workspaceIDByPath(t, env, repo)
	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--template", "two", "--background"}, support.CLIOptions{Socket: env.Socket1})
	if code != 0 {
		t.Fatalf("open two failed: %+v", r.Error)
	}
	o := openResult(t, r)
	return wsID, o.Panes["claude"]
}

func getAgentStatusItems(t *testing.T, env *support.Env, socket string, extra ...string) []map[string]any {
	t.Helper()
	args := append([]string{"agent", "status"}, extra...)
	r, code, _ := env.RunCLI(t, args, support.CLIOptions{Socket: socket})
	if code != 0 {
		t.Fatalf("agent status failed: %+v", r.Error)
	}
	b, _ := json.Marshal(r.Result)
	var res struct {
		Items []map[string]any `json:"items"`
	}
	json.Unmarshal(b, &res)
	return res.Items
}

func findStatusFor(items []map[string]any, socket, role string) map[string]any {
	for _, it := range items {
		if it["socket"] == socket && it["role"] == role {
			return it
		}
	}
	return nil
}

func TestAE3SubagentIsolationAndResumeOptions(t *testing.T) {
	env := support.NewEnv(t)
	wsID, _ := setupTwoAgentWorkspace(t, env)
	sock := env.Socket1

	out := sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1000"}, map[string]any{
		"session_id": "conv-A-111", "hook_event_name": "SessionStart", "source": "startup",
		"prompt": "TOP_SECRET_PROMPT_OMIT", "last_assistant_message": "SECRET_MSG_OMIT",
	})
	if !out.Accepted {
		t.Fatalf("main SessionStart not accepted: %+v", out)
	}
	sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1500"}, map[string]any{
		"session_id": "conv-A-111", "hook_event_name": "UserPromptSubmit", "prompt": "ANOTHER_SECRET_PROMPT",
	})

	// Subagent events must not overwrite main working status or conversation ID.
	sub := sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "2000"}, map[string]any{
		"session_id": "conv-A-111", "hook_event_name": "SubagentStop", "agent_id": "sub-99",
	})
	if sub.Accepted || !sub.IsSubagent {
		t.Fatalf("subagent stop treated as main event: %+v", sub)
	}
	sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "2100"}, map[string]any{
		"session_id": "subagent-conv-ID", "hook_event_name": "SubagentStart", "agent_id": "sub-99",
	})
	itClaude := findStatusFor(getAgentStatusItems(t, env, sock), sock, "claude")
	if itClaude == nil || itClaude["status"] != "working" || itClaude["conversation_id"] != "conv-A-111" {
		t.Fatalf("main status or conv ID clobbered by subagent: %+v", itClaude)
	}

	// Old generation event ignored.
	oldGen := sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--generation", "old-generation", "--event-time", "3000"}, map[string]any{
		"session_id": "conv-OTHER", "hook_event_name": "SessionStart",
	})
	if oldGen.Accepted || !oldGen.Ignored {
		t.Fatalf("old generation event accepted: %+v", oldGen)
	}

	// Duplicate and stale timestamps.
	dup := sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1500"}, map[string]any{
		"session_id": "conv-A-111", "hook_event_name": "UserPromptSubmit",
	})
	if dup.Outcome != "deduped" {
		t.Fatalf("expected deduped for duplicate event at same ts, got %+v", dup)
	}
	stale := sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "900"}, map[string]any{
		"session_id": "conv-A-111", "hook_event_name": "SessionStart",
	})
	if stale.Outcome != "stale_ignored" {
		t.Fatalf("expected stale_ignored for older ts, got %+v", stale)
	}

	// Stop main workspace sessions -> offline resume options (AE3 exact vs new).
	stopWorkspace(t, env, wsID, sock)
	rOpts, codeO, _ := env.RunCLI(t, []string{"agent", "resume-options", "--workspace", wsID}, support.CLIOptions{Socket: sock})
	if codeO != 0 {
		t.Fatalf("resume-options failed: %+v", rOpts.Error)
	}
	bo, _ := json.Marshal(rOpts.Result)
	var optRes struct {
		Options []agent.ResumeRoleOption `json:"options"`
	}
	json.Unmarshal(bo, &optRes)
	var clOpt, cxOpt *agent.ResumeRoleOption
	for i := range optRes.Options {
		if optRes.Options[i].Role == "claude" {
			clOpt = &optRes.Options[i]
		} else if optRes.Options[i].Role == "codex" {
			cxOpt = &optRes.Options[i]
		}
	}
	if clOpt == nil || !clOpt.CanExactResume || cxOpt == nil || cxOpt.CanExactResume {
		t.Fatalf("AE3 expected only claude CanExactResume: %+v", optRes.Options)
	}
	if clOpt.Options[0] != "exact_resume" || cxOpt.Options[0] != "new" {
		t.Fatalf("unexpected offline options: claude=%v codex=%v", clOpt.Options, cxOpt.Options)
	}

	// Secrets never stored in DB.
	dbBytes, _ := os.ReadFile(filepath.Join(env.StateDir, "muxgrove.db"))
	for _, secret := range []string{"TOP_SECRET_PROMPT_OMIT", "SECRET_MSG_OMIT", "ANOTHER_SECRET_PROMPT"} {
		if strings.Contains(string(dbBytes), secret) {
			t.Fatalf("secret payload field persisted in DB: %s", secret)
		}
	}
}

func TestTwoSocketsSameRoleResumeExactAndRejectedDeleted(t *testing.T) {
	env := support.NewEnv(t)
	binDir := filepath.Join(env.Root, "fakeclaude")
	os.MkdirAll(binDir, 0o755)
	clScript := binDir + "/claude"
	os.WriteFile(clScript, []byte(`#!/bin/sh
echo "$@" >> "$FAKE_CL_LOG"
for a in "$@"; do if [ "$a" = "deleted-conv" ]; then exit 2; fi; done
sleep 600
`), 0o755)
	logFile := filepath.Join(env.Root, "cl.log")
	extraEnv := []string{"FAKE_CL_LOG=" + logFile, "PATH=" + binDir + ":" + os.Getenv("PATH")}

	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(`
[templates.csleep]
[[templates.csleep.windows]]
name = "w"
[[templates.csleep.windows.panes]]
role = "claude"
command = ["sleep", "600"]
`), 0o644)

	repo := env.NewRepo("multi-sock-ev")
	wsID := workspaceIDByPath(t, env, repo)
	for _, sock := range []string{env.Socket1, env.Socket2} {
		rO, cO, _ := env.RunCLI(t, []string{"open", wsID, "--template", "csleep", "--background"}, support.CLIOptions{Socket: sock, ExtraEnv: extraEnv})
		if cO != 0 {
			t.Fatalf("open csleep on %s failed: %+v", sock, rO.Error)
		}
	}

	sendHook(t, env, env.Socket1, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1000"}, map[string]any{
		"session_id": "conv-socket1", "hook_event_name": "SessionStart",
	})
	sendHook(t, env, env.Socket2, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1000"}, map[string]any{
		"session_id": "conv-socket2", "hook_event_name": "SessionStart",
	})

	// Cross-socket isolation in resume options.
	for i, want := range []string{"conv-socket1", "conv-socket2"} {
		sock := []string{env.Socket1, env.Socket2}[i]
		ro, code, _ := env.RunCLI(t, []string{"agent", "resume-options", "--workspace", wsID, "--socket", sock}, support.CLIOptions{Socket: sock, ExtraEnv: extraEnv})
		if code != 0 {
			t.Fatalf("resume-options code %d", code)
		}
		b, _ := json.Marshal(ro.Result)
		var rr struct {
			Options []agent.ResumeRoleOption `json:"options"`
		}
		json.Unmarshal(b, &rr)
		found := false
		for _, o := range rr.Options {
			if o.Role == "claude" {
				found = true
				if o.ConversationID != want {
					t.Fatalf("socket %s leaked other socket conversation: got %s want %s", sock, o.ConversationID, want)
				}
			}
		}
		if !found {
			t.Fatalf("no claude resume option for socket %s", sock)
		}
	}

	// Process alive -> resume reuses process, pane_pid unchanged.
	paneBefore := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "%0", "#{pane_id}"))
	// Find claude pane via role option rather than assuming %0:
	panesOut := env.MustTmux(env.Socket1, "list-panes", "-a", "-F", "#{pane_id}\t#{@muxgrove_role}\t#{session_id}")
	sessionsOut := env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}\t#{@muxgrove_workspace}")
	sessForWS := ""
	for _, l := range strings.Split(sessionsOut, "\n") {
		if strings.HasSuffix(l, "\t"+wsID) {
			sessForWS = strings.TrimSuffix(l, "\t"+wsID)
		}
	}
	for _, l := range strings.Split(panesOut, "\n") {
		f := strings.Split(l, "\t")
		if len(f) == 3 && f[2] == sessForWS && f[1] == "claude" {
			paneBefore = f[0]
		}
	}
	pidBefore := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", paneBefore, "#{pane_pid}"))
	rrAlive, codeA, _ := env.RunCLI(t, []string{"agent", "resume", "--workspace", wsID, "--role", "claude", "--mode", "exact"}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	if codeA != 0 {
		t.Fatalf("resume on live pane failed: %+v", rrAlive.Error)
	}
	pidAfter := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", paneBefore, "#{pane_pid}"))
	if pidBefore != pidAfter {
		t.Fatalf("live process restarted on resume: %s -> %s", pidBefore, pidAfter)
	}

	// Stop socket1 session -> offline resume exact runs --resume conv-socket1 without task.
	stopWorkspace(t, env, wsID, env.Socket1)
	os.Remove(logFile)
	rrEx, codeEx, _ := env.RunCLI(t, []string{"agent", "resume", "--workspace", wsID, "--role", "claude", "--mode", "exact", "--bin", clScript}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	if codeEx != 0 || !rrEx.OK {
		t.Fatalf("offline exact resume failed code=%d err=%+v", codeEx, rrEx.Error)
	}
	lb, _ := os.ReadFile(logFile)
	logStr := string(lb)
	if !strings.Contains(logStr, "--resume conv-socket1") {
		t.Fatalf("expected --resume conv-socket1 args, got %q", logStr)
	}

	// Missing conversation ID exact resume -> conflict with new option, no task passed.
	rrMiss, codeM, _ := env.RunCLI(t, []string{"agent", "resume", "--workspace", wsID, "--role", "codex", "--mode", "exact"}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	if codeM != cli.ExitConflict || rrMiss.OK {
		t.Fatalf("expected conflict for exact resume missing ID, got %d env=%+v", codeM, rrMiss.Error)
	}

	// Rejected deleted conversation: set conversation_id to deleted-conv, exact resume rejected with new option & no task text.
	db, err := sql.Open("sqlite", filepath.Join(env.StateDir, "muxgrove.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE conversations SET conversation_id = 'deleted-conv' WHERE workspace_id = ? AND socket = ? AND role = 'claude'`, wsID, env.Socket1)
	if err != nil {
		t.Fatal(err)
	}
	// First ensure session is alive (previous resume started claude in pane).
	env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	os.Remove(logFile)
	rrDel, codeDel, _ := env.RunCLI(t, []string{"agent", "resume", "--workspace", wsID, "--role", "claude", "--mode", "exact", "--force", "--bin", clScript}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	if codeDel != cli.ExitConflict || rrDel.OK {
		t.Fatalf("deleted conversation resume should fail conflict, got code=%d env=%+v", codeDel, rrDel)
	}
	lb2, _ := os.ReadFile(logFile)
	if strings.Contains(string(lb2), "conv-socket1\n--task") || strings.Contains(string(lb2), "deleted-conv") && strings.Contains(string(lb2), "task") {
		t.Fatalf("unexpected task text passed on rejected resume: %q", string(lb2))
	}
	bd, _ := json.Marshal(rrDel.Result)
	if !strings.Contains(string(bd), `"new"`) {
		t.Fatalf("expected new conversation option after rejected resume, got %s", string(bd))
	}

	// Explicit new mode starts fresh without --continue or task.
	os.Remove(logFile)
	rrNew, codeNew, _ := env.RunCLI(t, []string{"agent", "resume", "--workspace", wsID, "--role", "claude", "--mode", "new", "--force", "--bin", clScript}, support.CLIOptions{Socket: env.Socket1, ExtraEnv: extraEnv})
	if codeNew != 0 {
		t.Fatalf("new resume failed: %+v", rrNew.Error)
	}
	lb3, _ := os.ReadFile(logFile)
	if strings.Contains(string(lb3), "--continue") || strings.Contains(string(lb3), "--resume") {
		t.Fatalf("new mode used continue/resume flags: %q", string(lb3))
	}
}

func TestStatusUnknownExpiredStoppedAndWaitingListFocus(t *testing.T) {
	env := support.NewEnv(t)
	wsID, claudePane := setupTwoAgentWorkspace(t, env)
	sock := env.Socket1

	// No hooks yet -> unknown for both roles.
	items := getAgentStatusItems(t, env, sock)
	it := findStatusFor(items, sock, "claude")
	if it == nil || it["status"] != "unknown" {
		t.Fatalf("expected unknown without hooks, got %+v", it)
	}

	// Working -> not in waiting list.
	sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "1000"}, map[string]any{
		"session_id": "conv-wait", "hook_event_name": "UserPromptSubmit",
	})
	rW, _, _ := env.RunCLI(t, []string{"agent", "waiting"}, support.CLIOptions{Socket: sock})
	bw, _ := json.Marshal(rW.Result)
	if strings.Contains(string(bw), `"role":"claude"`) {
		t.Fatalf("working agent appeared in waiting list: %s", bw)
	}

	// Notification -> waiting, appears in waiting list and list --waiting.
	sendHook(t, env, sock, []string{"--provider", "claude", "--workspace", wsID, "--role", "claude", "--event-time", "2000"}, map[string]any{
		"session_id": "conv-wait", "hook_event_name": "Notification", "notification_type": "idle_prompt",
	})
	rW2, _, _ := env.RunCLI(t, []string{"agent", "waiting"}, support.CLIOptions{Socket: sock})
	bw2, _ := json.Marshal(rW2.Result)
	var waitRes struct {
		Items []map[string]any `json:"items"`
	}
	json.Unmarshal(bw2, &waitRes)
	foundW := false
	for _, w := range waitRes.Items {
		if w["role"] == "claude" && w["socket"] == sock && w["pane_id"] != "" {
			foundW = true
		}
	}
	if !foundW {
		t.Fatalf("waiting agent missing from agent waiting: %+v", waitRes.Items)
	}

	// Expired data -> unknown with small stale-after.
	expItems := getAgentStatusItems(t, env, sock, "--stale-after", "1")
	// Event at 2000 ms (1970) is already older than 1s vs wall clock -> unknown.
	if got := findStatusFor(expItems, sock, "claude")["status"]; got != "unknown" {
		t.Fatalf("expected unknown for stale/expired event, got %v", got)
	}

	// Focus waiting role with attached client.
	env.MustTmux(sock, "new-session", "-d", "-s", "anchor-ev", "sleep 600")
	cc := env.NewControlClient(sock, "anchor-ev")
	_, codeF, _ := env.RunCLI(t, []string{"focus", wsID, "--role", "claude", "--client", cc.Name}, support.CLIOptions{Socket: sock})
	if codeF != 0 {
		t.Fatalf("focus waiting role failed code=%d", codeF)
	}
	_, focusedPane := support.ClientSessionPane(env, sock, cc.Name)
	if focusedPane != claudePane {
		t.Fatalf("focused pane %s, want claude pane %s", focusedPane, claudePane)
	}

	// Process exit -> stopped (kill pane; remaining codex pane keeps session alive).
	env.MustTmux(sock, "kill-pane", "-t", claudePane)
	itemsAfter := getAgentStatusItems(t, env, sock)
	if got := findStatusFor(itemsAfter, sock, "claude")["status"]; got != "stopped" {
		t.Fatalf("expected stopped after pane exit, got %v", got)
	}
}
