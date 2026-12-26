package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"muxgrove/internal/cli"
	"muxgrove/internal/git"
	"muxgrove/internal/store"
)

func (s *Service) OpenStore(cctx *cli.Context) (*store.Store, error) {
	return store.Open(context.Background(), cctx.DatabasePath())
}

func (s *Service) Git(cctx *cli.Context) *git.Git {
	return git.New(cctx.Env)
}

func projectDisplayName(commonDir, rootDir string) string {
	if rootDir != "" {
		return filepath.Base(filepath.Clean(rootDir))
	}
	base := filepath.Base(filepath.Clean(commonDir))
	if base == ".git" {
		return filepath.Base(filepath.Dir(commonDir))
	}
	return base
}

func (s *Service) SyncProjectWorktrees(ctx context.Context, st *store.Store, g *git.Git, p *store.Project) ([]store.Workspace, error) {
	repoDir := p.CommonDir
	if info, err := os.Stat(p.RootDir); err == nil && info.IsDir() {
		repoDir = p.RootDir
	}
	wts, err := g.ListWorktrees(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	for _, wt := range wts {
		if wt.Bare {
			continue
		}
		ws := store.Workspace{
			ProjectID: p.ProjectID,
			Path:      wt.Path,
			GitDir:    wt.GitDir,
			Branch:    wt.Branch,
			Head:      wt.Head,
			Detached:  wt.Detached,
			Locked:    wt.Locked,
			Prunable:  wt.Prunable,
			IsMain:    wt.IsMain,
		}
		if _, err := st.UpsertWorkspace(ctx, &ws); err != nil {
			return nil, err
		}
	}
	return st.ListWorkspaces(ctx, store.WorkspaceFilter{ProjectID: p.ProjectID, IncludeArchived: true})
}

func (s *Service) RegisterRepo(ctx context.Context, st *store.Store, g *git.Git, repoPath string) (*store.Project, []store.Workspace, error) {
	if repoPath == "" {
		repoPath = "."
	}
	commonDir, top, err := g.ResolveCommonDir(ctx, repoPath)
	if err != nil {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, fmt.Sprintf("not a git repository: %s (%s)", repoPath, err.Error()), cli.ExitInvalid)
	}
	rootDir := top
	if rootDir == "" {
		rootDir = commonDir
	}
	name := projectDisplayName(commonDir, rootDir)
	pid, err := st.UpsertProject(ctx, commonDir, name, rootDir)
	if err != nil {
		return nil, nil, err
	}
	p, err := st.GetProject(ctx, pid)
	if err != nil {
		return nil, nil, err
	}
	wss, err := s.SyncProjectWorktrees(ctx, st, g, p)
	if err != nil {
		return p, nil, err
	}
	return p, wss, nil
}

func (s *Service) FindOrRegisterProjectForDir(ctx context.Context, st *store.Store, g *git.Git, dir string) (*store.Project, error) {
	commonDir, _, err := g.ResolveCommonDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	rows, err := st.ListProjects(ctx)
	if err == nil {
		for _, p := range rows {
			if p.CommonDir == commonDir {
				return &p, nil
			}
		}
	}
	p, _, err := s.RegisterRepo(ctx, st, g, dir)
	return p, err
}

func (s *Service) ResolveWorkspace(ctx context.Context, st *store.Store, g *git.Git, cctx *cli.Context, ref string) (*store.Workspace, error) {
	if ref == "" || ref == "current" {
		ws, err := st.MatchWorkspaceByCWD(ctx, cctx.WorkDir)
		if err == nil {
			return ws, nil
		}
		// Try git toplevel exact match before falling back to prefix.
		if _, top, err := g.ResolveCommonDir(ctx, cctx.WorkDir); err == nil && top != "" {
			if ws, err := st.FindWorkspaceByPath(ctx, top); err == nil {
				return ws, nil
			}
		}
		return nil, cli.NewError(cli.CodeNotFound, "current directory is not inside a registered workspace", cli.ExitInvalid)
	}
	if ws, err := st.GetWorkspace(ctx, ref); err == nil {
		return ws, nil
	}
	cand := ref
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(cctx.WorkDir, ref)
	}
	if ws, err := st.FindWorkspaceByPath(ctx, cand); err == nil {
		return ws, nil
	}
	if ws, err := st.FindWorkspaceByPath(ctx, ref); err == nil {
		return ws, nil
	}

	// Search branch, project alias/name + branch, or unique suffix.
	all, err := st.ListWorkspaces(ctx, store.WorkspaceFilter{IncludeArchived: true})
	if err != nil {
		return nil, err
	}
	var matches []store.Workspace
	for _, w := range all {
		if w.Branch == ref {
			matches = append(matches, w)
		}
	}
	if len(matches) == 1 {
		return &matches[0], nil
	}
	if len(matches) > 1 {
		// Disambiguate by cwd's project first when cwd belongs to a project.
		if p, err := s.FindOrRegisterProjectForDir(ctx, st, g, cctx.WorkDir); err == nil {
			var sameProj []store.Workspace
			for _, m := range matches {
				if m.ProjectID == p.ProjectID {
					sameProj = append(sameProj, m)
				}
			}
			if len(sameProj) == 1 {
				return &sameProj[0], nil
			}
		}
		return nil, &cli.AppError{
			Code:    cli.CodeConflict,
			Message: fmt.Sprintf("workspace reference %q is ambiguous; select by workspace ID or path", ref),
			Exit:    cli.ExitConflict,
			Details: map[string]any{"candidates": matches},
			Actions: []cli.Action{{Label: "Choose by workspace ID", Action: "select", Args: []string{"open", "--workspace"}}},
		}
	}
	// External worktree path on disk: auto-register its repository and resolve it.
	if info, statErr := os.Stat(cand); statErr == nil && info.IsDir() {
		if p, _, rerr := s.RegisterRepo(ctx, st, g, cand); rerr == nil {
			if ws, err := st.FindWorkspaceByPath(ctx, cand); err == nil {
				return ws, nil
			}
			_ = p
		}
	}
	return nil, cli.NewError(cli.CodeNotFound, fmt.Sprintf("workspace %q not found", ref), cli.ExitInvalid)
}

func isMissingDir(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

func sqlErrNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func cleanBranchRef(b string) string {
	return strings.TrimPrefix(b, "refs/heads/")
}
