package tests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func setupFakeProviders(t *testing.T, env *support.Env) string {
	t.Helper()
	binDir := filepath.Join(env.Root, "fakebin")
	os.MkdirAll(binDir, 0o755)
	mk := func(name, script string) {
		p := filepath.Join(binDir, name)
		os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755)
	}
	mk("fake-editor", "echo start-$PWD >> \"$COUNT_DIR/editor.count\"\nsleep 600")
	mk("fake-claude", "echo start-$PWD >> \"$COUNT_DIR/claude.count\"\nsleep 600")
	mk("fake-codex", "echo start-$PWD >> \"$COUNT_DIR/codex.count\"\nsleep 600")
	return binDir
}

func writeProjectTemplate(repo string) string {
	// Build clean TOML without empty split table syntax.
	toml := fmt.Sprintf(`
default_template = "flow"

[templates.flow.init]
copy = [".env.example:.env"]
symlink = [".env:.env-link"]
hooks = ["echo hook-run >> hook-count.txt"]
pre_stop = ["echo pre-stop >> pre-stop-count.txt"]
pre_remove = ["echo pre-remove >> pre-remove-count.txt"]

[templates.flow]
[[templates.flow.windows]]
name = "dev"
[[templates.flow.windows.panes]]
role = "editor"
command = ["fake-editor"]
focus = true

[[templates.flow.windows.panes]]
role = "claude"
command = ["fake-claude"]
[templates.flow.windows.panes.split]
target = "editor"
direction = "right"
size = 35

[[templates.flow.windows]]
name = "tools"
[[templates.flow.windows.panes]]
role = "worker"
command = ["fake-codex"]
cwd = "sub dir"
`)
	os.WriteFile(filepath.Join(repo, ".muxgrove.toml"), []byte(toml), 0o644)
	return "flow"
}

func TestTemplateTrustPreviewProvisionAndRepair(t *testing.T) {
	env := support.NewEnv(t)
	fakeBin := setupFakeProviders(t, env)
	repo := env.NewRepo("tmpl-proj")
	os.MkdirAll(filepath.Join(repo, "sub dir"), 0o755)
	os.WriteFile(filepath.Join(repo, ".env.example"), []byte("SECRET=1\n"), 0o644)
	support.Git(repo, env.BaseEnv(), "add", ".env.example")
	support.Git(repo, env.BaseEnv(), "commit", "-q", "-m", "add env example")
	countDir := filepath.Join(env.Root, "counts")
	os.MkdirAll(countDir, 0o755)
	writeProjectTemplate(repo)

	extraEnv := []string{"COUNT_DIR=" + countDir, "PATH=" + fakeBin + ":" + os.Getenv("PATH")}

	// Sync project so default_template etc known.
	pr, pc, _ := env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	pid := pr.Result.(map[string]any)["project"].(map[string]any)["project_id"]
	_ = pc
	wsID := workspaceIDByPath(t, env, repo)

	// 1. Untrusted project template open -> trust_required (exit 3), no side effects.
	rOpen, cOpen, _ := env.RunCLI(t, []string{"open", wsID, "--template", "flow", "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if cOpen != cli.ExitConflict || rOpen.Error == nil || rOpen.Error.Code != cli.CodeTrustRequired {
		t.Fatalf("expected trust_required, got code=%d env=%+v", cOpen, rOpen.Error)
	}
	if _, err := os.Stat(filepath.Join(repo, ".env")); !os.IsNotExist(err) {
		t.Fatalf(".env created for untrusted template")
	}
	if _, err := os.Stat(filepath.Join(repo, "hook-count.txt")); !os.IsNotExist(err) {
		t.Fatalf("hook ran for untrusted template")
	}
	sessBefore, _, _ := env.Tmux(env.Socket1, "list-sessions", "-F", "#{session_id}")
	if strings.TrimSpace(sessBefore) != "" {
		t.Fatalf("sessions created despite untrusted template: %s", sessBefore)
	}

	// 2. Preview is pure: no files, hooks or tmux sessions created.
	rPrev, cPrev, _ := env.RunCLI(t, []string{"template", "preview", "--template", "flow"}, support.CLIOptions{WorkDir: repo, ExtraEnv: extraEnv})
	if cPrev != 0 || !rPrev.OK {
		t.Fatalf("preview failed: %+v", rPrev.Error)
	}
	prevMap := rPrev.Result.(map[string]any)
	if prevMap["trusted"].(bool) {
		t.Fatalf("preview should say trusted=false")
	}
	pv := prevMap["preview"].(map[string]any)
	panesArr := pv["panes"].([]any)
	if len(panesArr) != 3 {
		t.Fatalf("expected 3 panes in preview, got %d", len(panesArr))
	}
	if _, err := os.Stat(filepath.Join(repo, ".env")); !os.IsNotExist(err) {
		t.Fatalf("preview created .env")
	}
	if sb, _, _ := env.Tmux(env.Socket1, "list-sessions", "-F", "#{session_id}"); strings.TrimSpace(sb) != "" {
		t.Fatalf("preview created sessions")
	}

	// 3. Trust project config and open.
	rt, ct, _ := env.RunCLI(t, []string{"template", "trust", "--project", pid.(string)}, support.CLIOptions{ExtraEnv: extraEnv})
	if ct != 0 || !rt.OK {
		t.Fatalf("trust failed: %+v", rt.Error)
	}
	ro, co, _ := env.RunCLI(t, []string{"open", wsID, "--template", "flow", "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if co != 0 {
		b, _ := json.Marshal(ro)
		t.Fatalf("trusted open failed: %s", b)
	}
	ores := openResult(t, ro)
	if len(ores.Panes) != 3 || ores.Panes["editor"] == "" || ores.Panes["claude"] == "" || ores.Panes["worker"] == "" {
		t.Fatalf("expected 3 role panes, got %+v", ores.Panes)
	}

	// Verify files, symlink, hook executed once, cwd of worker = sub dir, windows = 2.
	if b, err := os.ReadFile(filepath.Join(repo, ".env")); err != nil || string(b) != "SECRET=1\n" {
		t.Fatalf(".env not copied: %v %s", err, b)
	}
	if target, err := os.Readlink(filepath.Join(repo, ".env-link")); err != nil || target != filepath.Join(repo, ".env") {
		t.Fatalf("symlink wrong: %s %v", target, err)
	}
	hookB, _ := os.ReadFile(filepath.Join(repo, "hook-count.txt"))
	if strings.Count(string(hookB), "hook-run") != 1 {
		t.Fatalf("expected hook once, got %q", string(hookB))
	}
	wins := env.MustTmux(env.Socket1, "list-windows", "-t", ores.SessionID, "-F", "#{window_name}")
	if len(strings.Fields(strings.TrimSpace(wins))) != 2 {
		t.Fatalf("expected 2 windows, got %q", wins)
	}
	// Check worker cwd and MY env.
	workerCWD := env.MustTmux(env.Socket1, "display-message", "-p", "-t", ores.Panes["worker"], "#{pane_current_path}")
	if strings.TrimSpace(workerCWD) != filepath.Join(repo, "sub dir") {
		t.Fatalf("worker cwd wrong: %q", workerCWD)
	}

	waitFor(t, "editor and claude initially started", func() bool {
		b1, _ := os.ReadFile(filepath.Join(countDir, "editor.count"))
		b2, _ := os.ReadFile(filepath.Join(countDir, "claude.count"))
		return strings.Count(string(b1), "start-") == 1 && strings.Count(string(b2), "start-") == 1
	})
	// Modify .env to simulate user edits; reopen must NOT re-init or repeat hooks.
	os.WriteFile(filepath.Join(repo, ".env"), []byte("USER_EDITED=1\n"), 0o644)
	ro2, co2, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if co2 != 0 {
		t.Fatalf("reopen failed: %+v", ro2.Error)
	}
	ores2 := openResult(t, ro2)
	if !ores2.Reused || ores2.Panes["claude"] != ores.Panes["claude"] {
		t.Fatalf("reopen did not reuse live panes: %+v vs %+v", ores.Panes, ores2.Panes)
	}
	bEnv, _ := os.ReadFile(filepath.Join(repo, ".env"))
	if string(bEnv) != "USER_EDITED=1\n" {
		t.Fatalf("reopen overwrote user .env: %q", string(bEnv))
	}
	hookB2, _ := os.ReadFile(filepath.Join(repo, "hook-count.txt"))
	if string(hookB) != string(hookB2) {
		t.Fatalf("hook re-ran on reopen")
	}
	waitFor(t, "one editor start recorded", func() bool {
		b, _ := os.ReadFile(filepath.Join(countDir, "editor.count"))
		return strings.Count(string(b), "start-") == 1
	})

	// 4. Gap repair: kill worker pane (or make its command fail) -> retry fills gap without restarting editor/claude.
	env.MustTmux(env.Socket1, "kill-pane", "-t", ores.Panes["worker"])
	ro3, co3, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if co3 != 0 {
		t.Fatalf("repair open failed: %+v", ro3.Error)
	}
	ores3 := openResult(t, ro3)
	if ores3.Panes["worker"] == "" || ores3.Panes["claude"] != ores.Panes["claude"] || ores3.Panes["editor"] != ores.Panes["editor"] {
		t.Fatalf("repair did not preserve other panes: %+v", ores3.Panes)
	}
	waitFor(t, "claude agent started once and preserved", func() bool {
		b, _ := os.ReadFile(filepath.Join(countDir, "claude.count"))
		return strings.Count(string(b), "start-") == 1
	})
	// Verify pre_stop hook file NOT run during open/repair.
	if _, err := os.Stat(filepath.Join(repo, "pre-stop-count.txt")); !os.IsNotExist(err) {
		t.Fatalf("pre_stop hook ran outside stop")
	}
}

func TestLayoutPartialFailureKeepsPanesAndRepairsOnlyGap(t *testing.T) {
	env := support.NewEnv(t)
	fakeBin := setupFakeProviders(t, env)
	repo := env.NewRepo("partial-layout")
	countDir := filepath.Join(env.Root, "counts")
	os.MkdirAll(countDir, 0o755)

	// Template where pane "late" has cwd "missing-dir" which does not exist yet.
	toml := `
[templates.partial]
[[templates.partial.windows]]
name = "w"
[[templates.partial.windows.panes]]
role = "base"
command = ["fake-editor"]
focus = true

[[templates.partial.windows.panes]]
role = "late"
command = ["fake-claude"]
cwd = "missing-dir"
[templates.partial.windows.panes.split]
target = "base"
direction = "down"
`
	os.WriteFile(filepath.Join(repo, ".muxgrove.toml"), []byte(toml), 0o644)
	extraEnv := []string{"COUNT_DIR=" + countDir, "PATH=" + fakeBin + ":" + os.Getenv("PATH")}
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	// Project config is untrusted; trust it.
	_, codeP, _ := env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	if codeP != 0 {
		t.Fatalf("project add failed")
	}
	pList, _, _ := env.RunCLI(t, []string{"list", "--project", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	_ = pList
	var lres app.ListResult
	lstAll, _, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: repo, ExtraEnv: extraEnv})
	bb, _ := json.Marshal(lstAll.Result)
	json.Unmarshal(bb, &lres)
	pid := lres.Workspaces[0].ProjectID
	env.RunCLI(t, []string{"template", "trust", "--project", pid}, support.CLIOptions{ExtraEnv: extraEnv})
	wsID := workspaceIDByPath(t, env, repo)

	r1, c1, _ := env.RunCLI(t, []string{"open", wsID, "--template", "partial", "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if c1 != cli.ExitPartial {
		t.Fatalf("expected partial exit 5 when split cwd missing, got code=%d env=%+v", c1, r1.Error)
	}
	// OpenResult is inside error.result for AppError partial from runProvisionAndLayout.
	b, _ := json.Marshal(r1.Result)
	var opRes app.OpenResult
	json.Unmarshal(b, &opRes)
	if opRes.SessionID == "" || opRes.Panes["base"] == "" {
		t.Fatalf("expected base pane preserved in partial result: %+v", opRes)
	}
	sessBefore := opRes.SessionID
	basePaneBefore := opRes.Panes["base"]

	// Create the missing directory and retry open.
	os.MkdirAll(filepath.Join(repo, "missing-dir"), 0o755)
	r2, c2, _ := env.RunCLI(t, []string{"open", wsID, "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if c2 != 0 {
		t.Fatalf("expected repair retry to succeed, got code=%d err=%+v", c2, r2.Error)
	}
	op2 := openResult(t, r2)
	if op2.SessionID != sessBefore || op2.Panes["base"] != basePaneBefore || op2.Panes["late"] == "" {
		t.Fatalf("repair should reuse session and base pane, got %+v vs %+v", op2, opRes)
	}
	waitFor(t, "base pane started exactly once", func() bool {
		b, _ := os.ReadFile(filepath.Join(countDir, "editor.count"))
		return strings.Count(string(b), "start-") == 1
	})
}
func waitFor(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within 5s: %s", desc)
}
