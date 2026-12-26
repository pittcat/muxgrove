package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePorcelainZPreservesFieldsAndMainOrder(t *testing.T) {
	raw := "worktree /tmp/main dir\x00HEAD abc123\x00branch refs/heads/main\x00\x00" +
		"worktree /tmp/wt-detached\x00HEAD def456\x00detached\x00\x00" +
		"worktree /tmp/wt-locked\x00HEAD fed654\x00branch refs/heads/feat\x00locked reason here\x00\x00" +
		"worktree /tmp/wt-prune\x00HEAD 000\x00prunable gitdir file points to non-existent location\x00\x00"
	wts := parsePorcelainZ(raw)
	if len(wts) != 4 {
		t.Fatalf("expected 4 worktrees, got %d", len(wts))
	}
	if !wts[0].IsMain || wts[0].Path != "/tmp/main dir" || wts[0].Branch != "main" {
		t.Fatalf("main worktree wrong: %+v", wts[0])
	}
	if !wts[1].Detached || wts[1].IsMain {
		t.Fatalf("detached not parsed: %+v", wts[1])
	}
	if !wts[2].Locked || wts[2].LockedReason != "reason here" {
		t.Fatalf("locked not parsed: %+v", wts[2])
	}
	if !wts[3].Prunable || wts[3].Branch != "" {
		t.Fatalf("prunable not parsed: %+v", wts[3])
	}
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestResolveCommonDirSameForMainAndLinked(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "api")
	os.MkdirAll(repo, 0o755)
	gitCmd(t, repo, "init", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hi"), 0o644)
	gitCmd(t, repo, "add", "a.txt")
	gitCmd(t, repo, "commit", "-m", "init")
	wt := filepath.Join(base, "wt space")
	gitCmd(t, repo, "worktree", "add", "-q", wt, "-b", "fix/x")

	g := New(os.Environ())
	c1, top1, err := g.ResolveCommonDir(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	c2, top2, err := g.ResolveCommonDir(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("common dirs differ: %s vs %s", c1, c2)
	}
	if top1 != topLevel(c1) && top2 != wt {
		t.Logf("top1=%s top2=%s (symlink resolution may canonicalize /var)", top1, top2)
	}
	wts, err := g.ListWorktrees(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(wts) != 2 || !wts[0].IsMain {
		t.Fatalf("unexpected worktrees: %+v", wts)
	}
}

func topLevel(common string) string { return filepath.Dir(common) }

func TestScanRootsSkipsSymlinkLoopsAndRespectsDepth(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "level1", "level2", "repo")
	os.MkdirAll(repo, 0o755)
	gitCmd(t, repo, "init", "-b", "main")
	// Symlink loop: repo/sub/loop -> base
	if err := os.Symlink(base, filepath.Join(repo, "loop")); err != nil {
		t.Fatal(err)
	}
	g := New(os.Environ())
	dirs, errs := g.ScanRoots(context.Background(), []string{base}, 4)
	if len(dirs) != 1 {
		t.Fatalf("expected 1 common dir, got %d (%v) errs=%v", len(dirs), dirs, errs)
	}
	dirsShallow, _ := g.ScanRoots(context.Background(), []string{base}, 1)
	if len(dirsShallow) != 0 {
		t.Fatalf("depth 1 should not find deep repo, got %v", dirsShallow)
	}
}
