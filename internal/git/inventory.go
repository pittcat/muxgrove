package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"muxgrove/internal/cli"
)

type Worktree struct {
	Path           string `json:"path"`
	Head           string `json:"head"`
	Branch         string `json:"branch"`
	BranchRef      string `json:"branch_ref,omitempty"`
	Detached       bool   `json:"detached"`
	Bare           bool   `json:"bare"`
	Locked         bool   `json:"locked"`
	LockedReason   string `json:"locked_reason,omitempty"`
	Prunable       bool   `json:"prunable"`
	PrunableReason string `json:"prunable_reason,omitempty"`
	IsMain         bool   `json:"is_main"`
	GitDir         string `json:"git_dir"`
}

type Git struct {
	Env []string
	Bin string
}

func New(env []string) *Git {
	env = cli.CleanEnv(env)
	return &Git{Env: env, Bin: "git"}
}

func (g *Git) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	bin := g.Bin
	if bin == "" {
		bin = "git"
	}
	full := make([]string, 0, len(args)+2)
	if dir != "" {
		full = append(full, "-C", dir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, bin, full...)
	cmd.Env = g.Env
	cmd.Stdin = nil
	return cmd
}

func (g *Git) Run(ctx context.Context, dir string, args ...string) (string, string, error) {
	cmd := g.command(ctx, dir, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), errb.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(errb.String()))
	}
	return out.String(), errb.String(), nil
}

func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

// ResolveCommonDir returns the canonical common git dir and top-level worktree path.
func (g *Git) ResolveCommonDir(ctx context.Context, dir string) (commonDir string, topLevel string, err error) {
	out, _, err := g.Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel")
	if err != nil {
		// Bare repo has no show-toplevel.
		out2, _, err2 := g.Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err2 != nil {
			return "", "", err
		}
		parts := strings.Split(strings.TrimSpace(out2), "\n")
		return canonicalPath(parts[0]), "", nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return "", "", fmt.Errorf("unexpected rev-parse output: %q", out)
	}
	return canonicalPath(lines[0]), canonicalPath(lines[len(lines)-1]), nil
}

func (g *Git) WorktreeAdminDir(ctx context.Context, worktreePath string) string {
	out, _, err := g.Run(ctx, worktreePath, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return ""
	}
	return canonicalPath(strings.TrimSpace(out))
}

// ListWorktrees uses NUL-delimited porcelain so spaces and special characters in
// paths never confuse parsing; main worktree is kept first.
func (g *Git) ListWorktrees(ctx context.Context, repoDir string) ([]Worktree, error) {
	out, _, err := g.Run(ctx, repoDir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	wts := parsePorcelainZ(out)
	for i := range wts {
		if i == 0 {
			wts[i].IsMain = true
		}
		if !wts[i].Bare && wts[i].Path != "" {
			wts[i].GitDir = g.WorktreeAdminDir(ctx, wts[i].Path)
		}
	}
	return wts, nil
}

func parsePorcelainZ(raw string) []Worktree {
	var out []Worktree
	var cur *Worktree
	tokens := strings.Split(raw, "\x00")
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, "worktree ") {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &Worktree{Path: canonicalPath(strings.TrimPrefix(tok, "worktree "))}
			continue
		}
		if cur == nil {
			continue
		}
		key, val, hasVal := strings.Cut(tok, " ")
		if !hasVal {
			val = ""
		}
		switch key {
		case "HEAD":
			cur.Head = val
		case "branch":
			cur.BranchRef = val
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Detached = true
		case "bare":
			cur.Bare = true
		case "locked":
			cur.Locked = true
			cur.LockedReason = val
		case "prunable":
			cur.Prunable = true
			cur.PrunableReason = val
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	for i := range out {
		if i == 0 {
			out[i].IsMain = true
		}
	}
	return out
}

// ScanRoots searches roots up to maxDepth for git repositories, returning
// deduplicated common git dirs and per-root errors. Symlink directories are not
// followed, preventing loops.
func (g *Git) ScanRoots(ctx context.Context, roots []string, maxDepth int) ([]string, map[string]string) {
	if maxDepth <= 0 {
		maxDepth = 4
	}
	if maxDepth > 8 {
		maxDepth = 8
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	var commonDirs []string
	errs := map[string]string{}
	var rootWG sync.WaitGroup
	for _, r := range roots {
		abs := canonicalPath(r)
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			errs[abs] = "directory not found or not accessible"
			continue
		}
		rootWG.Add(1)
		go func(p string) {
			defer rootWG.Done()
			scanSequential(ctx, g, p, 0, maxDepth, &mu, seen, &commonDirs, errs)
		}(abs)
	}
	rootWG.Wait()
	return commonDirs, errs
}

var globalScanSem = make(chan struct{}, 8)

func scanSequential(ctx context.Context, g *Git, dir string, curDepth, maxDepth int, mu *sync.Mutex, seen map[string]bool, commonDirs *[]string, errs map[string]string) {
	if curDepth > maxDepth {
		return
	}
	globalScanSem <- struct{}{}
	entries, err := os.ReadDir(dir)
	<-globalScanSem
	if err == nil {
		hasGit := false
		for _, e := range entries {
			if e.Name() == ".git" {
				hasGit = true
				break
			}
		}
		if hasGit {
			common, _, rerr := g.ResolveCommonDir(ctx, dir)
			mu.Lock()
			if rerr != nil {
				errs[dir] = rerr.Error()
			} else if !seen[common] {
				seen[common] = true
				*commonDirs = append(*commonDirs, common)
			}
			mu.Unlock()
		}
	}

	if curDepth == maxDepth || err != nil {
		if err != nil {
			mu.Lock()
			errs[dir] = err.Error()
			mu.Unlock()
		}
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == ".git" || name == "node_modules" {
			continue
		}
		if strings.HasPrefix(name, ".") && name != ".worktrees" && name != ".wt" {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		scanSequential(ctx, g, filepath.Join(dir, name), curDepth+1, maxDepth, mu, seen, commonDirs, errs)
	}
}
