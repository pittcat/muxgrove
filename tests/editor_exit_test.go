package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"muxgrove/tests/support"
)

// Quitting the editor cleanly must never tear down the tmux pane/window/session
// or detach attached clients. Instead the editor pane stays alive as a shell in
// the worktree.
func TestEditorExitKeepsTmuxEnvironmentAlive(t *testing.T) {
	pyBin, lookErr := exec.LookPath("python3")
	if lookErr != nil {
		t.Skip("python3 required as fake editor binary")
	}
	for _, placement := range []string{"session", "window"} {
		t.Run(placement, func(t *testing.T) {
			env := support.NewEnv(t)
			repo := env.NewRepo("edexit")

			cfgDir := filepath.Join(env.XDGConf, "muxgrove")
			os.MkdirAll(cfgDir, 0o755)
			cfg := `
default_template = "edexit"
[templates.edexit]
[[templates.edexit.windows]]
name = "dev"
[[templates.edexit.windows.panes]]
role = "editor"
command = [` + luaQuoteTOML(pyBin) + `, "-u", "-c", "import sys; sys.stdin.readline()"]
focus = true
`
			os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644)

			env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
			wsID := workspaceIDByPath(t, env, repo)

			args := []string{"open", wsID, "--placement", placement, "--template", "edexit", "--background"}
			r, code, _ := env.RunCLI(t, args, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
			if code != 0 || !r.OK {
				t.Fatalf("open failed: code=%d err=%+v", code, r.Error)
			}
			o := openResult(t, r)
			edPane := o.Panes["editor"]
			if edPane == "" {
				t.Fatalf("no editor pane in open result: %+v", o.Panes)
			}

			// Wait until python editor process is actually running in the pane.
			t0 := time.Now()
			for time.Now().Sub(t0) < 4*time.Second {
				out, _, c := env.Tmux(env.Socket1, "display-message", "-p", "-t", edPane, "#{pane_dead}\t#{pane_current_command}")
				if c == 0 {
					cmd := strings.TrimSpace(strings.SplitN(strings.TrimSpace(out), "\t", 2)[1])
					if strings.Contains(strings.ToLower(cmd), "python") {
						break
					}
				}
				time.Sleep(30 * time.Millisecond)
			}

			ctrl := env.NewControlClient(env.Socket1, o.SessionID)
			env.MustTmux(env.Socket1, "send-keys", "-t", edPane, "-l", "quit")
			env.MustTmux(env.Socket1, "send-keys", "-t", edPane, "Enter")

			// Poll without fatal so a killed pane/session produces a clear assertion failure.
			deadline := time.Now().Add(5 * time.Second)
			shellAlive := false
			lastInfo := ""
			for time.Now().Before(deadline) {
				out, _, c := env.Tmux(env.Socket1, "display-message", "-p", "-t", edPane, "#{pane_dead}\t#{pane_current_command}")
				if c != 0 {
					lastInfo = "pane gone: " + out
					break
				}
				lastInfo = strings.TrimSpace(out)
				f := strings.Split(lastInfo, "\t")
				if len(f) >= 2 && f[0] == "0" && (f[1] == "bash" || f[1] == "zsh" || f[1] == "sh") {
					shellAlive = true
					break
				}
				time.Sleep(50 * time.Millisecond)
			}

			if !shellAlive {
				t.Fatalf("editor pane did not stay alive as shell after clean editor exit (last=%q); window=%s session=%s", lastInfo, o.WindowID, o.SessionID)
			}
			if _, _, c := env.Tmux(env.Socket1, "display-message", "-p", "-t", o.WindowID, "#{window_id}"); c != 0 {
				t.Fatalf("window %s was destroyed after editor exit", o.WindowID)
			}
			if _, _, c := env.Tmux(env.Socket1, "has-session", "-t", o.SessionID); c != 0 {
				t.Fatalf("session %s was destroyed after editor exit", o.SessionID)
			}
			if role := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", edPane, "#{@muxgrove_role}")); role != "editor" {
				t.Fatalf("editor role tag lost: %q", role)
			}
			clientsOut := env.MustTmux(env.Socket1, "list-clients", "-F", "#{client_name}")
			if !strings.Contains(clientsOut, ctrl.Name) {
				t.Fatalf("attached client %s was detached/kicked after editor exit: clients=%q", ctrl.Name, clientsOut)
			}

			r2, code2, _ := env.RunCLI(t, []string{"open", wsID, "--placement", placement, "--template", "edexit", "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
			if code2 != 0 || !r2.OK {
				t.Fatalf("reopen after editor exit failed: code=%d err=%+v", code2, r2.Error)
			}
			o2 := openResult(t, r2)
			if o2.Panes["editor"] != edPane || o2.WindowID != o.WindowID {
				t.Fatalf("reopen did not reuse surviving pane/window: before pane=%s win=%s after %+v", edPane, o.WindowID, o2.Panes)
			}
		})
	}
}
