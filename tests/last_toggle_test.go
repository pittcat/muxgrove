package tests

import (
	"testing"

	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func TestLastAlternatesBetweenTwoLocationsAndErrorsWhenEmpty(t *testing.T) {
	env := support.NewEnv(t)
	repoA := env.NewRepo("last-repo-a")
	repoB := env.NewRepo("last-repo-b")
	env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{WorkDir: repoA})
	env.RunCLI(t, []string{"project", "add", repoB}, support.CLIOptions{WorkDir: repoB})
	wsA := workspaceIDByPath(t, env, repoA)
	wsB := workspaceIDByPath(t, env, repoB)

	rA, cA, _ := env.RunCLI(t, []string{"open", wsA, "--background"}, support.CLIOptions{})
	if cA != 0 || !rA.OK {
		t.Fatalf("background open A failed: %+v", rA.Error)
	}
	sessA := openResult(t, rA).SessionID

	// Fresh client with zero visits -> last returns not_found and does not move client.
	ccEmpty := env.NewControlClient(env.Socket1, sessA)
	s0, p0 := support.ClientSessionPane(env, env.Socket1, ccEmpty.Name)
	le, lc, _ := env.RunCLI(t, []string{"last", "--client", ccEmpty.Name}, support.CLIOptions{})
	if lc == cli.ExitOK || le.OK || le.Error == nil || le.Error.Code != cli.CodeNotFound {
		t.Fatalf("expected not_found for empty last history, got code=%d env=%+v", lc, le)
	}
	s0After, p0After := support.ClientSessionPane(env, env.Socket1, ccEmpty.Name)
	if s0After != s0 || p0After != p0 {
		t.Fatalf("empty-history last moved client: before=%s/%s after=%s/%s", s0, p0, s0After, p0After)
	}

	// Control client on A -> foreground open B -> repeated last must alternate A, B, A, B.
	cc := env.NewControlClient(env.Socket1, sessA)
	origSessA, origPaneA := support.ClientSessionPane(env, env.Socket1, cc.Name)
	if origSessA != sessA {
		t.Fatalf("client not on session A")
	}

	rB, cB, _ := env.RunCLI(t, []string{"open", wsB, "--client", cc.Name}, support.CLIOptions{})
	if cB != 0 || !rB.OK {
		t.Fatalf("foreground open B failed: %+v", rB.Error)
	}
	sessB := openResult(t, rB).SessionID
	_, paneB := support.ClientSessionPane(env, env.Socket1, cc.Name)
	if sessB == sessA {
		t.Fatalf("expected distinct session B")
	}

	wantStates := []struct {
		sess string
		pane string
	}{
		{sessA, origPaneA},
		{sessB, paneB},
		{sessA, origPaneA},
		{sessB, paneB},
	}
	for i, want := range wantStates {
		lr, lc, _ := env.RunCLI(t, []string{"last", "--client", cc.Name}, support.CLIOptions{})
		if lc != cli.ExitOK || !lr.OK {
			t.Fatalf("last #%d failed: code=%d env=%+v", i+1, lc, lr.Error)
		}
		gs, gp := support.ClientSessionPane(env, env.Socket1, cc.Name)
		if gs != want.sess || gp != want.pane {
			t.Fatalf("last #%d landed at %s/%s, want %s/%s", i+1, gs, gp, want.sess, want.pane)
		}
	}
}
