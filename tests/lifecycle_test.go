package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func preflightFromEnv(t *testing.T, e cli.Envelope) app.PreflightResult {
	t.Helper()
	b, _ := json.Marshal(e.Result)
	var p app.PreflightResult
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatalf("unmarshal preflight: %v", err)
	}
	return p
}

func TestAE4ConfirmThenNewFileBlocksRemoval(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("ae4-repo")
	wt := filepath.Join(env.Root, "ae4-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt, "-b", "feat/ae4")
	wsID := workspaceIDByPath(t, env, wt)

	// Step 1: remove preflight.
	r1, code1, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
	if code1 != cli.ExitConflict || r1.Error == nil || r1.Error.Code != cli.CodeConfirmationRequire {
		t.Fatalf("expected confirmation_required preflight, got code=%d", code1)
	}
	p1 := preflightFromEnv(t, r1)
	if p1.ConfirmToken == "" || p1.Blocked {
		t.Fatalf("clean worktree should be unblocked with token: %+v", p1)
	}

	// AE4: write new file AFTER confirmation dialog opened.
	newFile := filepath.Join(wt, "new-uncommitted.txt")
	os.WriteFile(newFile, []byte("user data"), 0o644)

	// Step 2: confirm removal with old token -> must be rejected.
	r2, code2, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", p1.ConfirmToken}, support.CLIOptions{})
	if code2 == cli.ExitOK || r2.OK {
		t.Fatalf("remove succeeded despite new file after preflight!")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("new file deleted despite rejection: %v", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree deleted despite rejection")
	}
	// Reusing same token again still fails (single-use).
	_, code3, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", p1.ConfirmToken}, support.CLIOptions{})
	if code3 == cli.ExitOK {
		t.Fatalf("token replay allowed")
	}
	// Clean up new file -> fresh preflight -> remove succeeds and branch remains.
	os.Remove(newFile)
	r3, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
	p3 := preflightFromEnv(t, r3)
	r4, code4, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", p3.ConfirmToken}, support.CLIOptions{})
	if code4 != cli.ExitOK || !r4.OK {
		t.Fatalf("clean confirmed remove failed: %+v", r4.Error)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still on disk after remove")
	}
	branchOut, _ := support.Git(repo, env.BaseEnv(), "branch", "--list", "feat/ae4")
	if !strings.Contains(branchOut, "feat/ae4") {
		t.Fatalf("branch was deleted during worktree removal")
	}
}

func TestProtectedWorktreesIgnoredAndUnmanagedSession(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("protect-repo")
	wtDirty := filepath.Join(env.Root, "dirty-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtDirty, "-b", "feat/dirty")
	wtIgn := filepath.Join(env.Root, "ignored-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtIgn, "-b", "feat/ign")
	wtLock := filepath.Join(env.Root, "lock-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtLock, "-b", "feat/lock")
	support.Git(repo, env.BaseEnv(), "worktree", "lock", wtLock)

	wsMain := workspaceIDByPath(t, env, repo)
	wsDirty := workspaceIDByPath(t, env, wtDirty)
	wsIgn := workspaceIDByPath(t, env, wtIgn)
	wsLock := workspaceIDByPath(t, env, wtLock)

	os.WriteFile(filepath.Join(wtDirty, "README.md"), []byte("modified content\n"), 0o644)
	os.WriteFile(filepath.Join(wtIgn, ".gitignore"), []byte("build/\n"), 0o644)
	support.Git(wtIgn, env.BaseEnv(), "add", ".gitignore")
	support.Git(wtIgn, env.BaseEnv(), "commit", "-q", "-m", "ignore build")
	os.MkdirAll(filepath.Join(wtIgn, "build"), 0o755)
	os.WriteFile(filepath.Join(wtIgn, "build", "artifact.bin"), []byte("bin"), 0o644)

	checkBlockedPreserved := func(wsID string, dir string) {
		t.Helper()
		r, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
		p := preflightFromEnv(t, r)
		if !p.Blocked {
			t.Fatalf("expected preflight blocked for %s: %+v", dir, p)
		}
		if p.ConfirmToken != "" {
			r2, code2, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", p.ConfirmToken}, support.CLIOptions{})
			if code2 == 0 || r2.OK {
				t.Fatalf("blocked remove succeeded with token for %s", dir)
			}
		}
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("protected directory %s removed: %v", dir, err)
		}
	}
	checkBlockedPreserved(wsMain, repo)
	checkBlockedPreserved(wsDirty, wtDirty)
	checkBlockedPreserved(wsIgn, wtIgn)
	checkBlockedPreserved(wsLock, wtLock)

	// Unmanaged session with same session_name survives stop & remove.
	rOpen, codeO, _ := env.RunCLI(t, []string{"open", wsDirty, "--background"}, support.CLIOptions{Socket: env.Socket1})
	if codeO != 0 {
		t.Fatalf("open failed: %+v", rOpen.Error)
	}
	ores := openResult(t, rOpen)
	// Rename managed session to something else, create unmanaged session with original name.
	origName := ores.SessionName
	env.MustTmux(env.Socket1, "rename-session", "-t", ores.SessionID, "renamed-managed")
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", origName, "-c", repo, "sleep 600")
	unmanagedID := ""
	for _, line := range strings.Split(strings.TrimSpace(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_name}\t#{session_id}")), "\n") {
		if strings.HasPrefix(line, origName+"\t") {
			unmanagedID = strings.TrimPrefix(line, origName+"\t")
		}
	}
	if unmanagedID == "" || unmanagedID == ores.SessionID {
		t.Fatalf("failed to create unmanaged same-name session")
	}

	// Stop preflight + confirm -> kills managed session by ID, unmanaged survives.
	rs1, _, _ := env.RunCLI(t, []string{"stop", wsDirty}, support.CLIOptions{Socket: env.Socket1})
	ps1 := preflightFromEnv(t, rs1)
	rs2, codeStop, _ := env.RunCLI(t, []string{"stop", wsDirty, "--confirm", ps1.ConfirmToken}, support.CLIOptions{Socket: env.Socket1})
	if codeStop != 0 {
		b, _ := json.Marshal(rs2.Error)
		t.Fatalf("confirmed stop failed: %s", b)
	}
	sessionsNow := env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id}")
	if strings.Contains(sessionsNow, ores.SessionID) {
		t.Fatalf("managed session still alive after stop")
	}
	if !strings.Contains(sessionsNow, unmanagedID) {
		t.Fatalf("unmanaged same-name session was killed by stop!")
	}
}

func TestCrossSocketBindingAndStaleUnbind(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("multi-sock")
	wt := filepath.Join(env.Root, "multi-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt, "-b", "feat/multi")
	wsID := workspaceIDByPath(t, env, wt)

	rA, _, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket1})
	sA := openResult(t, rA)
	rB, _, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{Socket: env.Socket2})
	sB := openResult(t, rB)
	if sA.SessionID == "" || sB.SessionID == "" {
		t.Fatalf("open on both sockets failed: %+v %+v", sA, sB)
	}

	// Stop only socket1; remove preflight must still report socket2 running environment.
	stopWorkspace(t, env, wsID, env.Socket1)

	rmPre, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{Socket: env.Socket1})
	pr := preflightFromEnv(t, rmPre)
	if !pr.Blocked {
		t.Fatalf("remove preflight should block when socket2 still running")
	}
	foundSocket2 := false
	for _, e := range pr.Environments {
		if e.Socket == env.Socket2 && e.State == "running" {
			foundSocket2 = true
		}
	}
	if !foundSocket2 {
		t.Fatalf("expected socket2 running environment in preflight, got %+v", pr.Environments)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree removed while socket2 still running")
	}

	// --close-windows must not bypass cross-socket running environments.
	cwPre, cwCode, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows"}, support.CLIOptions{Socket: env.Socket1})
	cwp := preflightFromEnv(t, cwPre)
	if cwCode != cli.ExitConflict || !cwp.Blocked || cwp.CanCloseWindows {
		t.Fatalf("cross-socket running env must not be window-closable: code=%d p=%+v", cwCode, cwp)
	}
	cwConf, cwConfCode, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows", "--confirm", cwp.ConfirmToken}, support.CLIOptions{Socket: env.Socket1})
	if cwConfCode != cli.ExitConflict || cwConf.OK {
		t.Fatalf("cross-socket remove --close-windows unexpectedly succeeded: %+v", cwConf)
	}
	sessAfterCW := env.MustTmux(env.Socket2, "list-sessions", "-F", "#{session_id}")
	if !strings.Contains(sessAfterCW, sB.SessionID) {
		t.Fatalf("socket2 session killed by remove --close-windows")
	}

	// Manually unbind on socket2 while it is running should NOT kill tmux session.
	ub, codeUB, _ := env.RunCLI(t, []string{"unbind", wsID, "--socket", env.Socket2}, support.CLIOptions{})
	if codeUB != 0 || !ub.OK {
		t.Fatalf("unbind failed: %+v", ub)
	}
	// tmux session on socket2 is still alive after unbind (unbind never sends kill).
	sessOnS2 := env.MustTmux(env.Socket2, "list-sessions", "-F", "#{session_id}")
	if !strings.Contains(sessOnS2, sB.SessionID) {
		t.Fatalf("unbind killed session on remote socket")
	}
	// Clean unbind back and stop socket2 properly for clean removal test.
	// Note binding status is now unbound so stop sees target env missing; use a fresh workspace for clean removal.
	wtClean := filepath.Join(env.Root, "clean-multi")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtClean, "-b", "feat/cleanmulti")
	wsClean := workspaceIDByPath(t, env, wtClean)
	env.RunCLI(t, []string{"open", wsClean, "--background"}, support.CLIOptions{Socket: env.Socket1})
	env.RunCLI(t, []string{"open", wsClean, "--background"}, support.CLIOptions{Socket: env.Socket2})
	for _, sock := range []string{env.Socket1, env.Socket2} {
		stopWorkspace(t, env, wsClean, sock)
	}
	rmc, _, _ := env.RunCLI(t, []string{"remove", wsClean}, support.CLIOptions{Socket: env.Socket1})
	pc := preflightFromEnv(t, rmc)
	if pc.Blocked {
		t.Fatalf("clean stopped worktree preflight unexpectedly blocked: %+v", pc.Reasons)
	}
	rr, codeR, _ := env.RunCLI(t, []string{"remove", wsClean, "--confirm", pc.ConfirmToken}, support.CLIOptions{Socket: env.Socket1})
	if codeR != 0 || !rr.OK {
		t.Fatalf("clean remove after both sockets stopped failed: %+v", rr.Error)
	}
}

func stopWorkspace(t *testing.T, env *support.Env, wsID, socket string) {
	t.Helper()
	pEnv, _, _ := env.RunCLI(t, []string{"stop", wsID}, support.CLIOptions{Socket: socket})
	ps := preflightFromEnv(t, pEnv)
	if ps.ConfirmToken == "" {
		t.Fatalf("stop preflight returned no token: %+v", ps)
	}
	r, code, _ := env.RunCLI(t, []string{"stop", wsID, "--confirm", ps.ConfirmToken}, support.CLIOptions{Socket: socket})
	if code != 0 || !r.OK {
		t.Fatalf("stop failed on %s: %+v", socket, r.Error)
	}
}

func TestPreRemoveHookRecheckBlocksNewFile(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("hook-remove")
	wt := filepath.Join(env.Root, "hook-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wt, "-b", "feat/hookrm")
	// Trusted hook via explicit user config template (explicit --config trusted) or user config template.
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	cfg := `
default_template = "hkr"
[templates.hkr]
[[templates.hkr.windows]]
name = "w"
[[templates.hkr.windows.panes]]
role = "shell"
[templates.hkr.init]
pre_remove = ["touch created-by-hook.txt"]
`
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644)
	wsID := workspaceIDByPath(t, env, wt)
	roH, coH, _ := env.RunCLI(t, []string{"open", wsID, "--template", "hkr", "--background"}, support.CLIOptions{})
	if coH != 0 {
		t.Fatalf("open hkr failed code=%d err=%+v", coH, roH.Error)
	}
	// Stop so worktree can be removed.
	stopWorkspace(t, env, wsID, env.Socket1)

	r1, _, _ := env.RunCLI(t, []string{"remove", wsID}, support.CLIOptions{})
	p1 := preflightFromEnv(t, r1)
	r2, code2, _ := env.RunCLI(t, []string{"remove", wsID, "--confirm", p1.ConfirmToken}, support.CLIOptions{})
	if code2 != cli.ExitConflict || r2.OK {
		t.Fatalf("expected pre_remove hook recheck to block removal, got code=%d", code2)
	}
	if _, err := os.Stat(filepath.Join(wt, "created-by-hook.txt")); err != nil {
		t.Fatalf("hook did not run before recheck: %v", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree removed despite file created by hook")
	}
	_ = r2
}

func TestRemoveProtectsMainMasterBranches(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("protect-repo")
	if _, err := support.Git(repo, env.BaseEnv(), "checkout", "-q", "-b", "trunk"); err != nil {
		t.Fatal(err)
	}
	wtMain := filepath.Join(env.Root, "wt-branch-main")
	wtSw := filepath.Join(env.Root, "wt-branch-sw")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtMain, "main")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", "-b", "feat/sw", wtSw)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	mainWS := workspaceIDByPath(t, env, repo)
	mainLinkWS := workspaceIDByPath(t, env, wtMain)
	swWS := workspaceIDByPath(t, env, wtSw)

	hasReason := func(p app.PreflightResult, frag string) bool {
		for _, r := range p.Reasons {
			if strings.Contains(r, frag) {
				return true
			}
		}
		return false
	}

	// 1. Main worktree on non-main branch name (trunk) still blocked by IsMain.
	pMain, codeM, _ := env.RunCLI(t, []string{"remove", mainWS}, support.CLIOptions{})
	pm := preflightFromEnv(t, pMain)
	if codeM != cli.ExitConflict || !pm.IsMain || !pm.Blocked || !hasReason(pm, "main worktree cannot be removed") {
		t.Fatalf("main worktree on trunk not blocked: code=%d p=%+v", codeM, pm)
	}
	cm, cmc, _ := env.RunCLI(t, []string{"remove", mainWS, "--confirm", pm.ConfirmToken}, support.CLIOptions{})
	if cmc != cli.ExitConflict || cm.OK {
		t.Fatalf("main worktree remove confirm succeeded")
	}

	// 2. Linked worktree checking out branch main: protected by branch name, even with a running window + --close-windows.
	preL, _, _ := env.RunCLI(t, []string{"remove", mainLinkWS}, support.CLIOptions{})
	pl := preflightFromEnv(t, preL)
	if !pl.Blocked || pl.IsMain || !pl.BranchProtected || !hasReason(pl, "protected branch main cannot be removed") {
		t.Fatalf("linked main branch worktree not branch-protected: %+v", pl)
	}

	rOpen, oCode, _ := env.RunCLI(t, []string{"open", mainLinkWS, "--placement", "window", "--background"}, support.CLIOptions{WorkDir: repo})
	if oCode != 0 || !rOpen.OK {
		t.Fatalf("open window for wtMain failed: %+v", rOpen.Error)
	}
	o := openResult(t, rOpen)
	if o.WindowID == "" {
		t.Fatalf("expected window id for window placement open")
	}

	cwPre, cwCode, _ := env.RunCLI(t, []string{"remove", mainLinkWS, "--close-windows"}, support.CLIOptions{})
	cwp := preflightFromEnv(t, cwPre)
	if cwCode != cli.ExitConflict || !cwp.Blocked || cwp.CanCloseWindows || !cwp.BranchProtected {
		t.Fatalf("protected branch must not allow CanCloseWindows: code=%d p=%+v", cwCode, cwp)
	}
	cwConf, cwConfCode, _ := env.RunCLI(t, []string{"remove", mainLinkWS, "--close-windows", "--confirm", cwp.ConfirmToken}, support.CLIOptions{})
	if cwConfCode != cli.ExitConflict || cwConf.OK {
		t.Fatalf("protected branch remove --close-windows succeeded: %+v", cwConf)
	}
	winsNow := env.MustTmux(env.Socket1, "list-windows", "-a", "-F", "#{window_id}")
	if !strings.Contains(winsNow, o.WindowID) {
		t.Fatalf("window closed on branch-protected remove: %s", winsNow)
	}
	if _, err := os.Stat(wtMain); err != nil {
		t.Fatalf("branch-protected worktree directory removed: %v", err)
	}

	// stop remains allowed on protected branch worktree and closes its window.
	stopWorkspace(t, env, mainLinkWS, env.Socket1)
	winsAfterStop, _, _ := env.Tmux(env.Socket1, "list-windows", "-a", "-F", "#{window_id}")
	if strings.Contains(winsAfterStop, o.WindowID) {
		t.Fatalf("window still running after stop on protected branch worktree: %s", winsAfterStop)
	}

	// 3. Switch branch to master after an unblocked preflight invalidates token and blocks removal.
	preSw, swPreCode, _ := env.RunCLI(t, []string{"remove", swWS}, support.CLIOptions{})
	psw := preflightFromEnv(t, preSw)
	if swPreCode != cli.ExitConflict || psw.Blocked || psw.ConfirmToken == "" {
		t.Fatalf("expected clean offline preflight on feat/sw: code=%d p=%+v", swPreCode, psw)
	}
	if _, err := support.Git(wtSw, env.BaseEnv(), "checkout", "-q", "-b", "master"); err != nil {
		t.Fatal(err)
	}
	cSw, cSwCode, _ := env.RunCLI(t, []string{"remove", swWS, "--confirm", psw.ConfirmToken}, support.CLIOptions{})
	if cSwCode != cli.ExitConflict || cSw.OK {
		t.Fatalf("old token still removed worktree after branch switched to master: %+v", cSw)
	}
	preSw2, _, _ := env.RunCLI(t, []string{"remove", swWS}, support.CLIOptions{})
	psw2 := preflightFromEnv(t, preSw2)
	if !psw2.Blocked || !psw2.BranchProtected || psw2.Branch != "master" || !hasReason(psw2, "protected branch master cannot be removed") {
		t.Fatalf("fresh preflight did not pick up live master branch protection: %+v", psw2)
	}
	if _, err := os.Stat(wtSw); err != nil {
		t.Fatalf("wtSw removed after branch switch to master: %v", err)
	}
}
