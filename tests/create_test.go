package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func createResult(t *testing.T, e cli.Envelope) app.CreateResult {
	t.Helper()
	b, _ := json.Marshal(e.Result)
	var cr app.CreateResult
	if err := json.Unmarshal(b, &cr); err != nil {
		t.Fatalf("unmarshal CreateResult: %v raw=%s", err, string(b))
	}
	return cr
}

func TestCreateBranchSlugCollisionAndOpen(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("api")

	r1, c1, _ := env.RunCLI(t, []string{"new", "feature/a", "--background"}, support.CLIOptions{WorkDir: repo})
	if c1 != 0 || !r1.OK {
		t.Fatalf("create feature/a failed: %+v", r1.Error)
	}
	r2, c2, _ := env.RunCLI(t, []string{"new", "feature-a", "--background"}, support.CLIOptions{WorkDir: repo})
	if c2 != 0 || !r2.OK {
		t.Fatalf("create feature-a failed: %+v", r2.Error)
	}
	a := createResult(t, r1)
	b := createResult(t, r2)
	if a.Path == b.Path {
		t.Fatalf("feature/a and feature-a must produce different paths, both %s", a.Path)
	}
	if a.Branch != "feature/a" || b.Branch != "feature-a" {
		t.Fatalf("branch names altered: %s %s", a.Branch, b.Branch)
	}
	for _, p := range []string{a.Path, b.Path} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("worktree dir missing: %s", p)
		}
	}
	// Repeat create for same branch -> reuse existing worktree, no duplicate.
	r1Again, c1Again, _ := env.RunCLI(t, []string{"new", "feature/a", "--background"}, support.CLIOptions{WorkDir: repo})
	if c1Again != 0 {
		t.Fatalf("repeat new failed: %+v", r1Again.Error)
	}
	ag := createResult(t, r1Again)
	if !ag.WorktreeReused || ag.WorkspaceID != a.WorkspaceID {
		t.Fatalf("expected worktree reuse for feature/a: %+v", ag)
	}
	// Check --new on existing branch errors cleanly.
	rNewAgain, cNewAgain, _ := env.RunCLI(t, []string{"new", "feature/a", "--new", "--no-open"}, support.CLIOptions{WorkDir: repo})
	if cNewAgain != cli.ExitConflict || rNewAgain.OK {
		t.Fatalf("expected conflict for --new existing branch, got %d", cNewAgain)
	}
}

func TestConcurrentCreateSameBranchOnlyOneWorktree(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("concurrent-api")

	const N = 4
	var wg sync.WaitGroup
	results := make([]app.CreateResult, N)
	codes := make([]int, N)
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, code, _ := env.RunCLI(t, []string{"new", "fix/concurrent", "--background"}, support.CLIOptions{WorkDir: repo})
			b, _ := json.Marshal(r.Result)
			json.Unmarshal(b, &results[idx])
			codes[idx] = code
		}(i)
	}
	wg.Wait()

	for i, c := range codes {
		if c != 0 {
			t.Fatalf("caller %d failed code=%d res=%+v", i, c, results[i])
		}
	}
	branchWts := 0
	out, err := support.Git(repo, env.BaseEnv(), "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	branchWts = strings.Count(out, "branch refs/heads/fix/concurrent")
	if branchWts != 1 {
		t.Fatalf("expected exactly 1 worktree for branch, got %d\n%s", branchWts, out)
	}
	paths := map[string]int{}
	createdCount := 0
	for _, r := range results {
		paths[r.Path]++
		if !r.WorktreeReused {
			createdCount++
		}
	}
	if len(paths) != 1 || createdCount != 1 {
		t.Fatalf("expected single path and 1 creator, got paths=%v creators=%d results=%+v", paths, createdCount, results)
	}
}

func TestCreateInvalidStartAndOccupiedDirNoOverwrite(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("guard-repo")

	// Invalid start point: conflict, no branch, no path.
	target := filepath.Join(env.Root, "should-not-exist")
	r, code, _ := env.RunCLI(t, []string{"new", "feat/badstart", "--start", "refs/does/not/exist", "--path", target, "--no-open"}, support.CLIOptions{WorkDir: repo})
	if code != cli.ExitConflict || r.OK {
		t.Fatalf("expected conflict on invalid start, got code=%d", code)
	}
	cr := createResult(t, r)
	if cr.Phase != "preflight" {
		t.Fatalf("expected preflight failure phase, got %s", cr.Phase)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target dir created despite preflight failure")
	}
	branchOut, _ := support.Git(repo, env.BaseEnv(), "branch", "--list", "feat/badstart")
	if strings.TrimSpace(branchOut) != "" {
		t.Fatalf("branch created despite invalid start point")
	}

	// Occupied directory with user file: never overwrite or delete.
	occupied := filepath.Join(env.Root, "occupied")
	os.MkdirAll(occupied, 0o755)
	sentinel := filepath.Join(occupied, "keep.txt")
	os.WriteFile(sentinel, []byte("precious"), 0o644)
	_, code2, _ := env.RunCLI(t, []string{"new", "feat/occupied", "--path", occupied, "--no-open"}, support.CLIOptions{WorkDir: repo})
	if code2 != cli.ExitConflict {
		t.Fatalf("expected conflict on occupied dir, got %d", code2)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "precious" {
		t.Fatalf("sentinel file touched: %v %s", err, string(data))
	}

	// Checkout mode on non-existent branch: conflict.
	_, code3, _ := env.RunCLI(t, []string{"new", "--checkout", "does-not-exist-branch", "--no-open"}, support.CLIOptions{WorkDir: repo})
	if code3 != cli.ExitConflict {
		t.Fatalf("expected conflict for checkout of missing branch, got %d", code3)
	}

	// Checkout existing local branch works.
	support.Git(repo, env.BaseEnv(), "branch", "existing-local")
	r4, code4, _ := env.RunCLI(t, []string{"new", "--checkout", "existing-local", "--no-open"}, support.CLIOptions{WorkDir: repo})
	if code4 != 0 {
		t.Fatalf("checkout existing branch failed: %+v", r4.Error)
	}
	cr4 := createResult(t, r4)
	if cr4.CreatedBranch {
		t.Fatalf("checkout existing branch reported CreatedBranch=true")
	}
}

func TestInterruptedAfterGitAndExternalWorktree(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("recover-repo")

	// Simulate interruption after git add before session creation: --no-open.
	r1, code, _ := env.RunCLI(t, []string{"new", "feat/interrupted", "--start", "main", "--no-open"}, support.CLIOptions{WorkDir: repo})
	if code != 0 {
		t.Fatalf("stage1 failed: %+v", r1.Error)
	}
	s1 := createResult(t, r1)
	if s1.WorkspaceID == "" || s1.Path == "" {
		t.Fatalf("missing workspace after git-only create: %+v", s1)
	}

	// Open via open directly after crash -> session created on original dir.
	o1, codeO, _ := env.RunCLI(t, []string{"open", s1.WorkspaceID, "--background"}, support.CLIOptions{WorkDir: repo})
	if codeO != 0 {
		t.Fatalf("open after interruption failed: %+v", o1.Error)
	}
	ores := openResult(t, o1)
	if ores.Path != s1.Path {
		t.Fatalf("open used different path %s vs %s", ores.Path, s1.Path)
	}

	// External worktree created by plain git command -> open resolves it.
	extPath := filepath.Join(env.Root, "external-wt")
	support.Git(repo, env.BaseEnv(), "worktree", "add", "-q", extPath, "-b", "feat/external")
	ro, codeExt, _ := env.RunCLI(t, []string{"open", extPath, "--background"}, support.CLIOptions{WorkDir: env.Root})
	if codeExt != 0 {
		t.Fatalf("open external worktree failed: %+v", ro.Error)
	}
	extRes := openResult(t, ro)
	if extRes.Path != extPath {
		t.Fatalf("external path mismatch: %s", extRes.Path)
	}
}
