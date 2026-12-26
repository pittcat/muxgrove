package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"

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

	// Prefer editor/nvim pane inside chosen window; otherwise its active pane if cwd matches; else first match.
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
	if len(out) > 28 {
		out = out[:28]
	}
	if out == "" {
		return "wt"
	}
	return out
}

func windowNameForWorkspace(ctx context.Context, st *store.Store, ws *store.Workspace) string {
	if !ws.IsMain && ws.Branch != "" {
		return sanitizeWindowName(ws.Branch)
	}
	proj, err := st.GetProject(ctx, ws.ProjectID)
	base := filepath.Base(ws.Path)
	if err == nil && proj != nil {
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
	return sanitizeWindowName(base)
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

func resolveCallerSessionID(ctx context.Context, tc *tmux.Client, cctx *cli.Context) string {
	client := resolveClient(ctx, tc, cctx)
	if client != "" && tc.ClientExists(ctx, client) {
		if fromSess, _, _, err := tc.ClientLocation(ctx, client); err == nil && fromSess != "" {
			return fromSess
		}
	}
	pane := cctx.Pane
	if pane == "" {
		pane = cctx.EnvValue("TMUX_PANE")
	}
	if pane != "" {
		if s, err := tc.RunChecked(ctx, "display-message", "-p", "-t", pane, "#{session_id}"); err == nil {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
