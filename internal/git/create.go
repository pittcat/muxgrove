package git

import (
	"context"
	"fmt"
	"strings"
)

func (g *Git) CheckBranchName(ctx context.Context, repoDir, branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	_, _, err := g.Run(ctx, repoDir, "check-ref-format", "--branch", branch)
	if err != nil {
		return fmt.Errorf("invalid branch name %q: %s", branch, strings.TrimSpace(err.Error()))
	}
	return nil
}

func (g *Git) BranchExists(ctx context.Context, repoDir, branch string) (bool, error) {
	cmd := g.command(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(interface{ ExitCode() int }); ok {
		if exitErr.ExitCode() == 1 {
			return false, nil
		}
	}
	return false, fmt.Errorf("check branch existence failed for %s: %v", branch, err)
}

func (g *Git) VerifyStartPoint(ctx context.Context, repoDir, start string) (string, error) {
	if start == "" {
		start = "HEAD"
	}
	out, _, err := g.Run(ctx, repoDir, "rev-parse", "--verify", "--quiet", start+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("start point %q is not a valid commit: %s", start, err.Error())
	}
	return strings.TrimSpace(strings.Split(strings.TrimSpace(out), "\n")[0]), nil
}

func (g *Git) CreateWorktree(ctx context.Context, repoDir, path, branch string, createBranch bool, startPoint string) error {
	args := []string{"worktree", "add"}
	if createBranch {
		args = append(args, "-b", branch, path, startPoint)
	} else {
		args = append(args, path, branch)
	}
	_, stderr, err := g.Run(ctx, repoDir, args...)
	if err != nil {
		return fmt.Errorf("%s (%s)", err.Error(), strings.TrimSpace(stderr))
	}
	return nil
}

func (g *Git) ListLocalBranches(ctx context.Context, repoDir string) ([]string, error) {
	out, _, err := g.Run(ctx, repoDir, "for-each-ref", "refs/heads", "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	var res []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(l) != "" {
			res = append(res, strings.TrimSpace(l))
		}
	}
	return res, nil
}

func WorktreeForBranch(wts []Worktree, branch string) *Worktree {
	for i := range wts {
		if wts[i].Branch == branch && !wts[i].Detached {
			return &wts[i]
		}
	}
	return nil
}
