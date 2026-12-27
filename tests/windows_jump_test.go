package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"muxgrove/internal/app"
	"muxgrove/tests/support"
)

func TestWindowsListAndFocusByWindowID(t *testing.T) {
	nvimBin := findRealNvim(t)
	env := support.NewEnv(t)
	repoA := env.NewRepo("winjump-a")
	repoB := env.NewRepo("winjump-b")
	plainDir := filepath.Join(env.Root, "plain-non-git-dir")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}

	startNvimWin := func(sessName, cwd string) string {
		t.Helper()
		env.MustTmux(env.Socket1, "new-session", "-d", "-s", sessName, "-c", cwd, nvimBin, "--headless", "-u", "NONE", "-i", "NONE")
		win := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", sessName, "#{window_id}"))
		t.Cleanup(func() { _, _, _ = env.Tmux(env.Socket1, "kill-window", "-t", win) })
		return win
	}

	wA := startNvimWin("wj-a", repoA)
	wB := startNvimWin("wj-b", repoB)
	wPlain := startNvimWin("wj-plain", plainDir)

	// Shell-only window (no nvim pane) must NOT appear in windows candidates.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "wj-shell", "-c", repoB, "sleep", "600")
	wShell := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "wj-shell", "#{window_id}"))
	t.Cleanup(func() { _, _, _ = env.Tmux(env.Socket1, "kill-window", "-t", wShell) })

	listWindows := func(scope, cwd string) (app.WindowListResult, int) {
		args := []string{"windows", "--scope", scope}
		r, code, _ := env.RunCLI(t, args, support.CLIOptions{Socket: env.Socket1, WorkDir: cwd})
		b, _ := json.Marshal(r.Result)
		var out app.WindowListResult
		_ = json.Unmarshal(b, &out)
		return out, code
	}
	waitHas := func(scope, cwd, winID string, want bool) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			res, code := listWindows(scope, cwd)
			has := false
			if code == 0 {
				for _, w := range res.Windows {
					if w.WindowID == winID {
						has = true
					}
				}
			}
			if has == want {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout waiting windows(%s, cwd=%s) contains %s = %v", scope, cwd, winID, want)
	}

	waitHas("global", repoA, wA, true)
	waitHas("global", repoA, wB, true)
	waitHas("global", repoA, wPlain, true)

	gRes, gCode := listWindows("global", repoA)
	if gCode != 0 {
		t.Fatalf("windows --scope global failed with code %d", gCode)
	}
	var gotA, gotPlain bool
	for _, w := range gRes.Windows {
		if w.WindowID == wShell {
			t.Fatalf("non-nvim shell window included in windows list: %+v", w)
		}
		if w.WindowID == wPlain {
			gotPlain = true
			if w.IsGit {
				t.Fatalf("non-git directory misclassified as git: %+v", w)
			}
			if w.ProjectName != filepath.Base(plainDir) {
				t.Fatalf("non-git project_name should be dir base: %+v", w)
			}
		}
		if w.WindowID == wA {
			gotA = true
			if !w.IsGit || w.Branch != "main" || w.PaneID == "" {
				t.Fatalf("git nvim window fields wrong: %+v", w)
			}
		}
	}
	if !gotA || !gotPlain {
		t.Fatalf("expected wA and wPlain in global windows: %+v", gRes.Windows)
	}

	lRes, lCode := listWindows("local", repoA)
	if lCode != 0 {
		t.Fatalf("windows --scope local failed: code=%d", lCode)
	}
	for _, w := range lRes.Windows {
		if w.WindowID != wA {
			t.Fatalf("local scope leaked non-project window: %+v (want only %s)", w, wA)
		}
	}
	foundLocal := false
	for _, w := range lRes.Windows {
		if w.WindowID == wA {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Fatalf("local scope missing own window %s: %+v", wA, lRes.Windows)
	}

	// Control client to test direct focus --window switching to a non-git window.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "wj-hub", "-c", env.Root, "sleep", "600")
	hubSess := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "wj-hub", "#{session_id}"))
	cc := env.NewControlClient(env.Socket1, hubSess)

	fr, fcode, _ := env.RunCLI(t, []string{"focus", "--window", wPlain, "--client", cc.Name}, support.CLIOptions{Socket: env.Socket1})
	if fcode != 0 || !fr.OK {
		t.Fatalf("focus --window for non-git window failed: code=%d err=%+v", fcode, fr.Error)
	}
	if got := support.ClientWindow(env, env.Socket1, cc.Name); got != wPlain {
		t.Fatalf("client window after focus --window = %s, want %s", got, wPlain)
	}
	if tag := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", wPlain, "-qv", "@muxgrove_window_workspace")); tag != "" {
		t.Fatalf("focus --window tagged external window: %q", tag)
	}

	beforeCount := countSessionWindowsAll(env)
	missFr, missCode, _ := env.RunCLI(t, []string{"focus", "--window", "@999999", "--client", cc.Name}, support.CLIOptions{Socket: env.Socket1})
	if missCode == 0 || missFr.OK {
		t.Fatalf("focus --window for nonexistent window unexpectedly succeeded")
	}
	if afterCount := countSessionWindowsAll(env); afterCount != beforeCount {
		t.Fatalf("failed focus --window created/closed windows: before=%d after=%d", beforeCount, afterCount)
	}
}

func countSessionWindowsAll(env *support.Env) int {
	out := strings.TrimSpace(env.MustTmux(env.Socket1, "list-windows", "-a", "-F", "#{window_id}"))
	if out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}

func TestGlobalListSelfRegistersLiveNvimProjects(t *testing.T) {
	nvimBin := findRealNvim(t)
	env := support.NewEnv(t)
	repoA := env.NewRepo("list-auto-a")
	repoB := env.NewRepo("list-auto-b")
	repoShell := env.NewRepo("list-auto-shell")
	wtA := filepath.Join(env.Root, "list-auto-a-wt")
	support.Git(repoA, env.BaseEnv(), "worktree", "add", "-q", wtA, "-b", "feat/wt")

	// Shell-only window in an unregistered git repo must NOT trigger registration via list.
	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "la-shell", "-c", repoShell, "sleep", "600")
	shWin := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", "la-shell", "#{window_id}"))
	t.Cleanup(func() { _, _, _ = env.Tmux(env.Socket1, "kill-window", "-t", shWin) })

	startNvimWin := func(sessName, cwd string) string {
		t.Helper()
		env.MustTmux(env.Socket1, "new-session", "-d", "-s", sessName, "-c", cwd, nvimBin, "--headless", "-u", "NONE", "-i", "NONE")
		win := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", sessName, "#{window_id}"))
		t.Cleanup(func() { _, _, _ = env.Tmux(env.Socket1, "kill-window", "-t", win) })
		return win
	}
	wB := startNvimWin("la-b", repoB)
	wAwt := startNvimWin("la-a-wt", wtA)

	// Wait until live windows sees both nvim panes as nvim command.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		r, code, _ := env.RunCLI(t, []string{"windows", "--scope", "global"}, support.CLIOptions{Socket: env.Socket1, WorkDir: env.Root})
		seen := 0
		if code == 0 {
			b, _ := json.Marshal(r.Result)
			var out app.WindowListResult
			_ = json.Unmarshal(b, &out)
			for _, w := range out.Windows {
				if w.WindowID == wB || w.WindowID == wAwt {
					seen++
				}
			}
		}
		if seen == 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	samePath := func(a, b string) bool {
		ra, ea := filepath.EvalSymlinks(a)
		rb, eb := filepath.EvalSymlinks(b)
		if ea == nil && eb == nil {
			return ra == rb
		}
		return a == b
	}

	// No project add was ever run: the FIRST list --global must contain all registered-by-nvim projects and worktrees.
	r, code, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{Socket: env.Socket1, WorkDir: env.Root})
	if code != 0 || !r.OK {
		t.Fatalf("list --global failed: code=%d err=%+v", code, r.Error)
	}
	b, _ := json.Marshal(r.Result)
	var lr app.ListResult
	if err := json.Unmarshal(b, &lr); err != nil {
		t.Fatal(err)
	}
	hasB, hasWtA, hasMainA, hasShell := false, false, false, false
	for _, w := range lr.Workspaces {
		if samePath(w.Path, repoB) {
			hasB = true
		}
		if samePath(w.Path, wtA) {
			hasWtA = true
		}
		if samePath(w.Path, repoA) {
			hasMainA = true
		}
		if samePath(w.Path, repoShell) {
			hasShell = true
		}
	}
	if !hasB || !hasWtA || !hasMainA || hasShell {
		t.Fatalf("first global list incomplete: hasB=%v hasWtA=%v hasMainA=%v hasShell=%v (workspaces=%d, warnings=%v)",
			hasB, hasWtA, hasMainA, hasShell, len(lr.Workspaces), r.Warnings)
	}

	// Repeat query must be idempotent and return the exact same workspace set.
	r2, code2, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{Socket: env.Socket1, WorkDir: env.Root})
	if code2 != 0 {
		t.Fatalf("second list failed")
	}
	b2, _ := json.Marshal(r2.Result)
	var lr2 app.ListResult
	_ = json.Unmarshal(b2, &lr2)
	if len(lr2.Workspaces) != len(lr.Workspaces) || len(lr2.Projects) != len(lr.Projects) {
		t.Fatalf("non-idempotent global list: first p=%d w=%d second p=%d w=%d",
			len(lr.Projects), len(lr.Workspaces), len(lr2.Projects), len(lr2.Workspaces))
	}
}
