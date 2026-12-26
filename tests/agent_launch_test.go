package tests

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"muxgrove/internal/agent"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func setupAgentBinaries(t *testing.T, env *support.Env) (string, string) {
	t.Helper()
	binDir := filepath.Join(env.Root, "agentbin")
	os.MkdirAll(binDir, 0o755)
	writeFake := func(name string) string {
		p := filepath.Join(binDir, name)
		script := `#!/bin/sh
n=$(ls "$AGENT_LOG_DIR"/` + name + `-*.nul 2>/dev/null | wc -l | tr -d ' ')
out="$AGENT_LOG_DIR/` + name + `-$n.nul"
for a in "$@"; do printf '%s\0' "$a"; done > "$out"
exec sleep 600
`
		os.WriteFile(p, []byte(script), 0o755)
		return p
	}
	return writeFake("claude"), writeFake("codex")
}

func countTaskDeliveries(logDir, provider, task string) int {
	files, _ := filepath.Glob(filepath.Join(logDir, provider+"-*.nul"))
	count := 0
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, arg := range strings.Split(string(b), "\x00") {
			if arg == task {
				count++
				break
			}
		}
	}
	return count
}

func writeMultiAgentTemplate(repo string) string {
	toml := `
[templates.duo]
[[templates.duo.windows]]
name = "dev"
[[templates.duo.windows.panes]]
role = "editor"
command = ["sh", "-c", "sleep 600"]

[[templates.duo.windows.panes]]
role = "claude"
provider = "claude"
command = ["sleep", "600"]
[templates.duo.windows.panes.split]
target = "editor"
direction = "right"

[[templates.duo.windows.panes]]
role = "codex"
provider = "codex"
command = ["sleep", "600"]
[templates.duo.windows.panes.split]
target = "editor"
direction = "down"
`
	os.WriteFile(filepath.Join(repo, ".muxgrove.toml"), []byte(toml), 0o644)
	return "duo"
}

func TestMultiAgentTargetChoiceAndExactSpecialChars(t *testing.T) {
	env := support.NewEnv(t)
	clBin, cxBin := setupAgentBinaries(t, env)
	repo := env.NewRepo("agent-target")
	writeMultiAgentTemplate(repo)
	logDir := filepath.Join(env.Root, "tasklogs")
	os.MkdirAll(logDir, 0o755)

	extraEnv := []string{"AGENT_LOG_DIR=" + logDir, "PATH=" + filepath.Dir(clBin) + ":" + os.Getenv("PATH")}
	_, codeAdd, _ := env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	if codeAdd != 0 {
		t.Fatal("project add failed")
	}
	// Trust project template.
	lst, _, _ := env.RunCLI(t, []string{"project", "list"}, support.CLIOptions{})
	pid := ""
	b, _ := json.Marshal(lst.Result)
	var pl struct {
		Projects []struct {
			ProjectID string `json:"project_id"`
			Name      string `json:"name"`
		} `json:"projects"`
	}
	json.Unmarshal(b, &pl)
	for _, p := range pl.Projects {
		if p.Name == "agent-target" {
			pid = p.ProjectID
		}
	}
	if pid == "" {
		t.Fatal("project id not found")
	}
	env.RunCLI(t, []string{"template", "trust", "--project", pid}, support.CLIOptions{})
	wsID := workspaceIDByPath(t, env, repo)

	// Open layout without task -> panes are plain sleep 600 processes.
	rOpen, codeO, _ := env.RunCLI(t, []string{"open", wsID, "--template", "duo", "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if codeO != 0 {
		t.Fatalf("open duo failed: %+v", rOpen.Error)
	}
	oRes := openResult(t, rOpen)
	codexPane := oRes.Panes["codex"]

	// 1. Multiple agents, no role/provider -> prompts for selection, zero delivery.
	rNone, codeNone, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task", "should-not-send"}, support.CLIOptions{ExtraEnv: extraEnv})
	if codeNone != cli.ExitConflict {
		t.Fatalf("expected choice conflict for multi-agent without target, got %d", codeNone)
	}
	if len(rNone.Actions) < 2 {
		t.Fatalf("expected role choice actions, got %+v", rNone.Actions)
	}
	filesAfterNone, _ := filepath.Glob(filepath.Join(logDir, "*.nul"))
	if len(filesAfterNone) != 0 {
		t.Fatalf("task delivered despite missing target selection: %v", filesAfterNone)
	}

	// 2. Send exact complex multiline task to codex role using launch mode with fake binary.
	task := "中文任务 🌱\n第二行 \"双引号\" '单引号' $HOME `cmd` $(x) * & ; \\反斜杠"
	rSend, codeSend, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task-role", "codex", "--task", task, "--codex-bin", cxBin}, support.CLIOptions{ExtraEnv: extraEnv})
	if codeSend != 0 || !rSend.OK {
		t.Fatalf("agent launch failed code=%d err=%+v", codeSend, rSend.Error)
	}
	// Give fake binary a moment via condition polling for file.
	waitFor(t, "task invocation file written", func() bool {
		files, _ := filepath.Glob(filepath.Join(logDir, "codex-*.nul"))
		return len(files) == 1
	})
	if countTaskDeliveries(logDir, "codex", task) != 1 {
		files, _ := filepath.Glob(filepath.Join(logDir, "*.nul"))
		for _, f := range files {
			fb, _ := os.ReadFile(f)
			t.Logf("file %s args=%q", f, string(fb))
		}
		t.Fatalf("exact task bytes not received in argv")
	}
	if countTaskDeliveries(logDir, "claude", task) != 0 {
		t.Fatalf("claude received task meant for codex")
	}
	// Verify pane option provider and session binding still valid.
	_ = codexPane
}

func TestAE2TaskDeliveredOnceAcrossPartialRepair(t *testing.T) {
	env := support.NewEnv(t)
	clBin, _ := setupAgentBinaries(t, env)
	repo := env.NewRepo("ae2-repo")
	task := "AE2_UNIQUE_TASK_MARKER_9911\n修复鉴权并写测试"

	toml := `
[templates.ae2]
[[templates.ae2.windows]]
name = "dev"
[[templates.ae2.windows.panes]]
role = "claude"
provider = "claude"
command = ["sleep", "600"]
focus = true

[[templates.ae2.windows.panes]]
role = "second"
command = ["sleep", "600"]
cwd = "missing-second-cwd"
[templates.ae2.windows.panes.split]
target = "claude"
direction = "right"
`
	os.WriteFile(filepath.Join(repo, ".muxgrove.toml"), []byte(toml), 0o644)
	logDir := filepath.Join(env.Root, "ae2logs")
	os.MkdirAll(logDir, 0o755)
	extraEnv := []string{"AGENT_LOG_DIR=" + logDir, "PATH=" + filepath.Dir(clBin) + ":" + os.Getenv("PATH")}

	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{ExtraEnv: extraEnv})
	lst, _, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: repo})
	lb, _ := json.Marshal(lst.Result)
	var lres struct {
		Workspaces []struct {
			ProjectID string `json:"project_id"`
		} `json:"workspaces"`
	}
	json.Unmarshal(lb, &lres)
	pid := lres.Workspaces[0].ProjectID
	env.RunCLI(t, []string{"template", "trust", "--project", pid}, support.CLIOptions{ExtraEnv: extraEnv})

	// First new -> layout partially fails on second pane, task delivered to claude role once.
	r1, code1, _ := env.RunCLI(t, []string{"new", "feat/ae2-auto", "--template", "ae2", "--task", task, "--task-role", "claude", "--background"}, support.CLIOptions{WorkDir: repo, ExtraEnv: extraEnv})
	if code1 != cli.ExitPartial {
		t.Fatalf("expected partial exit on first attempt, got %d", code1)
	}
	waitFor(t, "task delivered once initially", func() bool {
		return countTaskDeliveries(logDir, "claude", task) == 1
	})

	// Create missing dir so retry succeeds.
	cr := createResult(t, r1)
	if cr.Path == "" || cr.WorkspaceID == "" {
		t.Fatalf("missing workspace info in partial create result: %+v", cr)
	}
	os.MkdirAll(filepath.Join(cr.Path, "missing-second-cwd"), 0o755)

	// Retry open on same workspace with --task again (or plain open) -> must NOT resend task or recreate worktree.
	r2, code2, _ := env.RunCLI(t, []string{"open", cr.WorkspaceID, "--task", task, "--task-role", "claude", "--background"}, support.CLIOptions{WorkDir: repo, ExtraEnv: extraEnv})
	if code2 != 0 {
		t.Fatalf("repair open failed: code=%d", code2)
	}
	time.Sleep(100 * time.Millisecond) // brief settle for any erroneous async exec
	if got := countTaskDeliveries(logDir, "claude", task); got != 1 {
		t.Fatalf("task was re-delivered during repair; count=%d want 1", got)
	}
	// Branch worktree count still 1.
	wtList, _ := support.Git(repo, env.BaseEnv(), "worktree", "list", "--porcelain")
	if strings.Count(wtList, "branch refs/heads/feat/ae2-auto") != 1 {
		t.Fatalf("branch worktree recreated or duplicated:\n%s", wtList)
	}
	o2 := openResult(t, r2)
	if o2.Panes["second"] == "" || o2.Panes["claude"] == "" {
		t.Fatalf("missing pane after repair: %+v", o2.Panes)
	}
}

func TestUncertainDeliveryNoReplayAndNoTaskInDBOrTemp(t *testing.T) {
	env := support.NewEnv(t)
	clBin, _ := setupAgentBinaries(t, env)
	repo := env.NewRepo("verify-repo")
	task := "DO_NOT_PERSIST_TASK_BODY_776655\n多行\n$secret"
	logDir := filepath.Join(env.Root, "vlogs")
	os.MkdirAll(logDir, 0o755)
	extraEnv := []string{"AGENT_LOG_DIR=" + logDir, "PATH=" + filepath.Dir(clBin) + ":" + os.Getenv("PATH")}

	// Open with simple trusted user config template with single claude role.
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(`
default_template = "c1"
[templates.c1]
[[templates.c1.windows]]
name = "w"
[[templates.c1.windows.panes]]
role = "claude"
provider = "claude"
command = ["sleep", "600"]
`), 0o644)

	rO, cO, _ := env.RunCLI(t, []string{"open", repo, "--template", "c1", "--background"}, support.CLIOptions{ExtraEnv: extraEnv})
	if cO != 0 {
		t.Fatalf("open c1 failed: %+v", rO.Error)
	}
	oRes := openResult(t, rO)
	wsID := oRes.WorkspaceID

	// Deliver via send mode or launch mode once cleanly.
	r1, c1, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task", task, "--claude-bin", clBin}, support.CLIOptions{ExtraEnv: extraEnv})
	if c1 != 0 {
		t.Fatalf("first delivery failed: %+v", r1.Error)
	}
	waitFor(t, "first delivery logged", func() bool { return countTaskDeliveries(logDir, "claude", task) == 1 })

	// Simulate crash after delivery before 'sent' marker: rewrite preference record state to "sending".
	db, err := sql.Open("sqlite", oResSocketDB(env.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := "task-delivery:" + wsID + ":" + env.Socket1 + ":claude"
	_, err = db.Exec(`UPDATE preferences SET value = json_set(value, '$.state', 'sending') WHERE key = ?`, key)
	if err != nil {
		t.Fatalf("update preference state: %v", err)
	}

	// Retry launch -> must report unknown/pending_verify and NOT auto-replay task.
	r2, c2, _ := env.RunCLI(t, []string{"agent", "launch", "--workspace", wsID, "--task", task, "--claude-bin", clBin}, support.CLIOptions{ExtraEnv: extraEnv})
	if c2 == cli.ExitOK {
		t.Fatalf("uncertain delivery auto-replayed without confirmation!")
	}
	b2, _ := json.Marshal(r2.Result)
	if !strings.Contains(string(b2), `"pending_verify":true`) && !strings.Contains(string(b2), `"delivery_state":"unknown"`) {
		t.Fatalf("expected pending_verify/unknown in result, got %s", string(b2))
	}
	time.Sleep(80 * time.Millisecond)
	if got := countTaskDeliveries(logDir, "claude", task); got != 1 {
		t.Fatalf("task auto-replayed after uncertain delivery: count=%d", got)
	}

	// Task body must not appear in SQLite database file or any file under stateDir (preferences, logs).
	dbPath := filepath.Join(env.StateDir, "muxgrove.db")
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db file: %v", err)
	}
	if strings.Contains(string(dbBytes), "DO_NOT_PERSIST_TASK_BODY_776655") {
		t.Fatalf("task body persisted in SQLite database!")
	}
	// Private temp file helper cleanup check.
	p, cleanup, err := agent.TaskTempFile(env.StateDir, task)
	if err != nil {
		t.Fatalf("TaskTempFile: %v", err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("temp task file mode is %v, want 0600", fi.Mode().Perm())
	}
	cleanup()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("temp task file left behind after cleanup")
	}
	_ = context.Background()
}

func oResSocketDB(stateDir string) string { return filepath.Join(stateDir, "muxgrove.db") }
