package tests

import (
	"strings"
	"testing"

	"muxgrove/tests/support"
)

func TestWindowRemainOnExitFailedCleanQuitAndRepair(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("remain-repo")
	writeWindowTestTemplate(t, env) // template wtest: editor + helper roles
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	wsID := workspaceIDByPath(t, env, repo)

	r1, c1, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--template", "wtest", "--background"}, support.CLIOptions{WorkDir: repo})
	if c1 != 0 || !r1.OK {
		t.Fatalf("open window failed: %+v", r1.Error)
	}
	o1 := openResult(t, r1)
	roe := strings.TrimSpace(env.MustTmux(env.Socket1, "show-option", "-w", "-t", o1.WindowID, "-qv", "remain-on-exit"))
	if roe != "failed" {
		t.Fatalf("expected remain-on-exit=failed, got %q", roe)
	}

	// Simulate user quitting editor cleanly (exit 0) via respawn-pane with a command that exits 0.
	env.MustTmux(env.Socket1, "respawn-pane", "-k", "-t", o1.Panes["editor"], "true")
	waitFor(t, "editor pane closed on exit 0", func() bool {
		out := env.MustTmux(env.Socket1, "list-panes", "-t", o1.WindowID, "-F", "#{pane_id}\t#{@muxgrove_role}\t#{pane_dead}")
		return !strings.Contains(out, o1.Panes["editor"]+"\teditor")
	})

	// Surviving helper pane must still be alive and unchanged.
	outNow := env.MustTmux(env.Socket1, "list-panes", "-t", o1.WindowID, "-F", "#{pane_id}")
	if !strings.Contains(outNow, o1.Panes["helper"]) {
		t.Fatalf("helper pane was lost when editor exited cleanly: %s", outNow)
	}

	// Reopen reuses same tagged window, preserves helper pane and restores editor pane (not dead).
	r2, c2, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--background"}, support.CLIOptions{WorkDir: repo})
	if c2 != 0 || !r2.OK {
		t.Fatalf("repair reopen failed: code=%d err=%+v", c2, r2.Error)
	}
	o2 := openResult(t, r2)
	if !o2.Reused || o2.WindowID != o1.WindowID {
		t.Fatalf("expected same window reused: %+v", o2)
	}
	if o2.Panes["helper"] != o1.Panes["helper"] {
		t.Fatalf("helper pane was restarted/replaced during repair: before=%s after=%s", o1.Panes["helper"], o2.Panes["helper"])
	}
	if o2.Panes["editor"] == "" || o2.Panes["editor"] == o1.Panes["editor"] {
		t.Fatalf("editor role was not restored as a fresh pane: %+v", o2.Panes)
	}
	dead := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", o2.Panes["editor"], "#{pane_dead}"))
	if dead != "0" {
		t.Fatalf("restored editor pane is dead: %s", dead)
	}
}
