package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"muxgrove/internal/agent"
	"muxgrove/internal/app"
	"muxgrove/tests/support"
)

func writeTestExecScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAgentExitNeverDeadOrClosesAndRelaunches(t *testing.T) {
	for _, placement := range []string{"window", "session"} {
		t.Run(placement, func(t *testing.T) {
			env := support.NewEnv(t)
			repo := env.NewRepo("agent-exit-repo")
			cfgDir := filepath.Join(env.XDGConf, "muxgrove")
			os.MkdirAll(cfgDir, 0o755)
			cfg := `
default_template = "agexit"
[templates.agexit]
[[templates.agexit.windows]]
name = "dev"
[[templates.agexit.windows.panes]]
role = "editor"
command = ["sleep", "600"]
focus = true
[[templates.agexit.windows.panes]]
role = "claude"
provider = "claude"
command = ["sleep", "300"]
[templates.agexit.windows.panes.split]
target = "editor"
direction = "right"
size = 40
`
			if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644); err != nil {
				t.Fatal(err)
			}
			env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
			wsID := workspaceIDByPath(t, env, repo)

			r1, c1, _ := env.RunCLI(t, []string{"open", wsID, "--placement", placement, "--template", "agexit", "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
			if c1 != 0 || !r1.OK {
				t.Fatalf("open failed: code=%d err=%+v", c1, r1.Error)
			}
			o1 := openResult(t, r1)
			clPane := o1.Panes["claude"]
			edPane := o1.Panes["editor"]
			if clPane == "" {
				t.Fatalf("no claude pane in %+v", o1.Panes)
			}

			paneField := func(format string) (string, int) {
				out, _, code := env.Tmux(env.Socket1, "display-message", "-p", "-t", clPane, format)
				return strings.TrimSpace(out), code
			}
			waitShellFallback := func() {
				t.Helper()
				deadline := time.Now().Add(6 * time.Second)
				last := ""
				for time.Now().Before(deadline) {
					out, _, code := env.Tmux(env.Socket1, "display-message", "-p", "-t", clPane, "#{pane_dead}\t#{@muxgrove_shell_fallback}\t#{pane_current_command}")
					last = strings.TrimSpace(out)
					f := strings.Split(last, "\t")
					if code == 0 && len(f) >= 3 && f[0] == "0" && f[1] == "1" {
						return
					}
					time.Sleep(40 * time.Millisecond)
				}
				t.Fatalf("agent pane %s did not reach alive fallback shell: last=%q", clPane, last)
			}
			waitAgentActive := func() {
				t.Helper()
				deadline := time.Now().Add(6 * time.Second)
				last := ""
				for time.Now().Before(deadline) {
					out, _, code := env.Tmux(env.Socket1, "display-message", "-p", "-t", clPane, "#{pane_dead}\t#{@muxgrove_shell_fallback}")
					last = strings.TrimSpace(out)
					f := strings.Split(last, "\t")
					if code == 0 && len(f) >= 2 && f[0] == "0" && f[1] == "0" {
						return
					}
					time.Sleep(40 * time.Millisecond)
				}
				t.Fatalf("agent pane %s not active after launch: last=%q", clPane, last)
			}

			scriptDir := filepath.Join(env.Root, "agent-scripts")
			os.MkdirAll(scriptDir, 0o755)
			argLog := filepath.Join(scriptDir, "argv.txt")
			exit7Bin := writeTestExecScript(t, scriptDir, "claude-exit7", `printf '%s\n' "$@" > "`+argLog+`"; exit 7`)
			exit0Bin := writeTestExecScript(t, scriptDir, "claude-exit0", `printf '%s\n' "$@" > "`+argLog+`"; exit 0`)
			longBin := writeTestExecScript(t, scriptDir, "claude-long", `sleep 30`)

			// 1. Non-zero exit (like Claude trust cancel exit 1) via agent launch -> alive shell, not dead, pane not closed.
			rl, lc, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task-role", "claude", "--task", "task-seven", "--claude-bin", exit7Bin, "--force-resend"}, support.CLIOptions{Socket: env.Socket1})
			if lc != 0 || !rl.OK {
				t.Fatalf("agent launch exit7 failed: code=%d err=%+v", lc, rl.Error)
			}
			waitShellFallback()
			if b, err := os.ReadFile(argLog); err != nil || !strings.Contains(string(b), "task-seven") {
				t.Fatalf("agent argv did not pass through wrapper cleanly: b=%q err=%v", string(b), err)
			}
			if cwd, _ := paneField("#{pane_current_path}"); cwd == "" {
				t.Fatalf("pane_current_path empty after fallback shell")
			}

			// 2. ProcessAlive must be false in resume-options and agent status while pane sits in fallback shell.
			// (resume-options and agent status bindings are session-placement concepts.)
			if placement == "session" {
				ro, rc, _ := env.RunCLI(t, []string{"agent", "resume-options", "--workspace", wsID}, support.CLIOptions{Socket: env.Socket1})
				if rc != 0 || !ro.OK {
					t.Fatalf("resume-options failed: code=%d err=%+v", rc, ro.Error)
				}
				rob, _ := json.Marshal(ro.Result)
				var rres struct {
					Options []agent.ResumeRoleOption `json:"options"`
				}
				if err := json.Unmarshal(rob, &rres); err != nil {
					t.Fatal(err)
				}
				foundOpt := false
				for _, opt := range rres.Options {
					if opt.Role == "claude" {
						foundOpt = true
						if opt.ProcessAlive {
							t.Fatalf("exited agent in fallback shell reported ProcessAlive=true: %+v", opt)
						}
					}
				}
				if !foundOpt {
					t.Fatalf("no claude option in resume-options: %+v", rres.Options)
				}
				rs, sc, _ := env.RunCLI(t, []string{"agent", "status", "--project", repo}, support.CLIOptions{Socket: env.Socket1})
				if sc == 0 && rs.OK {
					sb, _ := json.Marshal(rs.Result)
					var sres struct {
						Items []struct {
							WorkspaceID  string `json:"workspace_id"`
							Role         string `json:"role"`
							ProcessAlive bool   `json:"process_alive"`
							Status       string `json:"status"`
						} `json:"items"`
					}
					_ = json.Unmarshal(sb, &sres)
					for _, it := range sres.Items {
						if it.WorkspaceID == wsID && it.Role == "claude" && it.ProcessAlive {
							t.Fatalf("agent status reported process_alive=true for fallback shell: %+v", it)
						}
					}
				}
			}

			// 3. Reopen workspace while agent pane is in fallback shell -> respawns agent in place (same pane ID).
			r2, c2, _ := env.RunCLI(t, []string{"open", wsID, "--placement", placement, "--template", "agexit", "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
			if c2 != 0 || !r2.OK {
				t.Fatalf("reopen failed: code=%d err=%+v", c2, r2.Error)
			}
			o2 := openResult(t, r2)
			if o2.WindowID != o1.WindowID || o2.Panes["claude"] != clPane {
				t.Fatalf("reopen replaced window/pane instead of respawning in place: before win=%s pane=%s after win=%s pane=%s", o1.WindowID, clPane, o2.WindowID, o2.Panes["claude"])
			}
			waitAgentActive()

			// 4. Clean exit (exit 0) must NOT close the agent pane under remain-on-exit=failed.
			rl0, lc0, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task-role", "claude", "--task", "task-zero", "--claude-bin", exit0Bin, "--force-resend"}, support.CLIOptions{Socket: env.Socket1})
			if lc0 != 0 || !rl0.OK {
				t.Fatalf("agent launch exit0 failed: code=%d err=%+v", lc0, rl0.Error)
			}
			waitShellFallback()
			if dead, _ := paneField("#{pane_dead}"); dead != "0" {
				t.Fatalf("exit 0 pane reported dead=%s", dead)
			}

			// 5. Ctrl+C (SIGINT to foreground process group) on a running agent must not kill wrapper into dead pane.
			rlL, lcL, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task-role", "claude", "--task", "task-long", "--claude-bin", longBin, "--force-resend"}, support.CLIOptions{Socket: env.Socket1})
			if lcL != 0 || !rlL.OK {
				t.Fatalf("agent launch long failed: code=%d err=%+v", lcL, rlL.Error)
			}
			waitAgentActive()
			time.Sleep(150 * time.Millisecond)
			env.MustTmux(env.Socket1, "send-keys", "-t", clPane, "C-c")
			waitShellFallback()
			if role := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", clPane, "#{@muxgrove_role}")); role != "claude" {
				t.Fatalf("role tag lost after exit/respawn: %q", role)
			}
			if prov := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", clPane, "#{@muxgrove_provider}")); prov != "claude" {
				t.Fatalf("provider tag lost: %q", prov)
			}
			if _, _, code := env.Tmux(env.Socket1, "display-message", "-p", "-t", edPane, "#{pane_id}"); code != 0 {
				t.Fatalf("editor pane lost during agent exit cycles")
			}
		})
	}
}

func TestWrappedEditorPaneDetectedInWindowsJump(t *testing.T) {
	nvimBin := findRealNvim(t)
	env := support.NewEnv(t)
	repo := env.NewRepo("wrapped-editor-repo")
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	cfg := `
default_template = "wnv"
[templates.wnv]
[[templates.wnv.windows]]
name = "dev"
[[templates.wnv.windows.panes]]
role = "editor"
command = ["` + nvimBin + `", "--headless", "-u", "NONE", "-i", "NONE"]
focus = true
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo})
	wsID := workspaceIDByPath(t, env, repo)

	r, code, _ := env.RunCLI(t, []string{"open", wsID, "--placement", "window", "--template", "wnv", "--background"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
	if code != 0 || !r.OK {
		t.Fatalf("open failed: code=%d err=%+v", code, r.Error)
	}
	o := openResult(t, r)
	edPane := o.Panes["editor"]

	// pane_current_command reports the wrapper shell, but Jump must find nvim via process tree.
	foundInWindows := false
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		wr, wc, _ := env.RunCLI(t, []string{"windows", "--scope", "global"}, support.CLIOptions{Socket: env.Socket1, WorkDir: repo})
		if wc == 0 {
			b, _ := json.Marshal(wr.Result)
			var out app.WindowListResult
			if json.Unmarshal(b, &out) == nil {
				for _, w := range out.Windows {
					if w.WindowID == o.WindowID && w.PaneID == edPane {
						foundInWindows = true
					}
				}
			}
		}
		if foundInWindows {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !foundInWindows {
		t.Fatalf("wrapped editor pane running nvim was missing from windows --scope global (window=%s pane=%s)", o.WindowID, edPane)
	}
}
