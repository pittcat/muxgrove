package app

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"muxgrove/internal/cli"
	"muxgrove/internal/git"
	"muxgrove/internal/store"
)

type ProjectItem struct {
	store.Project
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	WorktreeCount     int    `json:"worktree_count"`
	ActiveCount       int    `json:"active_count"`
}

type WorkspaceItem struct {
	store.Workspace
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	State             string `json:"state"`
	Running           bool   `json:"running"`
	Jumpable          bool   `json:"jumpable,omitempty"`
}

type ListResult struct {
	Scope      string          `json:"scope"` // "project" or "global"
	ProjectID  string          `json:"project_id,omitempty"`
	Projects   []ProjectItem   `json:"projects,omitempty"`
	Workspaces []WorkspaceItem `json:"workspaces"`
	Partial    bool            `json:"partial"`
}

func workspaceItemFromStore(w store.Workspace, projOK bool) WorkspaceItem {
	item := WorkspaceItem{Workspace: w}
	if w.Archived {
		item.State = "archived"
	} else {
		item.State = "offline"
	}
	item.Available = true
	if !projOK {
		item.Available = false
		item.UnavailableReason = "project repository directory is missing"
		item.State = "unavailable"
	} else if !w.Bare && isMissingDir(w.Path) {
		item.Available = false
		item.UnavailableReason = "worktree path is missing"
		item.State = "missing"
	}
	return item
}

func registerProjectHandlers(m map[string]HandlerFunc) {
	m["project"] = handleProject
	m["list"] = handleList
	m["status"] = handleStatus
	m["pin"] = handlePin(true)
	m["unpin"] = handlePin(false)
	m["archive"] = handleArchive(true)
	m["restore"] = handleArchive(false)
}

func handleProject(ctx context.Context, inv *Invocation) (any, []string, error) {
	if len(inv.Args) == 0 {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "project requires a subcommand: add, scan, list, alias, group, set-template", cli.ExitInvalid)
	}
	sub := inv.Args[0]
	rest := inv.Args[1:]
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)

	switch sub {
	case "add":
		dir := inv.Ctx.WorkDir
		if len(rest) > 0 {
			dir = rest[0]
		}
		p, wss, err := inv.Service.RegisterRepo(ctx, st, g, dir)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"project": p, "worktree_count": len(wss)}, nil, nil

	case "scan":
		var roots []string
		depth := 4
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--depth":
				if i+1 >= len(rest) {
					return nil, nil, cli.NewError(cli.CodeInvalidInput, "--depth requires a value", cli.ExitInvalid)
				}
				i++
				d, err := strconv.Atoi(rest[i])
				if err != nil || d < 1 || d > 8 {
					return nil, nil, cli.NewError(cli.CodeInvalidInput, "invalid --depth value", cli.ExitInvalid)
				}
				depth = d
			default:
				roots = append(roots, rest[i])
			}
		}
		if len(roots) == 0 {
			roots = []string{inv.Ctx.WorkDir}
		}
		commonDirs, scanErrs := g.ScanRoots(ctx, roots, depth)
		var projects []store.Project
		for _, cd := range commonDirs {
			existing, err := st.FindProject(ctx, cd)
			if err != nil {
				p, _, rerr := inv.Service.RegisterRepo(ctx, st, g, cd)
				if rerr != nil {
					scanErrs[cd] = rerr.Error()
					continue
				}
				projects = append(projects, *p)
			} else {
				_, _ = inv.Service.SyncProjectWorktrees(ctx, st, g, existing)
				projects = append(projects, *existing)
			}
		}
		if projects == nil {
			projects = []store.Project{}
		}
		warnings := []string{}
		for p, msg := range scanErrs {
			warnings = append(warnings, fmt.Sprintf("scan %s: %s", p, msg))
		}
		return map[string]any{"projects": projects, "registered_count": len(projects), "errors": scanErrs}, warnings, nil

	case "list":
		projects, err := st.ListProjects(ctx)
		if err != nil {
			return nil, nil, err
		}
		items := make([]ProjectItem, 0, len(projects))
		for _, p := range projects {
			item := ProjectItem{Project: p, Available: true}
			wss, err := inv.Service.SyncProjectWorktrees(ctx, st, g, &p)
			if err != nil {
				item.Available = false
				item.UnavailableReason = err.Error()
				// Keep stored rows visible rather than wiping with empty results.
				wss, _ = st.ListWorkspaces(ctx, store.WorkspaceFilter{ProjectID: p.ProjectID, IncludeArchived: true})
			}
			for _, w := range wss {
				if !w.Archived {
					item.WorktreeCount++
					item.ActiveCount++
				}
			}
			items = append(items, item)
		}
		return map[string]any{"projects": items}, nil, nil

	case "alias":
		if len(rest) < 1 {
			return nil, nil, cli.NewError(cli.CodeInvalidInput, "usage: project alias <project> [alias]", cli.ExitInvalid)
		}
		p, err := resolveProject(ctx, st, inv, rest[0])
		if err != nil {
			return nil, nil, err
		}
		alias := ""
		if len(rest) > 1 {
			alias = rest[1]
		}
		if err := st.UpdateProjectMeta(ctx, p.ProjectID, &alias, nil, nil, nil); err != nil {
			return nil, nil, err
		}
		updated, _ := st.GetProject(ctx, p.ProjectID)
		return map[string]any{"project": updated}, nil, nil

	case "group":
		if len(rest) < 1 {
			return nil, nil, cli.NewError(cli.CodeInvalidInput, "usage: project group <project> [group]", cli.ExitInvalid)
		}
		p, err := resolveProject(ctx, st, inv, rest[0])
		if err != nil {
			return nil, nil, err
		}
		grp := ""
		if len(rest) > 1 {
			grp = rest[1]
		}
		if err := st.UpdateProjectMeta(ctx, p.ProjectID, nil, &grp, nil, nil); err != nil {
			return nil, nil, err
		}
		updated, _ := st.GetProject(ctx, p.ProjectID)
		return map[string]any{"project": updated}, nil, nil

	case "set-template":
		if len(rest) < 2 {
			return nil, nil, cli.NewError(cli.CodeInvalidInput, "usage: project set-template <project> <template>", cli.ExitInvalid)
		}
		p, err := resolveProject(ctx, st, inv, rest[0])
		if err != nil {
			return nil, nil, err
		}
		tmpl := rest[1]
		if err := st.UpdateProjectMeta(ctx, p.ProjectID, nil, nil, &tmpl, nil); err != nil {
			return nil, nil, err
		}
		return map[string]any{"project_id": p.ProjectID, "default_template": tmpl}, nil, nil
	default:
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "unknown project subcommand "+sub, cli.ExitInvalid)
	}
}

func resolveProject(ctx context.Context, st *store.Store, inv *Invocation, ref string) (*store.Project, error) {
	if ref == "" || ref == "current" {
		p, err := inv.Service.FindOrRegisterProjectForDir(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx.WorkDir)
		if err != nil {
			return nil, cli.NewError(cli.CodeNotFound, "current directory is not in a git repository", cli.ExitInvalid)
		}
		return p, nil
	}
	p, err := st.FindProject(ctx, ref)
	if err != nil {
		return nil, cli.NewError(cli.CodeNotFound, "project "+ref+" not found", cli.ExitInvalid)
	}
	return p, nil
}

func ensureLiveNvimProjectsRegistered(ctx context.Context, svc *Service, st *store.Store, g *git.Git, cctx *cli.Context, warnings *[]string) {
	if cctx.Socket == "" {
		return
	}
	existing, err := st.ListProjects(ctx)
	if err != nil {
		return
	}
	knownCommon := make(map[string]bool, len(existing))
	for _, p := range existing {
		if p.CommonDir != "" {
			knownCommon[p.CommonDir] = true
		}
	}
	cwds := liveNvimPaneCWDs(ctx, cctx.Socket, cctx.Env)
	var candidates []string
	seenDir := map[string]bool{}
	for _, cwd := range cwds {
		if cwd == "" || seenDir[cwd] {
			continue
		}
		seenDir[cwd] = true
		covered := false
		for _, p := range existing {
			if p.RootDir != "" && pathWithinRoot(cwd, p.RootDir) {
				covered = true
				break
			}
		}
		if !covered {
			candidates = append(candidates, cwd)
		}
	}
	if len(candidates) == 0 {
		return
	}
	infos := resolveWindowGitInfoParallel(ctx, g, candidates)
	var newCwds []string
	for _, cwd := range candidates {
		info := infos[cwd]
		if info.isGit && info.common != "" && !knownCommon[info.common] {
			knownCommon[info.common] = true
			newCwds = append(newCwds, cwd)
		}
	}
	sort.Strings(newCwds)
	for _, cwd := range newCwds {
		if _, _, err := svc.RegisterRepo(ctx, st, g, cwd); err != nil {
			*warnings = append(*warnings, fmt.Sprintf("auto-register %s: %v", cwd, err))
		}
	}
}

func handleList(ctx context.Context, inv *Invocation) (any, []string, error) {
	var projectRef string
	global := false
	onlyArchived := false
	includeArchived := false
	pinnedOnly := false
	waitingOnly := false
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--project":
			if i+1 < len(inv.Args) {
				i++
				projectRef = inv.Args[i]
			}
		case "--global", "--all":
			global = true
		case "--archived":
			onlyArchived = true
		case "--include-archived":
			includeArchived = true
		case "--pinned":
			pinnedOnly = true
		case "--waiting":
			waitingOnly = true
		}
	}

	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)
	res := ListResult{Scope: "global", Workspaces: []WorkspaceItem{}}
	var warnings []string

	if projectRef != "" {
		global = false
		p, err := resolveProject(ctx, st, inv, projectRef)
		if err != nil {
			return nil, nil, err
		}
		res.ProjectID = p.ProjectID
		res.Scope = "project"
	} else if !global {
		// Current project scope: register current repo if needed so unstarted repos are visible.
		if p, err := inv.Service.FindOrRegisterProjectForDir(ctx, st, g, inv.Ctx.WorkDir); err == nil {
			res.ProjectID = p.ProjectID
			res.Scope = "project"
		} else {
			res.Scope = "global"
		}
	}

	if res.Scope == "global" && !onlyArchived && !waitingOnly {
		ensureLiveNvimProjectsRegistered(ctx, inv.Service, st, g, inv.Ctx, &warnings)
	}

	projects, err := st.ListProjects(ctx)
	if err != nil {
		return nil, nil, err
	}
	items := make([]ProjectItem, 0, len(projects))
	projAvail := map[string]bool{}
	for _, p := range projects {
		if res.Scope == "project" && p.ProjectID != res.ProjectID {
			continue
		}
		pi := ProjectItem{Project: p, Available: true}
		_, err := inv.Service.SyncProjectWorktrees(ctx, st, g, &p)
		if err != nil {
			pi.Available = false
			pi.UnavailableReason = err.Error()
			res.Partial = true
			warnings = append(warnings, fmt.Sprintf("project %s: %s", p.Name, err.Error()))
		}
		projAvail[p.ProjectID] = pi.Available
		items = append(items, pi)
	}
	res.Projects = items

	wss, err := st.ListWorkspaces(ctx, store.WorkspaceFilter{
		ProjectID:       res.ProjectID,
		OnlyArchived:    onlyArchived,
		IncludeArchived: includeArchived,
		PinnedOnly:      pinnedOnly,
	})
	if err != nil {
		return nil, nil, err
	}
	for _, w := range wss {
		item := workspaceItemFromStore(w, projAvail[w.ProjectID])
		if res.Scope == "project" || !item.Archived || onlyArchived {
			res.Workspaces = append(res.Workspaces, item)
		}
	}
	enrichListRunning(ctx, inv.Ctx, st, res.Workspaces)
	if waitingOnly {
		wres, werr := handleAgentStatusLike(ctx, inv, true)
		waitingSet := map[string]bool{}
		if werr == nil {
			if m, ok := wres.(map[string]any); ok {
				if arr, ok := m["items"].([]AgentStatusItem); ok {
					for _, it := range arr {
						waitingSet[it.WorkspaceID] = true
					}
				}
			}
		}
		filtered := make([]WorkspaceItem, 0, len(res.Workspaces))
		for _, w := range res.Workspaces {
			if waitingSet[w.WorkspaceID] {
				filtered = append(filtered, w)
			}
		}
		res.Workspaces = filtered
	}
	return res, warnings, nil
}

func handleStatus(ctx context.Context, inv *Invocation) (any, []string, error) {
	return handleList(ctx, inv)
}

func handlePin(pinned bool) HandlerFunc {
	return func(ctx context.Context, inv *Invocation) (any, []string, error) {
		st, err := inv.Service.OpenStore(inv.Ctx)
		if err != nil {
			return nil, nil, err
		}
		defer st.Close()
		ref := ""
		if len(inv.Args) > 0 {
			ref = inv.Args[0]
		}
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		if err := st.SetWorkspaceFlags(ctx, ws.WorkspaceID, &pinned, nil, nil); err != nil {
			return nil, nil, err
		}
		return map[string]any{"workspace_id": ws.WorkspaceID, "pinned": pinned}, nil, nil
	}
}

func handleArchive(archived bool) HandlerFunc {
	return func(ctx context.Context, inv *Invocation) (any, []string, error) {
		st, err := inv.Service.OpenStore(inv.Ctx)
		if err != nil {
			return nil, nil, err
		}
		defer st.Close()
		ref := ""
		if len(inv.Args) > 0 {
			ref = inv.Args[0]
		}
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		if archived {
			// Archiving only changes visibility; also stop? R9: 归档仅改变可见性.
			if err := st.SetWorkspaceFlags(ctx, ws.WorkspaceID, nil, &archived, nil); err != nil {
				return nil, nil, err
			}
		} else {
			if err := st.SetWorkspaceFlags(ctx, ws.WorkspaceID, nil, &archived, nil); err != nil {
				return nil, nil, err
			}
		}
		return map[string]any{"workspace_id": ws.WorkspaceID, "archived": archived}, nil, nil
	}
}

var _ = cleanBranchRef
