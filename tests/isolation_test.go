package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func TestDoctorValidJSONWhenTmuxMissing(t *testing.T) {
	env := support.NewEnv(t)
	fakeBin := filepath.Join(env.Root, "bin-no-tmux")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a git shim only so tmux is definitely absent.
	gitPath, err := execLookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	sym := filepath.Join(fakeBin, "git")
	if err := os.Symlink(gitPath, sym); err != nil {
		t.Fatal(err)
	}
	rep, code, stderr := env.RunCLI(t, []string{"doctor"}, support.CLIOptions{
		ExtraEnv: []string{"PATH=" + fakeBin},
	})
	// ExtraEnv appended after BaseEnv means PATH appears twice; ensure BaseEnv PATH is overridden.
	_ = stderr
	if code != cli.ExitOK || !rep.OK {
		t.Fatalf("doctor should succeed with degraded report, got code=%d env=%+v", code, rep)
	}
	resBytes, _ := json.Marshal(rep.Result)
	var report app.DoctorReport
	if err := json.Unmarshal(resBytes, &report); err != nil {
		t.Fatal(err)
	}
	if !report.Degraded {
		t.Fatalf("expected degraded report when tmux missing: %+v", report)
	}
	if report.Capabilities["tmux"].Available {
		t.Fatalf("tmux should be marked unavailable: %+v", report.Capabilities["tmux"])
	}
	if !strings.Contains(strings.Join(rep.Warnings, " "), "tmux") {
		t.Fatalf("expected tmux warning, got %v", rep.Warnings)
	}
}

func execLookPath(bin string) (string, error) {
	return exec.LookPath(bin)
}

func TestFailureCleanupPreservesExitCodeAndStderr(t *testing.T) {
	env := support.NewEnv(t)
	bin := support.Binary(t)
	// Cleanup via explicit isolated socket kill: original failure exit code and stderr must survive.
	_ = bin
	var stdout, stderr bytes.Buffer
	cleanupDone := false
	resPath := filepath.Join(env.Root, "partial-resource")
	if err := os.WriteFile(resPath, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	handlers := map[string]app.HandlerFunc{
		"boom": func(ctx context.Context, inv *app.Invocation) (any, []string, error) {
			defer func() {
				if removeErr := os.Remove(resPath); removeErr != nil {
					cleanupDone = false
				} else {
					cleanupDone = true
				}
			}()
			inv.Stderr.Write([]byte("diagnostic detail from failing stage\n"))
			return map[string]any{"partial": true}, nil, &cli.AppError{
				Code:    cli.CodePartial,
				Message: "stage 2 failed",
				Phase:   "layout",
				Exit:    cli.ExitPartial,
				Partial: true,
			}
		},
	}
	code := app.ExecuteWithHandlers(context.Background(), []string{"--json", "boom"}, strings.NewReader(""), &stdout, &stderr, handlers)
	if code != cli.ExitPartial {
		t.Fatalf("expected exit %d, got %d", cli.ExitPartial, code)
	}
	if !cleanupDone {
		if _, err := os.Stat(resPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cleanup did not remove partial resource: %v", err)
		}
		t.Fatal("cleanup flag not set")
	}
	if !strings.Contains(stderr.String(), "diagnostic detail from failing stage") {
		t.Fatalf("stderr lost during cleanup: %q", stderr.String())
	}
	var envOut cli.Envelope
	if err := json.Unmarshal(stdout.Bytes(), &envOut); err != nil {
		t.Fatal(err)
	}
	if envOut.Error == nil || envOut.Error.Phase != "layout" || envOut.Phase != "layout" {
		t.Fatalf("expected phase info in envelope: %+v", envOut)
	}
}

func TestExplicitSocketIsolation(t *testing.T) {
	env := support.NewEnv(t)
	env.StartServer(env.Socket1, "one")
	env.StartServer(env.Socket2, "two")

	// Parent has TMUX pointing at socket2; explicit --socket socket1 must win.
	rep, code, _ := env.RunCLI(t, []string{"doctor"}, support.CLIOptions{
		Socket:   env.Socket1,
		ExtraEnv: []string{"TMUX=" + env.Socket2 + ",99999,0", "TMUX_TMPDIR=/tmp/nonexistent"},
	})
	if code != 0 || !rep.OK {
		t.Fatalf("doctor failed: %+v", rep)
	}
	resBytes, _ := json.Marshal(rep.Result)
	var report app.DoctorReport
	if err := json.Unmarshal(resBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Socket != env.Socket1 {
		t.Fatalf("expected socket1 %s, got %s", env.Socket1, report.Socket)
	}

	// Sessions on socket2 unchanged.
	out := env.MustTmux(env.Socket2, "list-sessions", "-F", "#{session_name}")
	if strings.TrimSpace(out) != "two" {
		t.Fatalf("side server session changed: %q", out)
	}
}

func TestUnknownCommandKeepsProtocolAndStderr(t *testing.T) {
	env := support.NewEnv(t)
	rep, code, _ := env.RunCLI(t, []string{"does-not-exist"}, support.CLIOptions{})
	if code != cli.ExitInvalid || rep.OK || rep.Error == nil {
		t.Fatalf("expected invalid input exit, got code=%d env=%+v", code, rep)
	}
	if rep.Version != cli.ProtocolVersion {
		t.Fatalf("expected protocol v1, got %d", rep.Version)
	}
}
