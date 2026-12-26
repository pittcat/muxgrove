package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func writeWindowTestTemplate(t *testing.T, env *support.Env) {
	t.Helper()
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	cfg := `
default_template = "wtest"
[templates.wtest]
[[templates.wtest.windows]]
name = "dev"
[[templates.wtest.windows.panes]]
role = "editor"
command = ["sleep", "600"]
focus = true
[[templates.wtest.windows.panes]]
role = "helper"
command = ["sleep", "600"]
[templates.wtest.windows.panes.split]
target = "editor"
direction = "right"
size = 40
`
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644)
}

func countSessionWindows(env *support.Env, sessID string) int {
	out := env.MustTmux(env.Socket1, "list-windows", "-t", sessID, "-F", "#{window_id}")
	return len(strings.Split(strings.TrimSpace(out), "\n"))
}

func countTmuxSessions(env *support.Env) int {
	out := strings.TrimSpace(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"))
	if out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}

func TestWindowPlacementJumpReusesExistingWindowAndLast(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("space-vim")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	wsID := workspaceIDByPath(t, env, repo)

	// Pre-existing unmanaged hub session: window space-vim in repo cwd, window other elsewhere.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "hub", "-n", "space-vim", "-c", repo, "sleep 600")
	hostSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hub", "#{session_id}"))
	existingWin := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hub:space-vim", "#{window_id}"))
	env.MustTmux(env.Socket1, "split-window", "-t", existingWin, "-c", repo, "sleep 600")
	env.MustTmux(env.Socket1, "new-window", "-d", "-t", hostSess, "-n", "other", "-c", env.Root, "sleep 600")
	otherWin := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", hostSess+":other", "#{window_id}"))
	// Put an nvim role pane into space-vim window so target pane selection prefers it.
	editorPane := strings.TrimSpace(env.MustTmux(env.Socket1, "list-panes", "-t", existingWin, "-F", "#{pane_id}"))
	editorPane = strings.Split(strings.TrimSpace(editorPane), "\n")[0]
	env.MustTmux(env.Socket1, "set-option", "-p", "-t", editorPane, "@muxgrove_role", "editor")

	cc := env.NewControlClient(env.Socket1, hostSess)
	env.MustTmux(env.Socket1, "switch-client", "-c", cc.Name, "-t", otherWin)

	sessBefore := countTmuxSessions(env)
	winBefore := countSessionWindows(env, hostSess)

	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--client", cc.Name}, support.CLIOptions{WorkDir: repo})
	if code != 0 || !r.OK {
		t.Fatalf("window placement open failed: code=%d err=%+v", code, r.Error)
	}
	res := openResult(t, r)
	if !res.Reused || !res.External || res.WindowID != existingWin || res.SessionID != hostSess {
		t.Fatalf("expected external reuse of existing window %s, got %+v", existingWin, res)
	}
	if res.Focus.Status != "switched" || support.ClientWindow(env, env.Socket1, cc.Name) != existingWin {
		t.Fatalf("client did not switch to existing window: focus=%+v clientWin=%s", res.Focus, support.ClientWindow(env, env.Socket1, cc.Name))
	}
	if countTmuxSessions(env) != sessBefore || countSessionWindows(env, hostSess) != winBefore {
		t.Fatalf("jump reuse created new session/window: sessions %d->%d windows %d->%d", sessBefore, countTmuxSessions(env), winBefore, countSessionWindows(env, hostSess))
	}
	// Session option on shared host session must remain unset.
	sessOpt := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", hostSess, "#{@muxgrove_workspace}"))
	if sessOpt != "" {
		t.Fatalf("session option polluted on host session: %q", sessOpt)
	}

	// External path-reused window must NOT create a session binding: stop preflight stays blocked.
	sr, _, _ := env.RunCLI(t, []string{"stop", wsID}, support.CLIOptions{})
	sp := preflightFromEnv(t, sr)
	if !sp.Blocked || sp.TargetEnvironment != nil {
		t.Fatalf("external jump unexpectedly created stoppable binding: %+v", sp)
	}

	// last returns to previous window.
	lr, lcode, _ := env.RunCLI(t, []string{"last", "--client", cc.Name}, support.CLIOptions{})
	if lcode != 0 || !lr.OK {
		t.Fatalf("last failed after path jump: %+v", lr.Error)
	}
	if got := support.ClientWindow(env, env.Socket1, cc.Name); got != otherWin {
		t.Fatalf("last did not return to previous window: got %s want %s", got, otherWin)
	}
}

func TestWindowPlacementCreatesWindowStopKillsOnlyWindowAndLifecycle(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("hub-repo")
	writeWindowTestTemplate(t, env)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	wt := filepath.Join(env.Root, "wt-win-mode")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt, "-b", "feat/win-mode")
	wsID := workspaceIDByPath(t, env, wt)

	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "hub", "-n", "keep", "-c", env.Root, "sleep 600")
	hostSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hub", "#{session_id}"))
	keepWin := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", hostSess+":keep", "#{window_id}"))
	cc := env.NewControlClient(env.Socket1, hostSess)
	origSess, _ := support.ClientSessionPane(env, env.Socket1, cc.Name)
	if origSess != hostSess {
		t.Fatalf("client not in hub session: %s", origSess)
	}

	sessBefore := countTmuxSessions(env)
	r1, code1, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--template", "wtest", "--client", cc.Name}, support.CLIOptions{WorkDir: repo})
	if code1 != 0 || !r1.OK {
		t.Fatalf("window create open failed: code=%d err=%+v", code1, r1.Error)
	}
	o1 := openResult(t, r1)
	if !o1.Created || o1.WindowID == "" || o1.SessionID != hostSess {
		t.Fatalf("expected new window inside host session, got %+v", o1)
	}
	if countTmuxSessions(env) != sessBefore {
		t.Fatalf("window placement created a new session")
	}
	if countSessionWindows(env, hostSess) != 2 {
		t.Fatalf("expected 2 windows in hub after create, got %d", countSessionWindows(env, hostSess))
	}
	newWinPanes := strings.Split(strings.TrimSpace(env.MustTmux(env.Socket1, "list-panes", "-t", o1.WindowID, "-F", "#{pane_id}")), "\n")
	if len(newWinPanes) != 2 || o1.Panes["editor"] == "" || o1.Panes["helper"] == "" {
		t.Fatalf("window layout did not create expected 2 role panes: %+v", o1.Panes)
	}
	keepWinPanes := strings.TrimSpace(env.MustTmux(env.Socket1, "list-panes", "-t", keepWin, "-F", "#{pane_id}"))
	if len(strings.Split(keepWinPanes, "\n")) != 1 {
		t.Fatalf("sibling window panes were modified: %s", keepWinPanes)
	}
	winTag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", o1.WindowID, "-qv", "@muxgrove_window_workspace"))
	if winTag != wsID {
		t.Fatalf("window tag mismatch: got %q want %q", winTag, wsID)
	}
	sessTag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-t", hostSess, "-qv", "@muxgrove_workspace"))
	if sessTag != "" {
		t.Fatalf("host session got session-level tag: %q", sessTag)
	}
	if support.ClientWindow(env, env.Socket1, cc.Name) != o1.WindowID {
		t.Fatalf("client not focused on new window")
	}

	// List reports running for tagged window even without DB session binding.
	lr, lcode, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{})
	if lcode != 0 {
		t.Fatalf("list failed: %+v", lr.Error)
	}
	foundRunning := false
	lb, _ := json.Marshal(lr.Result)
	var lres struct {
		Workspaces []struct {
			WorkspaceID string `json:"workspace_id"`
			Running     bool   `json:"running"`
			State       string `json:"state"`
		} `json:"workspaces"`
	}
	json.Unmarshal(lb, &lres)
	for _, w := range lres.Workspaces {
		if w.WorkspaceID == wsID {
			foundRunning = w.Running && w.State == "running"
		}
	}
	if !foundRunning {
		t.Fatalf("window-mode workspace not marked running in list")
	}

	// Reopen reuses tagged window (no duplicate window).
	r2, code2, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--background"}, support.CLIOptions{})
	o2 := openResult(t, r2)
	if code2 != 0 || !o2.Reused || o2.WindowID != o1.WindowID || countSessionWindows(env, hostSess) != 2 {
		t.Fatalf("second window open did not reuse window: %+v", o2)
	}

	// Remove blocked while window-mode environment running.
	rm1, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
	pRm := preflightFromEnv(t, rm1)
	if !pRm.Blocked {
		t.Fatalf("remove preflight not blocked while window running: %+v", pRm)
	}

	// Two-step stop kills only the new window, host session survives.
	s1, sc1, _ := env.RunCLI(t, []string{"stop", wsID}, support.CLIOptions{})
	pStop := preflightFromEnv(t, s1)
	if sc1 != cli.ExitConflict || pStop.Blocked || pStop.ConfirmToken == "" || pStop.TargetEnvironment == nil || pStop.TargetEnvironment.WindowID != o1.WindowID {
		t.Fatalf("stop preflight wrong for window mode: code=%d p=%+v", sc1, pStop)
	}
	s2, sc2, _ := env.RunCLI(t, []string{"stop", wsID, "--confirm", pStop.ConfirmToken}, support.CLIOptions{})
	if sc2 != 0 || !s2.OK {
		t.Fatalf("confirmed window stop failed: code=%d err=%+v", sc2, s2.Error)
	}
	winsAfter := env.MustTmux(env.Socket1, "list-windows", "-t", hostSess, "-F", "#{window_id}")
	if strings.Contains(winsAfter, o1.WindowID) || !strings.Contains(winsAfter, keepWin) {
		t.Fatalf("stop killed wrong window or host session lost: wins=%s", winsAfter)
	}

	// Remove preflight now unblocked; confirm remove cleans worktree safely.
	rm2, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
	pRm2 := preflightFromEnv(t, rm2)
	if pRm2.Blocked {
		t.Fatalf("remove still blocked after window stop: %+v", pRm2)
	}
	rm3, rc3, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", pRm2.ConfirmToken}, support.CLIOptions{})
	if rc3 != 0 || !rm3.OK {
		t.Fatalf("confirmed remove after window stop failed: %+v", rm3.Error)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists after confirmed remove")
	}
}

func TestWindowPlacementHookEventsAndRegisterRPC(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("hook-win-repo")
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(`
default_template = "wagent"
[templates.wagent]
[[templates.wagent.windows]]
name = "agents"
[[templates.wagent.windows.panes]]
role = "claude"
command = ["sleep", "600"]
focus = true
`), 0o644)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	wsID := workspaceIDByPath(t, env, repo)

	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "hub", "-c", env.Root, "sleep 600")
	hostSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hub", "#{session_id}"))
	cc := env.NewControlClient(env.Socket1, hostSess)
	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--template", "wagent", "--background", "--client", cc.Name}, support.CLIOptions{WorkDir: repo})
	if code != 0 || !r.OK {
		t.Fatalf("open wagent window failed: %+v", r.Error)
	}
	o := openResult(t, r)
	paneID := o.Panes["claude"]
	if paneID == "" || o.SessionID != hostSess || o.WindowID == "" {
		t.Fatalf("unexpected wagent window result: %+v", o)
	}

	// editor register-rpc works for window-mode pane without DB binding.
	rr, rcode, _ := env.RunCLI(t, []string{"editor", "register-rpc", "--pane", paneID, "--rpc", "/tmp/fake-nvim.sock"}, support.CLIOptions{})
	if rcode != 0 {
		t.Fatalf("register-rpc failed: %+v", rr.Error)
	}

	// Hook event from TMUX_PANE (no explicit workspace) resolves window options and is accepted.
	payload := map[string]any{"hook_event_name": "SessionStart", "session_id": "conv-win-1", "cwd": repo}
	resHook, hcode, _ := env.RunCLI(t, []string{"hook", "--provider", "claude", "--event-time", "1000"}, support.CLIOptions{
		Socket: env.Socket1, Stdin: mustJSON(payload), ExtraEnv: []string{"TMUX_PANE=" + paneID},
	})
	if hcode != 0 {
		t.Fatalf("window-mode hook failed: %+v", resHook.Error)
	}
	hb, _ := json.Marshal(resHook.Result)
	var ho struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	json.Unmarshal(hb, &ho)
	if !ho.Accepted {
		t.Fatalf("window-mode hook was not accepted: %+v", ho)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
