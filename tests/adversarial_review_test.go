package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func windowStillPresent(env *support.Env, winID string) bool {
	out, _, code := env.Tmux(env.Socket1, "list-windows", "-a", "-F", "#{window_id}")
	return code == 0 && strings.Contains(out, winID)
}

func TestAdversarialRemoveCloseWindowsTokenAttacks(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("adv-token-repo")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	wtA := filepath.Join(env.Root, "wt-adv-a")
	wtB := filepath.Join(env.Root, "wt-adv-b")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtA, "-b", "feat/adv-a")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtB, "-b", "feat/adv-b")
	wsA := workspaceIDByPath(t, env, wtA)
	wsB := workspaceIDByPath(t, env, wtB)

	rA, cA, _ := env.RunCLI(t, []string{"open", wsA, "--placement", "window", "--background"}, support.CLIOptions{WorkDir: repo})
	rB, cB, _ := env.RunCLI(t, []string{"open", wsB, "--placement", "window", "--background"}, support.CLIOptions{WorkDir: repo})
	if cA != 0 || !rA.OK || cB != 0 || !rB.OK {
		t.Fatalf("open windows failed: %+v %+v", rA.Error, rB.Error)
	}
	winA := openResult(t, rA).WindowID
	winB := openResult(t, rB).WindowID

	// 1. Token for A cannot be used to remove B, and is burned on attempt (single-use even on mismatch).
	preA, _, _ := env.RunCLI(t, []string{"remove", wsA, "--close-windows"}, support.CLIOptions{})
	tokA := preflightFromEnv(t, preA).ConfirmToken
	if tokA == "" {
		t.Fatalf("expected preflight token for A")
	}
	steal, codeSteal, _ := env.RunCLI(t, []string{"remove", wsB, "--close-windows", "--confirm", tokA}, support.CLIOptions{})
	if codeSteal == cli.ExitOK || steal.OK {
		t.Fatalf("token A stole removal of B: %+v", steal)
	}
	if !windowStillPresent(env, winB) {
		t.Fatalf("window B killed by token A")
	}
	replay, codeReplay, _ := env.RunCLI(t, []string{"remove", wsA, "--close-windows", "--confirm", tokA}, support.CLIOptions{})
	if codeReplay == cli.ExitOK || replay.OK {
		t.Fatalf("burned token A was replayed to remove A: %+v", replay)
	}
	if !windowStillPresent(env, winA) {
		t.Fatalf("window A closed during failed token attempts")
	}

	// 2. Cross-kind token abuse: remove token cannot stop/kill window; stop token cannot remove worktree.
	preRm, _, _ := env.RunCLI(t, []string{"remove", wsA, "--close-windows"}, support.CLIOptions{})
	tokRm := preflightFromEnv(t, preRm).ConfirmToken
	sWithRm, codeSR, _ := env.RunCLI(t, []string{"stop", wsA, "--confirm", tokRm}, support.CLIOptions{})
	if codeSR == cli.ExitOK || sWithRm.OK {
		t.Fatalf("remove token accepted by stop: %+v", sWithRm)
	}
	if !windowStillPresent(env, winA) {
		t.Fatalf("stop with remove token closed window A")
	}

	preSt, _, _ := env.RunCLI(t, []string{"stop", wsA}, support.CLIOptions{})
	tokSt := preflightFromEnv(t, preSt).ConfirmToken
	rWithSt, codeRS, _ := env.RunCLI(t, []string{"remove", wsA, "--close-windows", "--confirm", tokSt}, support.CLIOptions{})
	if codeRS == cli.ExitOK || rWithSt.OK {
		t.Fatalf("stop token accepted by remove --close-windows: %+v", rWithSt)
	}
	if !windowStillPresent(env, winA) {
		t.Fatalf("remove with stop token closed window A")
	}

	// 3. Flag-like token argument: `--confirm --close-windows` must not panic or bypass preflight.
	fArg, codeFArg, _ := env.RunCLI(t, []string{"remove", wsA, "--confirm", "--close-windows"}, support.CLIOptions{})
	if codeFArg == cli.ExitOK || fArg.OK {
		t.Fatalf("flag swallowed as confirm token unexpectedly succeeded: %+v", fArg)
	}
	if !windowStillPresent(env, winA) || !windowStillPresent(env, winB) {
		t.Fatalf("window closed by malformed --confirm argument")
	}
	if _, err := os.Stat(wtA); err != nil {
		t.Fatalf("worktree A removed during attacks: %v", err)
	}
}

func TestAdversarialRemoveCloseWindowsLockedAndCrossSocket(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("adv-lock-repo")
	writeWindowTestTemplate(t, env)
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})

	// Locked worktree with an open window on Socket1.
	wtL := filepath.Join(env.Root, "wt-adv-locked")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtL, "-b", "feat/adv-locked")
	wsL := workspaceIDByPath(t, env, wtL)
	rL, codeL, _ := env.RunCLI(t, []string{"open", wsL, "--placement", "window", "--template", "wtest", "--background"}, support.CLIOptions{WorkDir: repo})
	if codeL != 0 || !rL.OK {
		t.Fatalf("open wsL failed: %+v", rL.Error)
	}
	winL := openResult(t, rL).WindowID
	support.Git(repo, env.BaseEnv(), "worktree", "lock", wtL)

	preL, _, _ := env.RunCLI(t, []string{"remove", wsL, "--close-windows"}, support.CLIOptions{})
	pl := preflightFromEnv(t, preL)
	if !pl.Blocked || !pl.Locked || pl.CanCloseWindows {
		t.Fatalf("locked worktree marked window-closable: %+v", pl)
	}
	confL, codeConfL, _ := env.RunCLI(t, []string{"remove", wsL, "--close-windows", "--confirm", pl.ConfirmToken}, support.CLIOptions{})
	if codeConfL != cli.ExitConflict || confL.OK {
		t.Fatalf("locked worktree removed via --close-windows: %+v", confL)
	}
	if !windowStillPresent(env, winL) {
		t.Fatalf("window closed on locked worktree remove")
	}
	support.Git(repo, env.BaseEnv(), "worktree", "unlock", wtL)

	// Cross-socket active session binding on Socket2 must not be bypassed by --close-windows on Socket1.
	wtX := filepath.Join(env.Root, "wt-adv-cross")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtX, "-b", "feat/adv-cross")
	wsX := workspaceIDByPath(t, env, wtX)
	rX2, codeX2, _ := env.RunCLI(t, []string{"open", wsX, "--background"}, support.CLIOptions{Socket: env.Socket2, WorkDir: repo})
	if codeX2 != 0 || !rX2.OK {
		t.Fatalf("open session on socket2 failed: %+v", rX2.Error)
	}
	sessX2 := openResult(t, rX2).SessionID

	preX, _, _ := env.RunCLI(t, []string{"remove", wsX, "--close-windows"}, support.CLIOptions{Socket: env.Socket1})
	px := preflightFromEnv(t, preX)
	if !px.Blocked || px.CanCloseWindows {
		t.Fatalf("cross-socket session allowed CanCloseWindows: %+v", px)
	}
	confX, codeConfX, _ := env.RunCLI(t, []string{"remove", wsX, "--close-windows", "--confirm", px.ConfirmToken}, support.CLIOptions{Socket: env.Socket1})
	if codeConfX != cli.ExitConflict || confX.OK {
		t.Fatalf("cross-socket session removed by --close-windows: %+v", confX)
	}
	sessListS2 := env.MustTmux(env.Socket2, "list-sessions", "-F", "#{session_id}")
	if !strings.Contains(sessListS2, sessX2) {
		t.Fatalf("socket2 session killed by socket1 remove --close-windows")
	}
	if _, err := os.Stat(wtX); err != nil {
		t.Fatalf("cross-socket worktree removed: %v", err)
	}
}

func TestAdversarialMainWorktreeSymlinkAlias(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("adv-symlink-main")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	alias := filepath.Join(env.Root, "main-symlink-alias")
	if err := os.Symlink(repo, alias); err != nil {
		t.Fatal(err)
	}
	env.RunCLI(t, []string{"project", "add", alias}, support.CLIOptions{WorkDir: alias})

	// Symlink path ref does not resolve to stored canonical path -> must fail safely (not_found), never remove main worktree.
	preAlias, codeAlias, _ := env.RunCLI(t, []string{"remove", alias, "--close-windows"}, support.CLIOptions{WorkDir: alias})
	if codeAlias == cli.ExitOK || preAlias.OK {
		t.Fatalf("main worktree removed via symlink path alias: %+v", preAlias)
	}
	// Explicit main workspace ID resolves main worktree and blocks by IsMain even with cwd at symlink alias.
	wsID := workspaceIDByPath(t, env, repo)
	pre, _, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows"}, support.CLIOptions{WorkDir: alias})
	p := preflightFromEnv(t, pre)
	if !p.Blocked || !p.IsMain || p.CanCloseWindows {
		t.Fatalf("main worktree by ID from symlink alias cwd not blocked: %+v", p)
	}
	if p.ConfirmToken != "" {
		conf, codeConf, _ := env.RunCLI(t, []string{"remove", wsID, "--close-windows", "--confirm", p.ConfirmToken}, support.CLIOptions{WorkDir: alias})
		if codeConf == cli.ExitOK || conf.OK {
			t.Fatalf("main worktree removed via symlink alias cwd confirm")
		}
	}
	if _, err := os.Stat(repo); err != nil {
		t.Fatalf("main repo dir missing after alias attack: %v", err)
	}
}
