package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/tests/support"
)

type projectListOut struct {
	Projects []app.ProjectItem `json:"projects"`
}

func TestProjectAddDedupAndSameNameRepos(t *testing.T) {
	env := support.NewEnv(t)
	// Two repos both named "api" under different parents, one with space in path.
	repoA := env.NewRepo(filepath.Join("orgA", "api"))
	repoB := filepath.Join(env.Root, "repos with space", "api")
	os.MkdirAll(repoB, 0o755)
	support.Git(repoB, env.BaseEnv(), "init", "-b", "main")
	os.WriteFile(filepath.Join(repoB, "f.txt"), []byte("x"), 0o644)
	support.Git(repoB, env.BaseEnv(), "add", "f.txt")
	support.Git(repoB, env.BaseEnv(), "commit", "-m", "init")

	// Register main and a linked worktree of A twice.
	wtA := filepath.Join(env.Root, "wt-a")
	support.Git(repoA, env.BaseEnv(), "worktree", "add", "-q", wtA, "-b", "fix/auth")
	r1, code, _ := env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{})
	r2, code2, _ := env.RunCLI(t, []string{"project", "add", wtA}, support.CLIOptions{WorkDir: wtA})
	if code != 0 || code2 != 0 || !r1.OK || !r2.OK {
		t.Fatalf("project add failed: %+v %+v", r1, r2)
	}
	p1 := r1.Result.(map[string]any)["project"].(map[string]any)["project_id"]
	p2 := r2.Result.(map[string]any)["project"].(map[string]any)["project_id"]
	if p1 != p2 {
		t.Fatalf("same repo got two project IDs: %v vs %v", p1, p2)
	}

	env.RunCLI(t, []string{"project", "add", repoB}, support.CLIOptions{})
	lst, code, _ := env.RunCLI(t, []string{"project", "list"}, support.CLIOptions{})
	if code != 0 {
		t.Fatalf("project list failed")
	}
	var out projectListOut
	b, _ := json.Marshal(lst.Result)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Projects) != 2 {
		t.Fatalf("expected 2 projects, got %d", len(out.Projects))
	}

	// Both have branch fix/auth? Give B fix/auth too to verify selection by ID.
	support.Git(repoB, env.BaseEnv(), "branch", "fix/auth")
	lstGlobal, _, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: env.Root})
	b, _ = json.Marshal(lstGlobal.Result)
	var lres app.ListResult
	json.Unmarshal(b, &lres)
	if len(lres.Workspaces) < 3 {
		t.Fatalf("expected workspaces from both projects, got %d", len(lres.Workspaces))
	}
	// Select project B by ID and verify path with space preserved.
	lstB, _, _ := env.RunCLI(t, []string{"list", "--project", p2String(repoB, t, env)}, support.CLIOptions{WorkDir: env.Root})
	b, _ = json.Marshal(lstB.Result)
	var lresB app.ListResult
	json.Unmarshal(b, &lresB)
	if len(lresB.Workspaces) != 1 || lresB.Workspaces[0].ProjectID == "" {
		t.Fatalf("project B list wrong: %+v", lresB)
	}
	_ = p1
}

func p2String(repo string, t *testing.T, env *support.Env) string {
	t.Helper()
	_, _, _ = env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{})
	// Find via list result matching path.
	lst, _, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: env.Root})
	var lres app.ListResult
	b, _ := json.Marshal(lst.Result)
	json.Unmarshal(b, &lres)
	for _, w := range lres.Workspaces {
		if w.Path == repo || strings.HasPrefix(w.Path, repo+string(filepath.Separator)) {
			return w.ProjectID
		}
	}
	t.Fatalf("could not find project for %s", repo)
	return ""
}

func TestInventoryRenameMissingLockedAndConcurrentAdd(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("alpha")
	wtLocked := filepath.Join(env.Root, "locked-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", wtLocked, "-b", "feat/locked")
	support.Git(repo, env.BaseEnv(), "worktree", "lock", wtLocked)

	// Concurrent first registration: two CLI processes at once.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	okFlags := make([]bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, code, stderr := env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{})
			_ = stderr
			codes[idx] = code
			okFlags[idx] = r.OK
		}(i)
	}
	wg.Wait()
	if codes[0] != 0 || codes[1] != 0 || !okFlags[0] || !okFlags[1] {
		t.Fatalf("concurrent project add failed: codes=%v ok=%v", codes, okFlags)
	}
	lst, _, _ := env.RunCLI(t, []string{"project", "list"}, support.CLIOptions{})
	var plOut projectListOut
	b, _ := json.Marshal(lst.Result)
	json.Unmarshal(b, &plOut)
	if len(plOut.Projects) != 1 {
		t.Fatalf("expected 1 project after concurrent add, got %d", len(plOut.Projects))
	}
	pid := plOut.Projects[0].ProjectID

	// Rename main branch; lock worktree remains.
	support.Git(repo, env.BaseEnv(), "branch", "-m", "main", "trunk")
	env.RunCLI(t, []string{"list", "--project", pid}, support.CLIOptions{})
	lstOne, _, _ := env.RunCLI(t, []string{"list", "--project", pid}, support.CLIOptions{})
	b, _ = json.Marshal(lstOne.Result)
	var lres app.ListResult
	json.Unmarshal(b, &lres)
	branches := map[string]bool{}
	for _, w := range lres.Workspaces {
		branches[w.Branch] = true
		if w.Locked && w.Path != wtLocked {
			t.Fatalf("unexpected locked workspace: %+v", w)
		}
	}
	if !branches["trunk"] || !branches["feat/locked"] {
		t.Fatalf("expected renamed branch and locked branch, got %v", branches)
	}

	// Detached worktree and missing project directory.
	detDir := filepath.Join(env.Root, "detached wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", "--detach", detDir)
	lstDet, _, _ := env.RunCLI(t, []string{"list", "--project", pid}, support.CLIOptions{WorkDir: env.Root})
	b, _ = json.Marshal(lstDet.Result)
	lres = app.ListResult{}
	json.Unmarshal(b, &lres)
	foundDet := false
	for _, w := range lres.Workspaces {
		if w.Detached {
			foundDet = true
		}
	}
	if !foundDet {
		t.Fatalf("detached worktree missing from list: %+v", lres.Workspaces)
	}

	// Missing directory does not delete project record.
	missingRepo := env.NewRepo("ephemeral")
	env.RunCLI(t, []string{"project", "add", missingRepo}, support.CLIOptions{})
	os.RemoveAll(missingRepo)
	lstAll, code, _ := env.RunCLI(t, []string{"list", "--global"}, support.CLIOptions{WorkDir: env.Root})
	if code != 0 {
		t.Fatalf("global list should tolerate missing project dir: %+v", lstAll)
	}
	projects := lstAll.Result.(map[string]any)["projects"].([]any)
	foundUnavailable := false
	for _, p := range projects {
		pm := p.(map[string]any)
		if pm["name"] == "ephemeral" {
			if av, ok := pm["available"].(bool); ok && !av {
				foundUnavailable = true
			}
		}
	}
	if !foundUnavailable {
		t.Fatalf("expected missing project marked unavailable, got %v", projects)
	}

	// Pin / archive / restore roundtrip.
	wsID := lres.Workspaces[0].WorkspaceID
	rPin, cPin, _ := env.RunCLI(t, []string{"pin", wsID}, support.CLIOptions{})
	if cPin != 0 || !rPin.OK {
		t.Fatalf("pin failed: %+v", rPin)
	}
	rArc, cArc, _ := env.RunCLI(t, []string{"archive", wsID}, support.CLIOptions{})
	if cArc != 0 || !rArc.OK {
		t.Fatalf("archive failed: %+v", rArc)
	}
	lstArc, _, _ := env.RunCLI(t, []string{"list", "--project", pid, "--archived"}, support.CLIOptions{})
	b, _ = json.Marshal(lstArc.Result)
	var arcRes app.ListResult
	json.Unmarshal(b, &arcRes)
	foundArc := false
	for _, w := range arcRes.Workspaces {
		if w.WorkspaceID == wsID {
			foundArc = true
		}
	}
	if !foundArc {
		t.Fatalf("archived workspace not visible under --archived")
	}
	env.RunCLI(t, []string{"restore", wsID}, support.CLIOptions{})
}
