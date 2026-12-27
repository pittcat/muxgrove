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

func TestWindowPlacementWTProjectSessionLifecycle(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("hub-repo")
	writeWindowTestTemplate(t, env)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	wt1 := filepath.Join(env.Root, "wt-win-one")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt1, "-b", "feat/win-one")
	ws1 := workspaceIDByPath(t, env, wt1)

	// Caller is in another session (hub); new worktrees should NOT go there but into WT- project session.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "hub", "-n", "keep", "-c", env.Root, "sleep 600")
	hubSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hub", "#{session_id}"))
	cc := env.NewControlClient(env.Socket1, hubSess)

	sessBefore := countTmuxSessions(env)
	r1, code1, _ := env.RunCLI(t, []string{"open", ws1, "--placement", "window", "--template", "wtest", "--client", cc.Name}, support.CLIOptions{WorkDir: repo})
	if code1 != 0 || !r1.OK {
		t.Fatalf("window create open failed: code=%d err=%+v", code1, r1.Error)
	}
	o1 := openResult(t, r1)
	if !o1.Created || o1.WindowID == "" || o1.SessionID == hubSess {
		t.Fatalf("expected new window in WT project session not caller hub: %+v", o1)
	}
	if !strings.HasPrefix(o1.SessionName, "WT-") {
		t.Fatalf("WT session missing WT identifier: %q", o1.SessionName)
	}
	if o1.WindowName != "feat/win-one" {
		t.Fatalf("window name should be branch identity: got %q", o1.WindowName)
	}
	if countTmuxSessions(env) != sessBefore+1 || countSessionWindows(env, hubSess) != 1 {
		t.Fatalf("caller hub session touched or session count wrong")
	}
	wtSessID := o1.SessionID
	projOpt := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-t", wtSessID, "-qv", "@muxgrove_project_id"))
	if projOpt != o1.ProjectID {
		t.Fatalf("WT session missing @muxgrove_project_id tag: got %q want %q", projOpt, o1.ProjectID)
	}
	if sessTag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-t", wtSessID, "-qv", "@muxgrove_workspace")); sessTag != "" {
		t.Fatalf("WT session must not carry single-worktree @muxgrove_workspace: %q", sessTag)
	}
	winTag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", o1.WindowID, "-qv", "@muxgrove_window_workspace"))
	if winTag != ws1 {
		t.Fatalf("window tag mismatch: got %q want %q", winTag, ws1)
	}

	// Second worktree of SAME project goes into the SAME WT session as another branch-named window.
	wt2 := filepath.Join(env.Root, "wt-win-two")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt2, "-b", "feat/win-two")
	ws2 := workspaceIDByPath(t, env, wt2)
	r3, code3, _ := env.RunCLI(t, []string{"open", ws2, "--placement", "window", "--template", "wtest", "--background"}, support.CLIOptions{WorkDir: repo})
	if code3 != 0 || !r3.OK {
		t.Fatalf("second worktree window open failed: %+v", r3.Error)
	}
	o2 := openResult(t, r3)
	if !o2.Created || o2.SessionID != wtSessID || o2.WindowID == o1.WindowID || o2.WindowName != "feat/win-two" {
		t.Fatalf("same project worktree did not share WT session: o1=%+v o2=%+v", o1, o2)
	}
	if countSessionWindows(env, wtSessID) != 2 || countTmuxSessions(env) != sessBefore+1 {
		t.Fatalf("expected 2 windows inside one WT session and no extra sessions")
	}

	// Reopen first worktree reuses its tagged window (no duplicate window in WT session).
	rr, _, _ := env.RunCLI(t, []string{"open", ws1, "--placement", "window", "--background"}, support.CLIOptions{})
	ro := openResult(t, rr)
	if !ro.Reused || ro.WindowID != o1.WindowID || countSessionWindows(env, wtSessID) != 2 {
		t.Fatalf("reopen did not reuse tagged window: %+v", ro)
	}

	// Remove blocked while window running.
	rm1, _, _ := env.RunCLI(t, []string{"remove", ws1}, support.CLIOptions{})
	if p := preflightFromEnv(t, rm1); !p.Blocked {
		t.Fatalf("remove preflight not blocked while window running: %+v", p)
	}

	// Stop first worktree window: only that window dies; WT session and second window survive.
	s1, sc1, _ := env.RunCLI(t, []string{"stop", ws1}, support.CLIOptions{})
	pStop := preflightFromEnv(t, s1)
	if sc1 != cli.ExitConflict || pStop.Blocked || pStop.ConfirmToken == "" {
		t.Fatalf("stop preflight wrong: code=%d p=%+v", sc1, pStop)
	}
	s2, sc2, _ := env.RunCLI(t, []string{"stop", ws1, "--confirm", pStop.ConfirmToken}, support.CLIOptions{})
	if sc2 != 0 || !s2.OK {
		t.Fatalf("window stop failed: %+v", s2.Error)
	}
	winsAfter := env.MustTmux(env.Socket1, "list-windows", "-t", wtSessID, "-F", "#{window_id}")
	if strings.Contains(winsAfter, o1.WindowID) || !strings.Contains(winsAfter, o2.WindowID) {
		t.Fatalf("stop killed wrong window or WT session lost: %s", winsAfter)
	}
	if countTmuxSessions(env) != sessBefore+1 {
		t.Fatalf("WT session was destroyed when sibling worktree window still open")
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

	// Pure background window-mode open without client still creates WT project session + branch window.
	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--template", "wagent", "--background"}, support.CLIOptions{WorkDir: repo})
	if code != 0 || !r.OK {
		t.Fatalf("open wagent window failed: %+v", r.Error)
	}
	o := openResult(t, r)
	paneID := o.Panes["claude"]
	if paneID == "" || o.WindowID == "" || !strings.HasPrefix(o.SessionName, "WT-") || o.WindowName != "main" {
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

func TestWindowPlacementRemoveCloseWindows(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("rm-close-repo")
	writeWindowTestTemplate(t, env)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	wt1 := filepath.Join(env.Root, "wt-rm-one")
	wt2 := filepath.Join(env.Root, "wt-rm-two")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt1, "-b", "feat/rm-one")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt2, "-b", "feat/rm-two")
	ws1 := workspaceIDByPath(t, env, wt1)
	ws2 := workspaceIDByPath(t, env, wt2)

	r1, code1, _ := env.RunCLI(t, []string{"open", ws1, "--placement", "window", "--template", "wtest", "--background"}, support.CLIOptions{WorkDir: repo})
	if code1 != 0 || !r1.OK {
		t.Fatalf("open ws1 failed: %+v", r1.Error)
	}
	o1 := openResult(t, r1)
	r2, code2, _ := env.RunCLI(t, []string{"open", ws2, "--placement", "window", "--template", "wtest", "--background"}, support.CLIOptions{WorkDir: repo})
	if code2 != 0 || !r2.OK {
		t.Fatalf("open ws2 failed: %+v", r2.Error)
	}
	o2 := openResult(t, r2)
	wtSessID := o1.SessionID
	if o2.SessionID != wtSessID || o1.WindowID == o2.WindowID {
		t.Fatalf("expected two windows in one WT session: %+v %+v", o1, o2)
	}

	// Dirty worktree: --close-windows must neither remove the worktree nor kill its window.
	dirtyFile := filepath.Join(wt1, "dirty.txt")
	if err := os.WriteFile(dirtyFile, []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	dPre, dCode, _ := env.RunCLI(t, []string{"remove", ws1, "--close-windows"}, support.CLIOptions{})
	dp := preflightFromEnv(t, dPre)
	if dCode != cli.ExitConflict || !dp.Blocked || dp.CanCloseWindows {
		t.Fatalf("dirty worktree must not be window-closable: code=%d p=%+v", dCode, dp)
	}
	dConf, dConfCode, _ := env.RunCLI(t, []string{"remove", ws1, "--close-windows", "--confirm", dp.ConfirmToken}, support.CLIOptions{})
	if dConfCode != cli.ExitConflict || dConf.OK {
		t.Fatalf("dirty remove --close-windows unexpectedly succeeded: %+v", dConf)
	}
	if _, err := os.Stat(wt1); err != nil {
		t.Fatalf("dirty worktree directory removed: %v", err)
	}
	if countSessionWindows(env, wtSessID) != 2 {
		t.Fatalf("window was closed on a blocked dirty remove")
	}
	if err := os.Remove(dirtyFile); err != nil {
		t.Fatal(err)
	}

	// Clean worktree with only target-socket window running: preflight reports closable without closing yet.
	pre, pCode, _ := env.RunCLI(t, []string{"remove", ws1, "--close-windows"}, support.CLIOptions{})
	p := preflightFromEnv(t, pre)
	if pCode != cli.ExitConflict || !p.Blocked || !p.CanCloseWindows || p.ClosableWindowCount != 1 || p.ConfirmToken == "" {
		t.Fatalf("expected window-closable preflight: code=%d p=%+v", pCode, p)
	}
	if countSessionWindows(env, wtSessID) != 2 {
		t.Fatalf("preflight must not close tmux windows before confirmation")
	}

	// Confirm with --close-windows: worktree removed, branch kept, target window closed, sibling survives.
	sessBefore := countTmuxSessions(env)
	conf, confCode, _ := env.RunCLI(t, []string{"remove", ws1, "--confirm", p.ConfirmToken, "--close-windows"}, support.CLIOptions{})
	if confCode != 0 || !conf.OK {
		t.Fatalf("remove --close-windows confirm failed: code=%d env=%s", confCode, mustJSON(conf))
	}
	cb, _ := json.Marshal(conf.Result)
	var cr struct {
		Removed           bool     `json:"removed"`
		ClosedWindows     []string `json:"closed_windows"`
		ClosedWindowCount int      `json:"closed_window_count"`
		BranchPreserved   bool     `json:"branch_preserved"`
	}
	if err := json.Unmarshal(cb, &cr); err != nil {
		t.Fatal(err)
	}
	if !cr.Removed || !cr.BranchPreserved || cr.ClosedWindowCount != 1 || len(cr.ClosedWindows) != 1 || cr.ClosedWindows[0] != o1.WindowID {
		t.Fatalf("unexpected close-windows result: %+v", cr)
	}
	if _, err := os.Stat(wt1); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists after remove: %v", err)
	}
	br, _ := support.Git(repo, env.BaseEnv(), "branch", "--list", "feat/rm-one")
	if strings.TrimSpace(br) == "" {
		t.Fatalf("branch feat/rm-one was not preserved")
	}
	winsAfter := env.MustTmux(env.Socket1, "list-windows", "-t", wtSessID, "-F", "#{window_id}")
	if strings.Contains(winsAfter, o1.WindowID) || !strings.Contains(winsAfter, o2.WindowID) {
		t.Fatalf("remove closed wrong window or lost sibling: %s", winsAfter)
	}
	if countTmuxSessions(env) != sessBefore {
		t.Fatalf("WT session count changed after closing one window")
	}
}

func TestRemoveTracksWindowSocketsAcrossServers(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("xsock-win-repo")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	wt := filepath.Join(env.Root, "wt-xsock-win")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt, "-b", "feat/xsock-win")
	wsID := workspaceIDByPath(t, env, wt)

	r1, c1, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
	r2, c2, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--background"}, support.CLIOptions{Socket: env.Socket2, WorkDir: repo})
	if c1 != 0 || !r1.OK || c2 != 0 || !r2.OK {
		t.Fatalf("open window on both sockets failed: %+v %+v", r1.Error, r2.Error)
	}
	o1 := openResult(t, r1)
	o2 := openResult(t, r2)
	if o1.WindowID == "" || o2.WindowID == "" {
		t.Fatalf("expected tagged windows on both sockets: %+v %+v", o1, o2)
	}

	// Stop window on socket1 only; window on socket2 stays running with no DB session bindings.
	stopWorkspace(t, env, wsID, env.Socket1)
	if w := env.MustTmux(env.Socket2, "list-windows", "-a", "-F", "#{window_id}"); !strings.Contains(w, o2.WindowID) {
		t.Fatalf("window on socket2 expected running, got %s", w)
	}

	// Plain remove preflight on socket1 must discover and block on socket2's running window.
	pre1, codePre1, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{Socket: env.Socket1})
	p1 := preflightFromEnv(t, pre1)
	if codePre1 != cli.ExitConflict || !p1.Blocked {
		t.Fatalf("remove preflight on socket1 missed running window on socket2: code=%d p=%+v", codePre1, p1)
	}
	foundS2Window := false
	for _, e := range p1.Environments {
		if e.Socket == env.Socket2 && e.WindowID == o2.WindowID && e.State == "running" && e.Scope == "window" {
			foundS2Window = true
		}
	}
	if !foundS2Window {
		t.Fatalf("socket2 running window not surfaced in preflight environments: %+v", p1.Environments)
	}

	// --close-windows on socket1 must not bypass cross-socket running window either.
	cwPre, cwCode, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows"}, support.CLIOptions{Socket: env.Socket1})
	cwp := preflightFromEnv(t, cwPre)
	if cwCode != cli.ExitConflict || !cwp.Blocked || cwp.CanCloseWindows {
		t.Fatalf("cross-socket window should block CanCloseWindows: code=%d p=%+v", cwCode, cwp)
	}
	cwConf, cwConfCode, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows", "--confirm", cwp.ConfirmToken}, support.CLIOptions{Socket: env.Socket1})
	if cwConfCode != cli.ExitConflict || cwConf.OK {
		t.Fatalf("remove --close-windows removed worktree while socket2 window running: %+v", cwConf)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree dir removed while socket2 window still open: %v", err)
	}
	if w := env.MustTmux(env.Socket2, "list-windows", "-a", "-F", "#{window_id}"); !strings.Contains(w, o2.WindowID) {
		t.Fatalf("window on socket2 was closed by socket1 remove: %s", w)
	}

	// Stop window on socket2, then remove from socket1 succeeds cleanly (branch preserved).
	stopWorkspace(t, env, wsID, env.Socket2)
	okPre, _, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows"}, support.CLIOptions{Socket: env.Socket1})
	op := preflightFromEnv(t, okPre)
	if op.Blocked || op.ConfirmToken == "" {
		t.Fatalf("expected unblocked preflight after all windows stopped: %+v", op)
	}
	doneRm, doneCode, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", op.ConfirmToken, "--close-windows"}, support.CLIOptions{Socket: env.Socket1})
	if doneCode != 0 || !doneRm.OK {
		t.Fatalf("final remove after stopping both windows failed: %+v", doneRm.Error)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still exists after final remove: %v", err)
	}
}

func TestJumpAndFocusPathMatchedUntaggedWindow(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("jumpable-plain-repo")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	wsID := workspaceIDByPath(t, env, repo)

	// Plain external tmux window in worktree cwd: no muxgrove tag, no DB session binding.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "plainproj", "-c", repo, "sleep 600")
	plainWin := strings.TrimSpace(env.MustTmux(env.Socket1, "list-windows", "-t", "plainproj", "-F", "#{window_id}"))
	if tag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", plainWin, "-qv", "@muxgrove_window_workspace")); tag != "" {
		t.Fatalf("precondition failed: window unexpectedly tagged: %q", tag)
	}

	// list must expose it as jumpable even though managed Running is false.
	lr, lcode, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{Socket: env.Socket1})
	if lcode != 0 || !lr.OK {
		t.Fatalf("list --global failed: %+v", lr.Error)
	}
	lb, _ := json.Marshal(lr.Result)
	var lres struct {
		Workspaces []struct {
			WorkspaceID string `json:"workspace_id"`
			Running     bool   `json:"running"`
			Jumpable    bool   `json:"jumpable"`
		} `json:"workspaces"`
	}
	if err := json.Unmarshal(lb, &lres); err != nil {
		t.Fatal(err)
	}
	foundJumpable, foundRunning := false, false
	for _, w := range lres.Workspaces {
		if w.WorkspaceID == wsID {
			foundJumpable = w.Jumpable
			foundRunning = w.Running
		}
	}
	if !foundJumpable {
		t.Fatalf("path-matched external window not marked jumpable: %+v", lres.Workspaces)
	}
	_ = foundRunning

	// focus via CLI switches a control client to that window.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "hubjump", "-c", env.Root, "sleep 600")
	hubSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "hubjump", "#{session_id}"))
	cc := env.NewControlClient(env.Socket1, hubSess)

	fr, fcode, _ := env.RunCLI(t, []string{"focus", wsID, "--client", cc.Name}, support.CLIOptions{Socket: env.Socket1})
	if fcode != 0 || !fr.OK {
		t.Fatalf("focus failed for path-matched window: code=%d err=%+v", fcode, fr.Error)
	}
	if got := support.ClientWindow(env, env.Socket1, cc.Name); got != plainWin {
		t.Fatalf("client did not switch to path-matched window: got %s want %s", got, plainWin)
	}
	if tag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", plainWin, "-qv", "@muxgrove_window_workspace")); tag != "" {
		t.Fatalf("focus tagged external window (%q): must stay untagged for stop/remove safety", tag)
	}

	// stop preflight on this workspace must still report not running (external window protected from stop/remove).
	sp, _, _ := env.RunCLI(t, []string{"stop", wsID}, support.CLIOptions{Socket: env.Socket1})
	psp := preflightFromEnv(t, sp)
	if !psp.Blocked || psp.TargetEnvironment != nil {
		t.Fatalf("external window became stoppable after focus: %+v", psp)
	}

	// Non-existent environment: focus must fail without creating any session/window.
	wtOff := filepath.Join(env.Root, "wt-never-opened")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtOff, "-b", "feat/never-open")
	wsOff := workspaceIDByPath(t, env, wtOff)
	sessBefore := countTmuxSessions(env)
	fOff, fOffCode, _ := env.RunCLI(t, []string{"focus", wsOff, "--client", cc.Name}, support.CLIOptions{Socket: env.Socket1})
	if fOffCode == 0 || fOff.OK {
		t.Fatalf("focus unexpectedly succeeded for never-opened worktree: %+v", fOff)
	}
	if countTmuxSessions(env) != sessBefore {
		t.Fatalf("failed focus created a tmux session")
	}
}
