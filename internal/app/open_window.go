package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/template"

	"muxgrove/internal/tmux"
)

func resolvedCleanPath(p string) string {
	clean := filepath.Clean(p)
	if rp, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(rp)
	}
	return clean
}

func pathWithinRoot(cwd, root string) bool {
	if cwd == "" || root == "" {
		return false
	}
	c := resolvedCleanPath(cwd)
	r := resolvedCleanPath(root)
	return c == r || strings.HasPrefix(c, r+string(os.PathSeparator))
}

func paneEditorScore(p tmux.PaneInfo) int {
	if p.Role == "editor" {
		return 4
	}
	if strings.Contains(p.Command, "nvim") {
		return 3
	}
	return 0
}

type pathReuseTarget struct {
	WindowID  string
	SessionID string
	PaneID    string
	RolePanes map[string]string
}

// findPathReuseWindow locates an existing window (managed or unmanaged) that already
// has panes inside target worktree root. Never creates or modifies tmux state.
func findPathReuseWindow(ctx context.Context, tc *tmux.Client, worktreePath string) (*pathReuseTarget, error) {
	panes, err := tmux.ListPanes(ctx, tc, "")
	if err != nil {
		return nil, err
	}
	type candWin struct {
		winID  string
		sessID string
		score  int
		panes  []tmux.PaneInfo
	}
	byID := map[string]*candWin{}
	var order []*candWin
	for _, p := range panes {
		if p.Dead || !pathWithinRoot(p.CWD, worktreePath) {
			continue
		}
		cw, ok := byID[p.WindowID]
		if !ok {
			cw = &candWin{winID: p.WindowID, sessID: p.SessionID}
			byID[p.WindowID] = cw
			order = append(order, cw)
		}
		cw.panes = append(cw.panes, p)
		if s := paneEditorScore(p); s > cw.score {
			cw.score = s
		}
	}
	if len(order) == 0 {
		return nil, nil
	}
	best := order[0]
	for _, cw := range order[1:] {
		if cw.score > best.score {
			best = cw
		}
	}

	pick := best.panes[0]
	for _, p := range best.panes {
		if paneEditorScore(p) > paneEditorScore(pick) {
			pick = p
		}
	}
	if paneEditorScore(pick) == 0 {
		if activeID, err := tc.RunChecked(ctx, "display-message", "-p", "-t", best.winID, "#{pane_id}"); err == nil {
			activeID = strings.TrimSpace(activeID)
			for _, p := range best.panes {
				if p.ID == activeID {
					pick = p
					break
				}
			}
		}
	}

	allWinPanes, _ := tmux.ListPanesInWindow(ctx, tc, best.winID)
	roles := map[string]string{}
	for _, p := range allWinPanes {
		if p.Role != "" {
			if _, exists := roles[p.Role]; !exists {
				roles[p.Role] = p.ID
			}
		}
	}
	return &pathReuseTarget{WindowID: best.winID, SessionID: best.sessID, PaneID: pick.ID, RolePanes: roles}, nil
}

func sanitizeWindowName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == '/':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 40 {
		out = out[:40]
	}
	if out == "" {
		return "wt"
	}
	return out
}

func windowNameForWorkspace(ctx context.Context, st *store.Store, ws *store.Workspace) string {
	// Window names carry the branch identity (e.g. main, feat/auth).
	if ws.Branch != "" {
		return sanitizeWindowName(ws.Branch)
	}
	return sanitizeWindowName(filepath.Base(ws.Path))
}

func projectSessionSlug(ctx context.Context, st *store.Store, ws *store.Workspace) string {
	base := filepath.Base(ws.Path)
	if proj, err := st.GetProject(ctx, ws.ProjectID); err == nil && proj != nil {
		switch {
		case proj.Alias != "":
			base = proj.Alias
		case proj.Name != "":
			base = proj.Name
		case proj.RootDir != "":
			base = filepath.Base(proj.RootDir)
		}
	}
	base = strings.TrimPrefix(base, ".")
	slug := sanitizeWindowName(base)
	slug = strings.ReplaceAll(slug, "/", "-")
	slug = strings.Trim(slug, "-.")
	if slug == "" {
		slug = "proj"
	}
	return slug
}

func createNewProjectSession(ctx context.Context, tc *tmux.Client, st *store.Store, ws *store.Workspace) (sessID, sessName, winID, paneID string, err error) {
	slug := projectSessionSlug(ctx, st, ws)
	name := "WT-" + slug
	id, wID, pID, actualSess, _, cerr := tmux.CreateProjectSession(ctx, tc, name, ws.Path, ws.ProjectID)
	if cerr != nil {
		short := ws.ProjectID
		if len(short) > 4 {
			short = short[:4]
		}
		id, wID, pID, actualSess, _, cerr = tmux.CreateProjectSession(ctx, tc, "WT-"+slug+"-"+short, ws.Path, ws.ProjectID)
		if cerr != nil {
			return "", "", "", "", cerr
		}
	}
	return id, actualSess, wID, pID, nil
}

func tagWindowForWorkspace(ctx context.Context, tc *tmux.Client, windowID, wsID, gen, path string) error {
	for _, kv := range [][2]string{
		{tmux.OptWindowWorkspace, wsID},
		{tmux.OptWindowGeneration, gen},
		{tmux.OptWindowPath, path},
	} {
		if err := tc.SetWindowOpt(ctx, windowID, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return tc.SetWindowOpt(ctx, windowID, "automatic-rename", "off")
}

// createWindowInProjectSession creates a branch-named window in the project's WT- session
// (creating the WT- session on first worktree) and applies template layout inside it.
func createWindowInProjectSession(ctx context.Context, cctx *cli.Context, tc *tmux.Client, st *store.Store, ws *store.Workspace, tmplRes *template.Resolved, res *OpenResult) error {
	gen := uuid.NewString()
	winName := windowNameForWorkspace(ctx, st, ws)
	projSessID, projSessName, found, ferr := tmux.FindProjectSession(ctx, tc, ws.ProjectID)
	if ferr != nil {
		return ferr
	}

	var winID, basePane, actualWinName string
	if found {
		hostSess := projSessID
		wID, bPane, aName, werr := tmux.CreateWindowInSession(ctx, tc, hostSess, winName, ws.Path, ws.WorkspaceID, gen, tmplRes.Env)
		if werr != nil {
			return &cli.AppError{
				Code: cli.CodeInternal, Exit: cli.ExitInternal, Message: "failed to create tmux window in project session: " + werr.Error(),
				Phase: "tmux_window", Result: res, Cause: werr,
			}
		}
		winID, basePane, actualWinName = wID, bPane, aName
		res.SessionID = projSessID
		res.SessionName = projSessName
	} else {
		hostSess, sessName, firstWin, firstPane, werr := createNewProjectSession(ctx, tc, st, ws)
		if werr != nil {
			return &cli.AppError{
				Code: cli.CodeInternal, Exit: cli.ExitInternal, Message: "failed to create WT project session: " + werr.Error(),
				Phase: "tmux_session", Result: res, Cause: werr,
			}
		}
		if err := tagWindowForWorkspace(ctx, tc, firstWin, ws.WorkspaceID, gen, ws.Path); err != nil {
			return err
		}
		if _, err := tc.RunChecked(ctx, "rename-window", "-t", firstWin, winName); err != nil {
			return err
		}
		winID, basePane, actualWinName = firstWin, firstPane, winName
		res.SessionID = hostSess
		res.SessionName = sessName
	}

	res.WindowID = winID
	res.WindowName = actualWinName
	res.Generation = gen
	res.Created = true
	res.Phase = "window_created"
	return runProvisionAndWindowLayout(ctx, cctx, tc, st, ws, tmplRes, winID, basePane, res)
}

func windowPlacementSkippedWindows(tmplRes *template.Resolved) (string, []string) {
	if tmplRes == nil || len(tmplRes.Panes) == 0 || len(tmplRes.Windows) <= 1 {
		return "", nil
	}
	firstIdx := tmplRes.Panes[0].WindowIndex
	used := map[int]bool{firstIdx: true}
	for _, p := range tmplRes.Panes {
		used[p.WindowIndex] = true
	}
	var skipped []string
	for i, name := range tmplRes.Windows {
		if i != firstIdx && used[i] {
			skipped = append(skipped, name)
		}
	}
	firstName := ""
	if firstIdx >= 0 && firstIdx < len(tmplRes.Windows) {
		firstName = tmplRes.Windows[firstIdx]
	}
	return firstName, skipped
}

func runProvisionAndWindowLayout(ctx context.Context, cctx *cli.Context, tc *tmux.Client, st *store.Store, ws *store.Workspace, tmplRes *template.Resolved, windowID, basePaneID string, res *OpenResult) error {
	if !ws.Provisioned {
		if _, perr := template.Provision(ctx, st, ws.WorkspaceID, tmplRes, ws.Path, cctx.Env); perr != nil {
			res.Phase = "provision"
			return &cli.AppError{
				Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true,
				Message: "template provisioning failed: " + perr.Error(),
				Phase:   "provision", Result: res, Cause: perr,
			}
		}
	}
	if ws.Template != tmplRes.Name {
		_ = st.SetWorkspaceTemplate(ctx, ws.WorkspaceID, tmplRes.Name)
	}
	if firstWin, skipped := windowPlacementSkippedWindows(tmplRes); len(skipped) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("window placement applies only first template window %q; skipped template windows: %s", firstWin, strings.Join(skipped, ", ")))
	}
	panes, lerr := tmux.ApplyWindowLayout(ctx, tc, windowID, tmplRes, basePaneID)
	res.Panes = panes
	res.Template = tmplRes.Name
	if lerr != nil {
		res.Phase = "layout"
		return &cli.AppError{
			Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true,
			Message: "window layout incomplete: " + lerr.Error(),
			Phase:   "layout", Result: res, Cause: lerr,
		}
	}
	return nil
}
