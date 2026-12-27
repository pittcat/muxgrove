package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"muxgrove/internal/agent"
	"muxgrove/internal/cli"
	"muxgrove/internal/git"
	"muxgrove/internal/store"
	"muxgrove/internal/tmux"
)

type FocusResult struct {
	Requested bool   `json:"requested"`
	Switched  bool   `json:"switched"`
	Status    string `json:"status"` // switched, not_requested, switch_failed
	Client    string `json:"client,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Target    string `json:"target,omitempty"` // session/window/pane ID actually focused
}

type OpenResult struct {
	WorkspaceID   string                `json:"workspace_id"`
	ProjectID     string                `json:"project_id"`
	Path          string                `json:"path"`
	SessionID     string                `json:"session_id"`
	SessionName   string                `json:"session_name"`
	WindowID      string                `json:"window_id,omitempty"`
	WindowName    string                `json:"window_name,omitempty"`
	External      bool                  `json:"external,omitempty"` // jumped to an existing window not managed by muxgrove
	Template      string                `json:"template,omitempty"`
	TaskDelivery  *agent.DeliveryResult `json:"task_delivery,omitempty"`
	Panes         map[string]string     `json:"panes"`
	Reused        bool                  `json:"reused"`
	Created       bool                  `json:"created"`
	Phase         string                `json:"phase"`
	Generation    string                `json:"generation"`
	Socket        string                `json:"socket"`
	Focus         FocusResult           `json:"focus"`
	AttachCommand []string              `json:"attach_command,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
}

// sanitizeSessionName builds a readable session name; tmux session IDs are used for targeting.
func sanitizeSessionName(branch, path string, wsID string) string {
	base := branch
	if base == "" {
		base = filepath.Base(path)
	}
	var b strings.Builder
	for _, r := range base {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 28 {
		s = s[:28]
	}
	if s == "" {
		s = "wt"
	}
	suffix := wsID
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	return s + "-" + suffix
}

func resolveClient(ctx context.Context, tc *tmux.Client, cctx *cli.Context) string {
	if cctx.Client != "" {
		return cctx.Client
	}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		if cctx.Env != nil {
			for _, kv := range cctx.Env {
				if strings.HasPrefix(kv, "TMUX_PANE=") {
					pane = strings.TrimPrefix(kv, "TMUX_PANE=")
					break
				}
			}
		}
		if name, err := tc.RunChecked(ctx, "display-message", "-p", "-t", pane, "#{client_name}"); err == nil {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

// VerifyBinding checks that a stored binding still corresponds to a managed
// session on the same socket with matching generation, workspace ID and path.
func VerifyBinding(ctx context.Context, tc *tmux.Client, b *store.Binding, ws *store.Workspace, sessions []tmux.SessionInfo) (live bool, conflict bool, reason string) {
	if b == nil || b.Status != "active" {
		return false, false, "binding not active"
	}
	for _, s := range sessions {
		if s.ID == b.SessionID {
			if s.Generation != b.Generation || s.WorkspaceID != ws.WorkspaceID {
				return false, true, "session ID is in use by a different generation or workspace; refusing to operate on stale/foreign session"
			}
			if s.WorktreePath != "" && filepath.Clean(s.WorktreePath) != filepath.Clean(ws.Path) {
				return false, true, "session path mismatch with workspace path"
			}
			return true, false, ""
		}
	}
	return false, false, "session no longer exists on socket"
}

func (s *Service) OpenWorkspace(ctx context.Context, cctx *cli.Context, wsID string, templateOverride string, background bool, explicitClient bool, task *agent.TaskRequest) (*OpenResult, error) {
	st, err := s.OpenStore(cctx)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	g := s.Git(cctx)
	ws, err := s.ResolveWorkspace(ctx, st, g, cctx, wsID)
	if err != nil {
		return nil, err
	}
	return s.OpenWorkspaceByID(ctx, cctx, st, g, ws, templateOverride, background, explicitClient, task)
}

// OpenWorkspaceByID performs template/trust preflight, binding verification,
// creation or reuse, template provisioning and layout repair, and focus switching.

func (s *Service) OpenWorkspaceByID(ctx context.Context, cctx *cli.Context, st *store.Store, g *git.Git, ws *store.Workspace, templateOverride string, background bool, explicitClient bool, task *agent.TaskRequest) (*OpenResult, error) {
	if ws.Bare {
		return nil, cli.NewError(cli.CodeInvalidInput, "bare repository has no worktree directory to open", cli.ExitInvalid)
	}
	if info, err := os.Stat(ws.Path); err != nil || !info.IsDir() {
		return nil, cli.NewError(cli.CodeConflict, fmt.Sprintf("worktree path %s does not exist; recreate worktree first", ws.Path), cli.ExitConflict)
	}
	if ws.Locked {
		// Locked worktrees can still be opened; lock only blocks removal.
	}
	tc := tmux.NewClient(cctx.Socket, cctx.Env)
	if !tc.Available() {
		return nil, cli.NewError(cli.CodeDependencyMissing, "tmux binary not found", cli.ExitDependency)
	}

	// Per workspace+socket lock held around external mutation to serialize concurrent opens.
	lock, err := acquireLock(cctx, "open-"+ws.WorkspaceID+"-"+shortHash(cctx.Socket))
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	// Re-read workspace from store after acquiring lock (path may have moved).
	ws, err = st.GetWorkspace(ctx, ws.WorkspaceID)
	if err != nil {
		return nil, err
	}

	tmplRes, err := s.resolveTemplateForWorkspace(ctx, cctx, st, ws, templateOverride)
	if err != nil {
		return nil, &cli.AppError{Code: cli.CodeInvalidInput, Exit: cli.ExitInvalid, Phase: "template_preflight", Message: err.Error(), Cause: err}
	}
	if !tmplRes.Trusted {
		return nil, &cli.AppError{
			Code: cli.CodeTrustRequired, Exit: cli.ExitConflict, Phase: "trust",
			Message: fmt.Sprintf("project template %q config is untrusted or changed; review preview then run template trust (or pass --template minimal)", tmplRes.Name),
			Result:  tmplRes,
		}
	}
	if templateOverride != "" {
		_ = st.SetWorkspaceTemplate(ctx, ws.WorkspaceID, templateOverride)
	}

	res := &OpenResult{
		WorkspaceID: ws.WorkspaceID,
		ProjectID:   ws.ProjectID,
		Path:        ws.Path,
		Socket:      cctx.Socket,
		Panes:       map[string]string{},
	}

	binding, berr := st.GetBinding(ctx, ws.WorkspaceID, cctx.Socket)
	if berr != nil && !sqlErrNotFound(berr) {
		return nil, berr
	}

	sessions, serr := tmux.ListManagedSessions(ctx, tc)
	if serr != nil {
		return nil, cli.NewError(cli.CodeDependencyMissing, "cannot query tmux server on socket "+cctx.Socket+": "+serr.Error(), cli.ExitDependency)
	}

	if binding != nil {
		live, conflict, reason := VerifyBinding(ctx, tc, binding, ws, sessions)
		if conflict {
			return nil, cli.NewError(cli.CodeConflict, reason, cli.ExitConflict)
		}
		if live {
			res.Reused = true
			res.SessionID = binding.SessionID
			res.Generation = binding.Generation
			for _, s := range sessions {
				if s.ID == binding.SessionID {
					res.SessionName = s.Name
				}
			}
			panes, perr := tmux.ListPanes(ctx, tc, binding.SessionID)
			if perr == nil {
				for _, p := range panes {
					if p.Role != "" {
						res.Panes[p.Role] = p.ID
					}
				}
			}
			lerr := s.runProvisionAndLayout(ctx, cctx, tc, st, ws, tmplRes, binding.SessionID, "", res, false)
			terr := s.deliverInitialTaskIfAny(ctx, cctx, st, ws, task, res)
			if lerr != nil {
				return res, lerr
			}
			if terr != nil {
				return res, terr
			}
			res.Phase = "reused"
		}
	}

	var explicitFocusPane string
	var externalPathReuse bool
	if res.SessionID == "" && cctx.Placement == "window" {
		var winEnv *tmux.WindowEnvironment
		var pt *pathReuseTarget
		if len(sessions) > 0 {
			var werr error
			winEnv, werr = tmux.ResolveWindowEnvironment(ctx, tc, ws.WorkspaceID)
			if werr != nil {
				return res, werr
			}
			if winEnv == nil {
				var perr error
				pt, perr = findPathReuseWindow(ctx, tc, ws.Path)
				if perr != nil {
					return res, cli.NewError(cli.CodeInternal, "path window lookup failed: "+perr.Error(), cli.ExitInternal)
				}
			}
		}
		if winEnv != nil {
			res.Reused = true
			res.SessionID = winEnv.SessionID
			res.WindowID = winEnv.WindowID
			res.WindowName = winEnv.WindowName
			res.Generation = winEnv.Generation
			res.Panes = winEnv.Panes
			res.Template = tmplRes.Name
			_ = tc.SetWindowOpt(ctx, winEnv.WindowID, "remain-on-exit", "failed")
			res.Phase = "window_reused"
			if lerr := runProvisionAndWindowLayout(ctx, cctx, tc, st, ws, tmplRes, winEnv.WindowID, "", res); lerr != nil {
				return res, lerr
			}
		} else if pt != nil {
			res.Reused = true
			res.External = true
			res.SessionID = pt.SessionID
			res.WindowID = pt.WindowID
			res.Panes = pt.RolePanes
			res.Phase = "path_reused"
			explicitFocusPane = pt.PaneID
			externalPathReuse = true
			if n, err := tc.RunChecked(ctx, "display-message", "-p", "-t", pt.WindowID, "#{window_name}"); err == nil {
				res.WindowName = strings.TrimSpace(n)
			}
		} else {
			if werr := createWindowInProjectSession(ctx, cctx, tc, st, ws, tmplRes, res); werr != nil {
				return res, werr
			}
		}
	}
	if cctx.Placement == "window" && res.WindowID != "" && !externalPathReuse {
		_ = recordManagedWindowSocket(ctx, st, cctx.Socket)
	}

	if res.SessionID == "" {
		// Also check for an existing live session carrying this workspace ID (e.g. DB lost or binding row deleted).
		gen := uuid.NewString()
		for _, s := range sessions {
			if s.WorkspaceID == ws.WorkspaceID {
				// Found orphaned managed session; verify path and adopt only if generation consistent.
				b := &store.Binding{WorkspaceID: ws.WorkspaceID, Socket: cctx.Socket, Generation: s.Generation, SessionID: s.ID, Status: "active"}
				if live, _, _ := VerifyBinding(ctx, tc, b, ws, sessions); live {
					res.Reused = true
					res.SessionID = s.ID
					res.SessionName = s.Name
					res.Generation = s.Generation
					panes, _ := tmux.ListPanes(ctx, tc, s.ID)
					for _, p := range panes {
						if p.Role != "" {
							res.Panes[p.Role] = p.ID
						}
					}
					_ = st.SaveBinding(ctx, &store.Binding{
						WorkspaceID: ws.WorkspaceID, Socket: cctx.Socket, Generation: s.Generation,
						SessionID: s.ID, SessionName: s.Name, Panes: res.Panes, Status: "active",
					})
					res.Phase = "reused"
					break
				}
			}
		}
		if res.SessionID == "" {
			name := sanitizeSessionName(ws.Branch, ws.Path, ws.WorkspaceID)
			sess, panes, err := tmux.CreateSession(ctx, tc, name, ws.Path, ws.WorkspaceID, gen)
			if err != nil {
				return res, &cli.AppError{
					Code: cli.CodeInternal, Exit: cli.ExitInternal, Message: "failed to create tmux session: " + err.Error(),
					Phase: "tmux_session", Result: res, Cause: err,
				}
			}
			res.Created = true
			res.SessionID = sess.ID
			res.SessionName = sess.Name
			res.Generation = gen
			res.Panes = panes
			res.Phase = "session_created"

			// Persist binding before layout/task dispatch so partial failures can be retried safely.
			b := &store.Binding{
				WorkspaceID: ws.WorkspaceID, Socket: cctx.Socket, Generation: gen,
				SessionID: sess.ID, SessionName: sess.Name, Panes: res.Panes, Status: "active",
			}
			if err := st.SaveBinding(ctx, b); err != nil {
				return res, err
			}
			basePane := panes["shell"]
			lerr := s.runProvisionAndLayout(ctx, cctx, tc, st, ws, tmplRes, sess.ID, basePane, res, true)
			terr := s.deliverInitialTaskIfAny(ctx, cctx, st, ws, task, res)
			if lerr != nil {
				return res, lerr
			}
			if terr != nil {
				return res, terr
			}
		}
	}

	focusPane := explicitFocusPane
	if focusPane == "" {
		if tmplRes.FocusRole != "" {
			focusPane = res.Panes[tmplRes.FocusRole]
		}
	}
	if focusPane == "" {
		focusPane = pickFirstPane(res.Panes, "editor", "shell")
	}
	if task != nil && task.Task != "" && res.TaskDelivery == nil && !externalPathReuse {
		if terr := s.deliverInitialTaskIfAny(ctx, cctx, st, ws, task, res); terr != nil {
			return res, terr
		}
	}
	res.Focus = performFocus(ctx, cctx, tc, st, ws.WorkspaceID, res.SessionID, focusPane, background, explicitClient)
	st.TouchWorkspaceOpened(ctx, ws.WorkspaceID)
	res.AttachCommand = []string{"tmux", "-S", cctx.Socket, "attach-session", "-t", res.SessionID}
	if res.Focus.Status == "switch_failed" {
		return res, &cli.AppError{
			Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true,
			Message: "workspace ready but client focus failed: " + res.Focus.Reason,
			Phase:   "focus", Result: res,
			Actions: []cli.Action{{Label: "Focus now", Action: "focus", Args: []string{"focus", ws.WorkspaceID}}},
		}
	}
	return res, nil
}

func pickFirstPane(panes map[string]string, preferred ...string) string {
	for _, p := range preferred {
		if id, ok := panes[p]; ok && id != "" {
			return id
		}
	}
	// Deterministic order for map keys.
	keys := make([]string, 0, len(panes))
	for k := range panes {
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return ""
	}
	// Avoid importing sort separately by simple selection of smallest key.
	minK := keys[0]
	for _, k := range keys {
		if k < minK {
			minK = k
		}
	}
	return panes[minK]
}

func performFocus(ctx context.Context, cctx *cli.Context, tc *tmux.Client, st *store.Store, workspaceID, sessionID, paneID string, background, explicitClient bool) FocusResult {
	focus := FocusResult{Requested: !background}
	if background {
		focus.Status = "not_requested"
		focus.Reason = "background open requested"
		return focus
	}
	client := resolveClient(ctx, tc, cctx)
	focus.Client = client
	if client == "" {
		focus.Status = "not_requested"
		focus.Reason = "no tmux client context; session prepared without switching any client"
		return focus
	}
	if !tc.ClientExists(ctx, client) {
		focus.Status = "switch_failed"
		focus.Reason = fmt.Sprintf("tmux client %q is not attached to socket %s", client, cctx.Socket)
		return focus
	}
	target := sessionID
	if paneID != "" && tc.TargetExists(ctx, "pane", paneID) {
		target = paneID
	}
	fromSess, fromWin, fromPane, _ := tc.ClientLocation(ctx, client)
	if err := tc.SwitchClient(ctx, client, target); err != nil {
		focus.Status = "switch_failed"
		focus.Reason = err.Error()
		return focus
	}
	// Update history only after a successful switch that changed position.
	if fromSess != sessionID || fromPane != target {
		toWin := ""
		if out, werr := tc.RunChecked(ctx, "display-message", "-p", "-t", target, "#{window_id}"); werr == nil {
			toWin = strings.TrimSpace(out)
		}
		_ = st.RecordVisit(ctx, &store.Visit{
			Socket: cctx.Socket, ClientID: client, WorkspaceID: workspaceID,
			ToSessionID: sessionID, ToWindowID: toWin, ToPaneID: paneID,
			FromSession: fromSess, FromWindow: fromWin, FromPane: fromPane,
		})
	}
	focus.Status = "switched"
	focus.Switched = true
	focus.Target = target
	return focus
}

func registerOpenHandlers(m map[string]HandlerFunc) {
	m["open"] = handleOpen
	m["last"] = handleLast
	m["focus"] = handleFocus
	m["windows"] = handleWindows
}

func handleOpen(ctx context.Context, inv *Invocation) (any, []string, error) {
	var wsRef, taskText, taskRole string
	background := false
	explicitClient := inv.Ctx.Client != ""
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--task":
			if i+1 < len(inv.Args) {
				i++
				taskText = inv.Args[i]
			}
		case "--task-role", "--role":
			if i+1 < len(inv.Args) {
				i++
				taskRole = inv.Args[i]
			}
		}
	}
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--background", "-b":
			background = true
		case "--client":
			if i+1 < len(inv.Args) {
				i++
				inv.Ctx.Client = inv.Args[i]
				explicitClient = true
			}
		case "--template":
			if i+1 < len(inv.Args) {
				i++
				inv.Ctx.Template = inv.Args[i]
			}
		case "--workspace":
			if i+1 < len(inv.Args) {
				i++
				wsRef = inv.Args[i]
			}
		case "--task", "--task-role", "--role":
			i++ // value already parsed
		default:
			if wsRef == "" {
				wsRef = inv.Args[i]
			}
		}
	}
	var taskReq *agent.TaskRequest
	if taskText != "" {
		taskReq = &agent.TaskRequest{Task: taskText, Role: taskRole, Provider: inv.Ctx.Provider}
	}
	res, err := inv.Service.OpenWorkspace(ctx, inv.Ctx, wsRef, inv.Ctx.Template, background, explicitClient, taskReq)
	if err != nil {
		var ae *cli.AppError
		if errors.As(err, &ae) && ae.Result != nil {
			return ae.Result, nil, err
		}
		return res, nil, err
	}
	if res != nil {
		return res, res.Warnings, nil
	}
	return res, nil, nil
}

func handleLast(ctx context.Context, inv *Invocation) (any, []string, error) {
	background := false
	for i := 0; i < len(inv.Args); i++ {
		if inv.Args[i] == "--client" && i+1 < len(inv.Args) {
			inv.Ctx.Client = inv.Args[i+1]
			i++
		} else if inv.Args[i] == "--background" {
			background = true
		}
	}
	tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
	client := resolveClient(ctx, tc, inv.Ctx)
	if client == "" || !tc.ClientExists(ctx, client) {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "cannot determine an attached tmux client for last", cli.ExitInvalid)
	}
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()

	visits, err := st.RecentVisits(ctx, inv.Ctx.Socket, client, 20)
	if err != nil {
		return nil, nil, err
	}
	curSess, curWin, curPane, _ := tc.ClientLocation(ctx, client)
	_ = background

	isExactPosMatch := func(kind, id string) bool {
		return (kind == "pane" && id != "" && id == curPane) || (kind == "window" && id != "" && id == curWin)
	}

	// Walk recent visits newest-first. Prefer From (origin) unless client is already
	// at From's exact pane/window, in which case use To -- yielding A<->B toggling.
	// Each endpoint expands live targets in pane -> window -> session order.
	for _, v := range visits {
		fromLv := liveVisitLevels(ctx, tc, "from", v.FromSession, v.FromWindow, v.FromPane)
		toLv := liveVisitLevels(ctx, tc, "to", v.ToSessionID, v.ToWindowID, v.ToPaneID)
		var cands []visitLevelTarget
		if len(fromLv) > 0 && isExactPosMatch(fromLv[0].kind, fromLv[0].id) {
			cands = append(append([]visitLevelTarget{}, toLv...), fromLv...)
		} else {
			cands = append(append([]visitLevelTarget{}, fromLv...), toLv...)
		}
		for _, c := range cands {
			if c.id == "" || isExactPosMatch(c.kind, c.id) {
				continue
			}
			if c.src == "to" && c.kind == "session" && c.id == curSess {
				continue
			}
			if tc.SwitchClient(ctx, client, c.id) == nil {
				if v.WorkspaceID != "" {
					st.TouchWorkspaceOpened(ctx, v.WorkspaceID)
				}
				return map[string]any{
					"client": client, "switched": true, "target": c.id, "kind": c.kind,
					"from_win": curWin, "from_pane": curPane,
				}, nil, nil
			}
		}
	}
	return nil, nil, cli.NewError(cli.CodeNotFound, "no previous location to return to (client is already at last known location or history is empty)", cli.ExitInvalid)
}

type visitLevelTarget struct {
	kind string
	id   string
	src  string
}

func liveVisitLevels(ctx context.Context, tc *tmux.Client, src, sess, win, pane string) []visitLevelTarget {
	var out []visitLevelTarget
	for _, lv := range [][2]string{{"pane", pane}, {"window", win}, {"session", sess}} {
		if lv[1] != "" && tc.TargetExists(ctx, lv[0], lv[1]) {
			out = append(out, visitLevelTarget{kind: lv[0], id: lv[1], src: src})
		}
	}
	return out
}

func handleFocus(ctx context.Context, inv *Invocation) (any, []string, error) {
	var ref, role, winFlag, paneFlag string
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--client":
			if i+1 < len(inv.Args) {
				i++
				inv.Ctx.Client = inv.Args[i]
			}
		case "--role":
			if i+1 < len(inv.Args) {
				i++
				role = inv.Args[i]
			}
		case "--workspace":
			if i+1 < len(inv.Args) {
				i++
				ref = inv.Args[i]
			}
		case "--window":
			if i+1 < len(inv.Args) {
				i++
				winFlag = inv.Args[i]
			}
		case "--pane":
			if i+1 < len(inv.Args) {
				i++
				paneFlag = inv.Args[i]
			}
		default:
			if ref == "" {
				ref = inv.Args[i]
			}
		}
	}
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()

	if winFlag != "" || paneFlag != "" {
		tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
		targetWin := winFlag
		targetPane := paneFlag
		if targetWin != "" {
			if !tc.TargetExists(ctx, "window", targetWin) {
				return nil, nil, cli.NewError(cli.CodeNotFound, "target window no longer exists on socket", cli.ExitInvalid)
			}
			if targetPane == "" {
				wp, werr := tmux.ListPanesInWindow(ctx, tc, targetWin)
				if werr != nil || len(wp) == 0 {
					return nil, nil, cli.NewError(cli.CodeNotFound, "target window has no panes on socket", cli.ExitInvalid)
				}
				bestIdx := -1
				for idx, p := range wp {
					if p.Dead {
						continue
					}
					if bestIdx == -1 || paneEditorScore(p) > paneEditorScore(wp[bestIdx]) {
						bestIdx = idx
					}
				}
				if bestIdx == -1 {
					return nil, nil, cli.NewError(cli.CodeNotFound, "target window has no live pane", cli.ExitInvalid)
				}
				targetPane = wp[bestIdx].ID
			}
		}
		if targetPane == "" || !tc.TargetExists(ctx, "pane", targetPane) {
			return nil, nil, cli.NewError(cli.CodeNotFound, "target pane no longer exists on socket", cli.ExitInvalid)
		}
		sessOut, serr := tc.RunChecked(ctx, "display-message", "-p", "-t", targetPane, "#{session_id}\t#{window_id}")
		if serr != nil {
			return nil, nil, cli.NewError(cli.CodeInternal, "cannot resolve target session: "+serr.Error(), cli.ExitInternal)
		}
		parts := strings.Split(strings.TrimRight(sessOut, "\r\n"), "\t")
		targetSess := parts[0]
		if targetWin == "" && len(parts) > 1 {
			targetWin = strings.TrimSpace(parts[1])
		}
		f := performFocus(ctx, inv.Ctx, tc, st, "", targetSess, targetPane, false, true)
		if f.Status != "switched" {
			return map[string]any{"focus": f}, nil, cli.NewError(cli.CodeConflict, f.Reason, cli.ExitConflict)
		}
		return map[string]any{"focus": f, "session_id": targetSess, "window_id": targetWin, "pane_id": targetPane}, nil, nil
	}
	ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
	// Focus an existing window by worktree path reuse without tagging it or creating bindings,
	// so external windows stay outside stop/remove lifecycle ownership.
	tryPathReuse := func() (any, bool, error) {
		pt, perr := findPathReuseWindow(ctx, tc, ws.Path)
		if perr != nil {
			return nil, false, perr
		}
		if pt == nil {
			return nil, false, nil
		}
		f := performFocus(ctx, inv.Ctx, tc, st, ws.WorkspaceID, pt.SessionID, pt.PaneID, false, true)
		if f.Status != "switched" {
			return map[string]any{"focus": f}, true, cli.NewError(cli.CodeConflict, f.Reason, cli.ExitConflict)
		}
		return map[string]any{"focus": f, "session_id": pt.SessionID, "window_id": pt.WindowID, "pane_id": pt.PaneID, "external": true}, true, nil
	}
	binding, err := st.GetBinding(ctx, ws.WorkspaceID, inv.Ctx.Socket)
	if err != nil || binding == nil {
		if winEnv, werr := tmux.ResolveWindowEnvironment(ctx, tc, ws.WorkspaceID); werr == nil && winEnv != nil {
			paneID := ""
			if role != "" {
				paneID = winEnv.Panes[role]
				if paneID == "" {
					return nil, nil, cli.NewError(cli.CodeNotFound, "no pane with role "+role, cli.ExitInvalid)
				}
			} else {
				paneID = pickFirstPane(winEnv.Panes, "editor", "shell")
			}
			f := performFocus(ctx, inv.Ctx, tc, st, ws.WorkspaceID, winEnv.SessionID, paneID, false, true)
			if f.Status != "switched" {
				return map[string]any{"focus": f}, nil, cli.NewError(cli.CodeConflict, f.Reason, cli.ExitConflict)
			}
			return map[string]any{"focus": f, "session_id": winEnv.SessionID, "window_id": winEnv.WindowID, "pane_id": paneID}, nil, nil
		}
		if res, ok, perr := tryPathReuse(); ok {
			return res, nil, perr
		}
		return nil, nil, cli.NewError(cli.CodeNotFound, "workspace has no running window or binding on this socket; open it first", cli.ExitInvalid)
	}
	sessions, err := tmux.ListManagedSessions(ctx, tc)
	if err != nil {
		return nil, nil, err
	}
	live, conflict, reason := VerifyBinding(ctx, tc, binding, ws, sessions)
	if conflict {
		return nil, nil, cli.NewError(cli.CodeConflict, reason, cli.ExitConflict)
	}
	if !live {
		if res, ok, perr := tryPathReuse(); ok {
			return res, nil, perr
		}
		return nil, nil, cli.NewError(cli.CodeNotFound, "workspace session is not running on this socket", cli.ExitInvalid)
	}
	panes, err := tmux.ListPanes(ctx, tc, binding.SessionID)
	if err != nil {
		return nil, nil, err
	}
	paneID := ""
	for _, p := range panes {
		if role != "" && p.Role == role {
			paneID = p.ID
			break
		}
	}
	if role != "" && paneID == "" {
		return nil, nil, cli.NewError(cli.CodeNotFound, "no pane with role "+role, cli.ExitInvalid)
	}
	if paneID == "" {
		paneID = pickFirstPane(binding.Panes, "editor", "shell")
	}
	f := performFocus(ctx, inv.Ctx, tc, st, ws.WorkspaceID, binding.SessionID, paneID, false, true)
	if f.Status != "switched" {
		return map[string]any{"focus": f}, nil, cli.NewError(cli.CodeConflict, f.Reason, cli.ExitConflict)
	}
	return map[string]any{"focus": f, "session_id": binding.SessionID, "pane_id": paneID}, nil, nil
}

// enrichListRunning merges live tmux session info and tagged window info on current socket.
func enrichListRunning(ctx context.Context, cctx *cli.Context, st *store.Store, items []WorkspaceItem) {
	bindings, err := st.ListBindings(ctx, "")
	if err != nil {
		return
	}
	sockets := map[string]bool{cctx.Socket: true}
	for _, b := range bindings {
		if b.Status == "active" {
			sockets[b.Socket] = true
		}
	}
	sessionsBySock := map[string][]tmux.SessionInfo{}
	clientsBySock := map[string]*tmux.Client{}
	winWSBySock := map[string]map[string]bool{}
	for sock := range sockets {
		tc := tmux.NewClient(sock, cctx.Env)
		sessions, err := tmux.ListManagedSessions(ctx, tc)
		if err != nil {
			continue
		}
		clientsBySock[sock] = tc
		sessionsBySock[sock] = sessions
		winWSBySock[sock] = map[string]bool{}
		if wins, werr := tmux.ListManagedWindows(ctx, tc); werr == nil {
			for _, w := range wins {
				if w.WorkspaceID != "" {
					winWSBySock[sock][w.WorkspaceID] = true
				}
			}
		}
	}
	for i := range items {
		ws := &items[i]
		running := false
		if b, err := st.GetBinding(ctx, ws.WorkspaceID, cctx.Socket); err == nil && b.Status == "active" {
			tc, ok := clientsBySock[cctx.Socket]
			if ok {
				live, _, _ := VerifyBinding(ctx, tc, b, &ws.Workspace, sessionsBySock[cctx.Socket])
				if live {
					running = true
				} else {
					_ = st.SetBindingStatus(ctx, ws.WorkspaceID, cctx.Socket, "stale")
				}
			}
		}
		if !running && winWSBySock[cctx.Socket][ws.WorkspaceID] {
			running = true
		}
		if running && !ws.Archived {
			ws.Running = true
			ws.State = "running"
		}
	}

	// Jump candidates include already-open windows matched by worktree path even when they
	// are external (untagged, no session binding); focus() resolves them via findPathReuseWindow.
	tcc := tmux.NewClient(cctx.Socket, cctx.Env)
	openCWDs := []string{}
	if panes, err := tmux.ListPanes(ctx, tcc, ""); err == nil {
		for _, p := range panes {
			if !p.Dead && p.CWD != "" {
				openCWDs = append(openCWDs, p.CWD)
			}
		}
	}
	for i := range items {
		ws := &items[i]
		if ws.Running {
			ws.Jumpable = true
			continue
		}
		if ws.Archived || !ws.Available || ws.Path == "" {
			continue
		}
		for _, cwd := range openCWDs {
			if pathWithinRoot(cwd, ws.Path) {
				ws.Jumpable = true
				break
			}
		}
	}
}

func (s *Service) deliverInitialTaskIfAny(ctx context.Context, cctx *cli.Context, st *store.Store, ws *store.Workspace, task *agent.TaskRequest, res *OpenResult) error {
	if task == nil || task.Task == "" || res.TaskDelivery != nil {
		return nil
	}
	req := *task
	req.WorkspaceID = ws.WorkspaceID
	res.TaskDelivery = nil
	dr, err := agent.DeliverTask(ctx, st, cctx, req)
	res.TaskDelivery = dr
	if err != nil {
		var ae *cli.AppError
		if errors.As(err, &ae) {
			ae.Result = res
			return ae
		}
		return &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Phase: "task_dispatch", Message: err.Error(), Result: res, Cause: err}
	}
	return nil
}
