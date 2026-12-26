package tests

import (
	"encoding/json"
	"strings"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func openResult(t *testing.T, envOut cli.Envelope) app.OpenResult {
	t.Helper()
	b, err := json.Marshal(envOut.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var r app.OpenResult
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("unmarshal OpenResult: %v (raw=%s)", err, string(b))
	}
	return r
}

func workspaceIDByPath(t *testing.T, env *support.Env, path string) string {
	t.Helper()
	for attempt := 0; attempt < 2; attempt++ {
		lst, code, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: env.Root})
		if code != 0 {
			t.Fatalf("list failed: %+v", lst)
		}
		var lres app.ListResult
		b, _ := json.Marshal(lst.Result)
		json.Unmarshal(b, &lres)
		for _, w := range lres.Workspaces {
			if w.Path == path {
				return w.WorkspaceID
			}
		}
		env.RunCLI(t, []string{"project", "add", path}, support.CLIOptions{WorkDir: path})
	}
	t.Fatalf("workspace not found for path %s", path)
	return ""
}

func TestAE1TwoSameNameReposSwitchAndReturn(t *testing.T) {
	env := support.NewEnv(t)
	repoA := env.NewRepo("orgA/api")
	repoB := env.NewRepo("orgB/api")
	wtA := env.Root + "/a-auth-wt"
	support.Git(repoA, env.BaseEnv(), "worktree", "add", "-q", wtA, "-b", "fix/auth")
	wtB := env.Root + "/b-auth-wt"
	support.Git(repoB, env.BaseEnv(), "worktree", "add", "-q", wtB, "-b", "fix/auth")

	env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{})
	env.RunCLI(t, []string{"project", "add", repoB}, support.CLIOptions{})

	wsA := workspaceIDByPath(t, env, wtA)
	wsB := workspaceIDByPath(t, env, wtB)

	// Ambiguous branch reference must not silently pick one.
	amb, codeAmb, _ := env.RunCLI(t, []string{"open", "fix/auth"}, support.CLIOptions{WorkDir: env.Root})
	if codeAmb != cli.ExitConflict || amb.OK {
		t.Fatalf("expected ambiguity conflict for branch fix/auth, got code=%d env=%+v", codeAmb, amb)
	}

	// Background open A: session created, no client switched.
	rA, code, _ := env.RunCLI(t, []string{"open", wsA, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if code != 0 {
		t.Fatalf("open A background failed: %+v", rA)
	}
	aRes := openResult(t, rA)
	if aRes.Focus.Status != "not_requested" || aRes.SessionID == "" {
		t.Fatalf("unexpected focus for background open: %+v", aRes.Focus)
	}

	// Start a second session to act as bootstrap anchor, then attach two clients.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "anchor", "-c", repoA, "sleep 600")
	c1 := env.NewControlClient(env.Socket1, aRes.SessionID)
	c2 := env.NewControlClient(env.Socket1, aRes.SessionID)

	s1A, pane1A := support.ClientSessionPane(env, env.Socket1, c1.Name)
	s2A, pane2A := support.ClientSessionPane(env, env.Socket1, c2.Name)
	if s1A != aRes.SessionID || s2A != aRes.SessionID {
		t.Fatalf("clients not initially in session A: %s %s", s1A, s2A)
	}

	// Open B in background from C2 -> B session prepared, C2 stays in A.
	rBbg, code, _ := env.RunCLI(t, []string{"open", wsB, "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repoB})
	if code != 0 {
		t.Fatalf("open B bg failed: %+v", rBbg)
	}
	bBgRes := openResult(t, rBbg)
	s2AfterBg, _ := support.ClientSessionPane(env, env.Socket1, c2.Name)
	if s2AfterBg != s2A || bBgRes.SessionID == aRes.SessionID {
		t.Fatalf("background open changed client session or reused wrong session: s2AfterBg=%s s2A=%s bSess=%s aSess=%s", s2AfterBg, s2A, bBgRes.SessionID, aRes.SessionID)
	}

	// Foreground open B on C2 only (sets base-index 1 already on server).
	env.MustTmux(env.Socket1, "set-option", "-g", "base-index", "1")
	env.MustTmux(env.Socket1, "set-option", "-g", "pane-base-index", "1")
	rB, code, _ := env.RunCLI(t, []string{"open", wsB, "--client", c2.Name}, support.CLIOptions{Socket: env.Socket1})
	if code != 0 {
		t.Fatalf("open B foreground failed: %+v", rB)
	}
	bRes := openResult(t, rB)
	if !bRes.Reused || bRes.SessionID != bBgRes.SessionID {
		t.Fatalf("expected reuse of B session %s, got %+v", bBgRes.SessionID, bRes)
	}
	s2B, _ := support.ClientSessionPane(env, env.Socket1, c2.Name)
	s1StillA, pane1Still := support.ClientSessionPane(env, env.Socket1, c1.Name)
	if s2B != bRes.SessionID || s1StillA != s1A || pane1Still != pane1A {
		t.Fatalf("client isolation broken: s2B=%s want %s; c1 sess=%s pane=%s want %s %s", s2B, bRes.SessionID, s1StillA, pane1Still, s1A, pane1A)
	}

	// Rename window and repeat open -> same session ID, no new session.
	sessCountBefore := strings.Count(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"), "$")
	env.MustTmux(env.Socket1, "rename-window", "-t", bRes.SessionID, "custom-renamed")
	rRepeat, _, _ := env.RunCLI(t, []string{"open", wsB, "--client", c2.Name}, support.CLIOptions{Socket: env.Socket1})
	bRepeat := openResult(t, rRepeat)
	sessCountAfter := strings.Count(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"), "$")
	if bRepeat.SessionID != bRes.SessionID || sessCountBefore != sessCountAfter {
		t.Fatalf("repeat open created duplicate session")
	}

	// Return from C2 restores A's exact original pane; C1 unaffected.
	lst, code, _ := env.RunCLI(t, []string{"last", "--client", c2.Name}, support.CLIOptions{Socket: env.Socket1})
	if code != 0 {
		t.Fatalf("last failed: %+v", lst)
	}
	s2Back, pane2Back := support.ClientSessionPane(env, env.Socket1, c2.Name)
	if s2Back != s2A || pane2Back != pane2A {
		t.Fatalf("last did not restore A's pane: got sess=%s pane=%s want sess=%s pane=%s", s2Back, pane2Back, s2A, pane2A)
	}
}

func TestLastFallbackAndLostClient(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("proj")
	wsID := workspaceIDByPath(t, env, repo)
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "seed", "sleep 600")

	// Lost client -> partial exit 5, session preserved, focus switch_failed.
	rLost, code, _ := env.RunCLI(t, []string{"open", wsID, "--client", "client-does-not-exist"}, support.CLIOptions{})
	if code != cli.ExitPartial {
		t.Fatalf("expected exit %d for lost client, got %d env=%+v", cli.ExitPartial, code, rLost)
	}
	res := openResult(t, rLost)
	if res.Focus.Status != "switch_failed" || res.SessionID == "" {
		t.Fatalf("expected switch_failed and session id, got %+v", res.Focus)
	}
	if !strings.Contains(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"), res.SessionID) {
		t.Fatalf("session was not preserved on switch failure")
	}

	// Attach client to session, jump to another workspace so visit is recorded.
	r2 := env.NewRepo("proj2")
	ws2 := workspaceIDByPath(t, env, r2)
	cc := env.NewControlClient(env.Socket1, res.SessionID)

	// Create extra window with 2 panes and switch client there manually.
	winOut := strings.TrimSpace(env.MustTmux(env.Socket1, "new-window", "-d", "-t", res.SessionID, "-P", "-F", "#{window_id}\t#{pane_id}"))
	parts := strings.Split(winOut, "\t")
	winW, paneW := parts[0], parts[1]
	splitPane := strings.TrimSpace(env.MustTmux(env.Socket1, "split-window", "-d", "-t", winW, "-P", "-F", "#{pane_id}"))
	_ = splitPane
	env.MustTmux(env.Socket1, "switch-client", "-c", cc.Name, "-t", paneW)

	// Open ws2 from cc -> records visit from paneW/winW.
	_, code, _ = env.RunCLI(t, []string{"open", ws2, "--client", cc.Name}, support.CLIOptions{})
	if code != 0 {
		t.Fatalf("open ws2 failed")
	}
	// Kill only paneW; window winW still alive via splitPane.
	env.MustTmux(env.Socket1, "kill-pane", "-t", paneW)
	l1, code, _ := env.RunCLI(t, []string{"last", "--client", cc.Name}, support.CLIOptions{})
	if code != 0 {
		t.Fatalf("last fallback window failed: %+v", l1)
	}
	if got := support.ClientWindow(env, env.Socket1, cc.Name); got != winW {
		t.Fatalf("expected fallback to window %s, got %s; lastRes=%+v; wins=%s", winW, got, l1.Result, env.MustTmux(env.Socket1, "list-windows", "-a", "-F", "#{window_id}:#{session_id}"))
	}

	// Kill entire window -> last falls back to session.
	env.MustTmux(env.Socket1, "kill-window", "-t", winW)
	l2, code, _ := env.RunCLI(t, []string{"last", "--client", cc.Name}, support.CLIOptions{})
	if code != 0 {
		t.Fatalf("last fallback session failed: %+v", l2)
	}
	sessNow, _ := support.ClientSessionPane(env, env.Socket1, cc.Name)
	if sessNow != res.SessionID {
		t.Fatalf("expected session fallback to %s, got %s", res.SessionID, sessNow)
	}
}

func TestServerRestartGenerationIsolation(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("restart-proj")
	wsID := workspaceIDByPath(t, env, repo)
	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if code != 0 {
		b, _ := json.Marshal(r.Error)
		t.Fatalf("initial open failed: %s", b)
	}
	first := openResult(t, r)

	// Side server on Socket2 has a session that must never be touched.
	env.StartServer(env.Socket2, "side-keep")

	// Tamper generation option on the live session: open must refuse conflict, not touch session.
	env.MustTmux(env.Socket1, "set-option", "-t", first.SessionID, "@muxgrove_generation", "tampered-generation")
	rTamper, codeTamper, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if codeTamper != cli.ExitConflict || rTamper.OK {
		t.Fatalf("expected conflict on generation mismatch, got code=%d", codeTamper)
	}

	// Kill Socket1 server and start a fresh server with an anchor session reusing IDs.
	env.MustTmux(env.Socket1, "kill-server")
	env.StartServer(env.Socket1, "anchor")
	// Ensure anchor stays alive even if no session attached.
	env.MustTmux(env.Socket1, "set-option", "-g", "exit-empty", "off")

	// Ensure old session ID is not held by anchor; kill anchor only after creating holder sessions if needed.
	// Query anchor session ID; if equal to first.SessionID, open must refuse and anchor must survive.
	anchorID := strings.TrimSpace(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"))
	r2, code2, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if anchorID == first.SessionID {
		if code2 != cli.ExitConflict {
			t.Fatalf("expected conflict when old session ID reused by foreign session, got code=%d env=%+v", code2, r2)
		}
	}
	if !strings.Contains(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}"), anchorID) {
		t.Fatalf("anchor session was killed")
	}

	// Kill any remaining sessions so old ID is free -> open rebuilds cleanly with a NEW generation.
	ids := strings.Split(strings.TrimSpace(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}")), "\n")
	for _, sid := range ids {
		if sid != "" {
			env.MustTmux(env.Socket1, "kill-session", "-t", sid)
		}
	}
	// With exit-empty off, server persists; if server exited, open starts it.
	r3, code3, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if code3 != 0 {
		t.Fatalf("open after old session gone failed: %+v", r3)
	}
	third := openResult(t, r3)
	if third.Generation == first.Generation {
		t.Fatalf("expected new generation after server restart, both were %s", third.Generation)
	}

	// Side server still running its original session.
	sideOut := strings.TrimSpace(env.MustTmux(env.Socket2, "list-sessions", "-F", "#{session_name}"))
	if sideOut != "side-keep" {
		t.Fatalf("side server changed: %q", sideOut)
	}
}
