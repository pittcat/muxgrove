package app

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"muxgrove/internal/cli"
	"muxgrove/internal/git"
	"muxgrove/internal/tmux"
)

type WindowJumpItem struct {
	WindowID     string `json:"window_id"`
	PaneID       string `json:"pane_id"`
	SessionID    string `json:"session_id"`
	SessionName  string `json:"session_name,omitempty"`
	WindowName   string `json:"window_name"`
	CWD          string `json:"cwd"`
	Path         string `json:"path"`
	ProjectName  string `json:"project_name"`
	Branch       string `json:"branch"`
	IsGit        bool   `json:"is_git"`
	GitRoot      string `json:"git_root,omitempty"`
	GitCommonDir string `json:"git_common_dir,omitempty"`
	State        string `json:"state"`
	Jumpable     bool   `json:"jumpable"`
}

type WindowListResult struct {
	Scope   string           `json:"scope"` // "local" or "global"
	Windows []WindowJumpItem `json:"windows"`
}

type gitWindowInfo struct {
	isGit    bool
	root     string
	common   string
	branch   string
	projName string
}

func pickNvimPane(panes []tmux.PaneInfo, tree *tmux.ProcessTree) *tmux.PaneInfo {
	var best *tmux.PaneInfo
	for i := range panes {
		p := &panes[i]
		if p.Dead || !tree.PaneHasProcess(*p, "nvim") {
			continue
		}
		if best == nil || paneEditorScore(*p) > paneEditorScore(*best) ||
			(paneEditorScore(*p) == paneEditorScore(*best) && p.ID < best.ID) {
			best = p
		}
	}
	return best
}

func liveNvimPaneCWDs(ctx context.Context, socket string, env []string) []string {
	tc := tmux.NewClient(socket, env)
	panes, err := tmux.ListPanes(ctx, tc, "")
	if err != nil {
		return nil
	}
	tree := tmux.SnapshotProcessTree(ctx)
	seen := map[string]bool{}
	var out []string
	for _, p := range panes {
		if p.Dead || p.CWD == "" || !tree.PaneHasProcess(p, "nvim") || seen[p.CWD] {
			continue
		}
		seen[p.CWD] = true
		out = append(out, p.CWD)
	}
	return out
}

func resolveWindowGitInfoParallel(ctx context.Context, g *git.Git, cwds []string) map[string]gitWindowInfo {
	results := make([]gitWindowInfo, len(cwds))
	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := 8
	if len(cwds) < workers {
		workers = len(cwds)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				cwd := cwds[i]
				info := gitWindowInfo{projName: filepath.Base(resolvedCleanPath(cwd)), branch: "dir"}
				commonDir, topLevel, err := g.ResolveCommonDir(ctx, cwd)
				if err == nil && topLevel != "" && commonDir != "" {
					info.isGit = true
					info.root = topLevel
					info.common = commonDir
					info.projName = projectDisplayName(commonDir, topLevel)
					brOut, _, berr := g.Run(ctx, topLevel, "symbolic-ref", "--short", "-q", "HEAD")
					br := strings.TrimSpace(brOut)
					if berr != nil || br == "" {
						br = "detached"
					}
					info.branch = br
				}
				results[i] = info
			}
		}()
	}
	for i := range cwds {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	out := make(map[string]gitWindowInfo, len(cwds))
	for i, cwd := range cwds {
		out[cwd] = results[i]
	}
	return out
}

func handleWindows(ctx context.Context, inv *Invocation) (any, []string, error) {
	scope := "global"
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--scope":
			if i+1 < len(inv.Args) {
				i++
				scope = inv.Args[i]
			}
		case "--local":
			scope = "local"
		case "--global":
			scope = "global"
		}
	}
	if scope == "project" {
		scope = "local"
	}
	res := WindowListResult{Scope: scope, Windows: []WindowJumpItem{}}
	tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
	panes, err := tmux.ListPanes(ctx, tc, "")
	if err != nil {
		return nil, nil, cli.NewError(cli.CodeInternal, "list tmux panes failed: "+err.Error(), cli.ExitInternal)
	}

	sessNames := map[string]string{}
	if out, serr := tc.RunChecked(ctx, "list-sessions", "-F", "#{session_id}\t#{session_name}"); serr == nil {
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) == 2 {
				sessNames[parts[0]] = parts[1]
			}
		}
	}
	winNames := map[string]string{}
	if wins, werr := tmux.ListManagedWindows(ctx, tc); werr == nil {
		for _, w := range wins {
			winNames[w.ID] = w.Name
		}
	}

	byWin := map[string][]tmux.PaneInfo{}
	var winOrder []string
	for _, p := range panes {
		if p.Dead || p.WindowID == "" {
			continue
		}
		if _, seen := byWin[p.WindowID]; !seen {
			winOrder = append(winOrder, p.WindowID)
		}
		byWin[p.WindowID] = append(byWin[p.WindowID], p)
	}
	sort.Strings(winOrder)

	tree := tmux.SnapshotProcessTree(ctx)
	curScopeDir := inv.Ctx.WorkDir
	winCWDs := make([]string, len(winOrder))
	cwdSet := map[string]bool{curScopeDir: true}
	cwdList := []string{curScopeDir}
	for i, winID := range winOrder {
		cwd := curScopeDir
		if best := pickNvimPane(byWin[winID], tree); best != nil && best.CWD != "" {
			cwd = best.CWD
		}
		winCWDs[i] = cwd
		if !cwdSet[cwd] {
			cwdSet[cwd] = true
			cwdList = append(cwdList, cwd)
		}
	}
	g := inv.Service.Git(inv.Ctx)
	infoCache := resolveWindowGitInfoParallel(ctx, g, cwdList)
	curInfo := infoCache[curScopeDir]
	curCommon, curTop, curIsGit := curInfo.common, curInfo.root, curInfo.isGit

	for i, winID := range winOrder {
		winPanes := byWin[winID]
		best := pickNvimPane(winPanes, tree)
		if best == nil {
			continue
		}
		cwd := winCWDs[i]
		gi := infoCache[cwd]

		if scope == "local" {
			keep := false
			if curIsGit {
				if gi.isGit && gi.common == curCommon {
					keep = true
				} else if curTop != "" && pathWithinRoot(cwd, curTop) {
					keep = true
				}
			} else if pathWithinRoot(cwd, curScopeDir) {
				keep = true
			}
			if !keep {
				continue
			}
		}

		sessID := best.SessionID
		if sessID == "" && len(winPanes) > 0 {
			sessID = winPanes[0].SessionID
		}
		res.Windows = append(res.Windows, WindowJumpItem{
			WindowID:     winID,
			PaneID:       best.ID,
			SessionID:    sessID,
			SessionName:  sessNames[sessID],
			WindowName:   winNames[winID],
			CWD:          cwd,
			Path:         cwd,
			ProjectName:  gi.projName,
			Branch:       gi.branch,
			IsGit:        gi.isGit,
			GitRoot:      gi.root,
			GitCommonDir: gi.common,
			State:        "running",
			Jumpable:     true,
		})
	}
	return res, nil, nil
}
