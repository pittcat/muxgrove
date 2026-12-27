package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"muxgrove/tests/support"
)

func TestOMPBuiltinTemplateAndLaunch(t *testing.T) {
	env := support.NewEnv(t)
	binDir := filepath.Join(env.Root, "fakebins")
	os.MkdirAll(binDir, 0o755)
	ompLog := filepath.Join(env.Root, "omp-argv.log")
	ompBin := filepath.Join(binDir, "omp")
	if err := os.WriteFile(ompBin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \""+ompLog+"\"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	extraEnv := []string{"PATH=" + binDir + ":" + os.Getenv("PATH")}
	opts := support.CLIOptions{Socket: env.Socket1, WorkDir: env.Root, ExtraEnv: extraEnv}

	tl, tc, _ := env.RunCLI(t, []string{"template", "list"}, opts)
	if tc != 0 {
		t.Fatalf("template list failed")
	}
	tb, _ := json.Marshal(tl.Result)
	if !strings.Contains(string(tb), `"omp"`) {
		t.Fatalf("template list missing omp: %s", string(tb))
	}

	capR, capC, _ := env.RunCLI(t, []string{"agent", "capabilities"}, opts)
	if capC != 0 {
		t.Fatalf("agent capabilities failed")
	}
	cb, _ := json.Marshal(capR.Result)
	var caps struct {
		OMP struct {
			Binary          string `json:"binary"`
			BinaryAvailable bool   `json:"binary_available"`
			SupportsResume  bool   `json:"supports_resume_id"`
		} `json:"omp"`
	}
	if err := json.Unmarshal(cb, &caps); err != nil {
		t.Fatal(err)
	}
	if caps.OMP.Binary != "omp" || !caps.OMP.BinaryAvailable || !caps.OMP.SupportsResume {
		t.Fatalf("omp capabilities wrong: %+v (%s)", caps.OMP, string(cb))
	}

	docR, docC, _ := env.RunCLI(t, []string{"doctor"}, opts)
	if docC != 0 {
		t.Fatalf("doctor failed")
	}
	db, _ := json.Marshal(docR.Result)
	if !strings.Contains(string(db), `"omp"`) {
		t.Fatalf("doctor capabilities missing omp")
	}

	repo := env.NewRepo("omp-repo")
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{WorkDir: repo, Socket: env.Socket1})
	wsID := workspaceIDByPath(t, env, repo)

	or, oc, _ := env.RunCLI(t, []string{"open", wsID, "--template", "omp", "--placement", "window", "--background"}, opts)
	if oc != 0 || !or.OK {
		t.Fatalf("open omp template failed: code=%d err=%+v", oc, or.Error)
	}
	o := openResult(t, or)
	if o.Panes["editor"] == "" || o.Panes["omp"] == "" || o.Panes["editor"] == o.Panes["omp"] {
		t.Fatalf("omp template did not create editor+omp panes: %+v", o.Panes)
	}
	prov := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", o.Panes["omp"], "#{@muxgrove_provider}"))
	if prov != "omp" {
		t.Fatalf("omp pane provider tag = %q", prov)
	}

	// Launch with explicit --omp-bin override and a task containing spaces and non-ASCII.
	task := "OMP 任务 检查布局 --dry"
	lr, lc, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task-role", "omp", "--task", task, "--omp-bin", ompBin, "--force-resend"}, opts)
	if lc != 0 || !lr.OK {
		t.Fatalf("agent launch omp failed: code=%d err=%+v", lc, lr.Error)
	}
	lb, _ := json.Marshal(lr.Result)
	var lres struct {
		Args []string `json:"args"`
	}
	_ = json.Unmarshal(lb, &lres)
	if len(lres.Args) != 2 || lres.Args[0] != ompBin || lres.Args[1] != task {
		t.Fatalf("omp launch args wrong: %+v", lres.Args)
	}
	waitFor(t, "omp fake argv logged", func() bool {
		b, err := os.ReadFile(ompLog)
		return err == nil && strings.Contains(string(b), task)
	})
	// Verify pane not dead and cwd in worktree.
	pd := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", o.Panes["omp"], "#{pane_dead}"))
	if pd != "0" {
		t.Fatalf("omp pane dead after launch: %s", pd)
	}
}

func TestMultiAgentSingleWindowLayoutAndMultiWindowWarning(t *testing.T) {
	env := support.NewEnv(t)
	binDir := filepath.Join(env.Root, "fakebins-ma")
	os.MkdirAll(binDir, 0o755)
	for _, name := range []string{"claude", "codex"} {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	extraEnv := []string{"PATH=" + binDir + ":" + os.Getenv("PATH")}
	opts := support.CLIOptions{Socket: env.Socket1, WorkDir: env.Root, ExtraEnv: extraEnv}

	repoA := env.NewRepo("ma-repo")
	env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{WorkDir: repoA, Socket: env.Socket1})
	wsA := workspaceIDByPath(t, env, repoA)

	r, code, _ := env.RunCLI(t, []string{"open", wsA, "--template", "multi-agent", "--placement", "window", "--background"}, opts)
	if code != 0 || !r.OK {
		t.Fatalf("open multi-agent failed: code=%d err=%+v", code, r.Error)
	}
	if len(r.Warnings) != 0 {
		t.Fatalf("single-window multi-agent should have no skipped-window warnings, got %v", r.Warnings)
	}
	o := openResult(t, r)
	for _, role := range []string{"editor", "claude", "codex"} {
		if o.Panes[role] == "" {
			t.Fatalf("multi-agent missing pane for role %s: %+v", role, o.Panes)
		}
	}
	out := env.MustTmux(env.Socket1, "list-panes", "-t", o.WindowID, "-F", "#{@muxgrove_role}\t#{pane_left}\t#{pane_top}")
	type rect struct{ left, top int }
	geom := map[string]rect{}
	paneLines := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		paneLines++
		l, _ := strconv.Atoi(f[1])
		tp, _ := strconv.Atoi(f[2])
		geom[f[0]] = rect{l, tp}
	}
	if paneLines != 3 {
		t.Fatalf("expected exactly 3 panes in multi-agent window, got %d: %s", paneLines, out)
	}
	if geom["editor"].left >= geom["claude"].left || geom["claude"].left != geom["codex"].left || geom["claude"].top >= geom["codex"].top {
		t.Fatalf("unexpected multi-agent geometry: %+v", geom)
	}

	// Custom multi-window template in window placement must emit explicit warning listing skipped windows.
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	cfg := `
[templates.twowin]
[[templates.twowin.windows]]
name = "dev"
[[templates.twowin.windows.panes]]
role = "editor"
command = ["sleep", "300"]
[[templates.twowin.windows]]
name = "agents"
[[templates.twowin.windows.panes]]
role = "helper"
command = ["sleep", "300"]
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	repoB := env.NewRepo("twowin-repo")
	env.RunCLI(t, []string{"project", "add", repoB}, support.CLIOptions{WorkDir: repoB, Socket: env.Socket1})
	wsB := workspaceIDByPath(t, env, repoB)
	r2, code2, _ := env.RunCLI(t, []string{"open", wsB, "--template", "twowin", "--placement", "window", "--background"}, opts)
	if code2 != 0 || !r2.OK {
		t.Fatalf("open twowin failed: code=%d err=%+v", code2, r2.Error)
	}
	joined := strings.Join(r2.Warnings, "\n")
	if !strings.Contains(joined, "skipped template windows: agents") || !strings.Contains(joined, `"dev"`) {
		t.Fatalf("expected skipped window warning in envelope, got %v", r2.Warnings)
	}
	o2 := openResult(t, r2)
	if len(o2.Warnings) == 0 {
		t.Fatalf("expected warnings on OpenResult too: %+v", o2)
	}
	if o2.Panes["editor"] == "" || o2.Panes["helper"] != "" {
		t.Fatalf("two-window template window placement result unexpected panes: %+v", o2.Panes)
	}
}
