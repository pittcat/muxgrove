package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"muxgrove/internal/cli"
	"muxgrove/internal/git"
	"muxgrove/internal/store"
	"muxgrove/internal/template"
	"muxgrove/internal/tmux"
)

type EnvImpact struct {
	Socket      string   `json:"socket"`
	WorkspaceID string   `json:"workspace_id"`
	SessionID   string   `json:"session_id"`
	SessionName string   `json:"session_name,omitempty"`
	WindowID    string   `json:"window_id,omitempty"`
	WindowName  string   `json:"window_name,omitempty"`
	Generation  string   `json:"generation,omitempty"`
	Scope       string   `json:"scope,omitempty"` // "session" or "window"
	State       string   `json:"state"`           // running, stale, unreachable, conflict
	Clients     []string `json:"clients"`
	PaneCount   int      `json:"pane_count"`
	Note        string   `json:"note,omitempty"`
}

type PreflightResult struct {
	Kind                string             `json:"kind"` // stop or remove
	WorkspaceID         string             `json:"workspace_id"`
	ProjectID           string             `json:"project_id"`
	Path                string             `json:"path"`
	Branch              string             `json:"branch"`
	IsMain              bool               `json:"is_main"`
	Locked              bool               `json:"locked"`
	Blocked             bool               `json:"blocked"`
	Reasons             []string           `json:"reasons"`
	Status              git.WorktreeStatus `json:"git_status"`
	Environments        []EnvImpact        `json:"environments"`
	TargetEnvironment   *EnvImpact         `json:"target_environment,omitempty"` // on current socket for stop
	ClosableWindowCount int                `json:"closable_window_count,omitempty"`
	CanCloseWindows     bool               `json:"can_close_windows,omitempty"`
	BranchProtected     bool               `json:"branch_protected,omitempty"`
	ConfirmToken        string             `json:"confirm_token,omitempty"`
	TokenExpiresAt      int64              `json:"token_expires_at,omitempty"`
}

type confirmRecord struct {
	Token       string `json:"token"`
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspace_id"`
	Digest      string `json:"digest"`
	CreatedAt   int64  `json:"created_at"`
	ExpiresAt   int64  `json:"expires_at"`
}

func computePreflightDigest(p *PreflightResult) string {
	// Digest excludes token and reasons order differences; hashes git status + identity + env binding states.
	h := sha256Hex(fmt.Sprintf("%s|%s|%s|%s|%s|%t", p.WorkspaceID, p.Path, p.Branch, p.Status.Digest, p.Kind, p.Blocked))
	for _, e := range p.Environments {
		h = sha256Hex(h + fmt.Sprintf("|%s|%s|%s|%s|%s|%s", e.Socket, e.SessionID, e.WindowID, e.Generation, e.State, e.WorkspaceID))
	}
	return h
}

const managedWindowSocketsKey = "window_sockets:managed"

func loadManagedWindowSockets(ctx context.Context, st *store.Store) []string {
	raw, ok, err := st.GetPreference(ctx, managedWindowSocketsKey)
	if err != nil || !ok || raw == "" {
		return nil
	}
	var socks []string
	if json.Unmarshal([]byte(raw), &socks) != nil {
		return nil
	}
	out := make([]string, 0, len(socks))
	for _, s := range socks {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func recordManagedWindowSocket(ctx context.Context, st *store.Store, socket string) error {
	if strings.TrimSpace(socket) == "" {
		return nil
	}
	socks := loadManagedWindowSockets(ctx, st)
	for _, s := range socks {
		if s == socket {
			return nil
		}
	}
	socks = append(socks, socket)
	sort.Strings(socks)
	raw, err := json.Marshal(socks)
	if err != nil {
		return err
	}
	return st.SetPreference(ctx, managedWindowSocketsKey, string(raw))
}

func isProtectedBranch(branch string) bool {
	b := strings.TrimPrefix(branch, "refs/heads/")
	return b == "main" || b == "master"
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *Service) buildPreflight(ctx context.Context, st *store.Store, g *git.Git, cctx *cli.Context, ws *store.Workspace, kind string) (*PreflightResult, error) {
	p := &PreflightResult{
		Kind: kind, WorkspaceID: ws.WorkspaceID, ProjectID: ws.ProjectID,
		Path: ws.Path, Branch: ws.Branch, IsMain: ws.IsMain, Locked: ws.Locked,
		Reasons: []string{}, Environments: []EnvImpact{},
	}
	if wts, werr := g.ListWorktrees(ctx, ws.Path); werr == nil {
		for _, wt := range wts {
			if resolvedCleanPath(wt.Path) == resolvedCleanPath(ws.Path) {
				p.Locked = wt.Locked
				p.IsMain = wt.IsMain
				p.Branch = wt.Branch
				break
			}
		}
	}
	p.BranchProtected = isProtectedBranch(p.Branch)
	if kind == "remove" && p.IsMain {
		p.Reasons = append(p.Reasons, "main worktree cannot be removed")
	}
	if kind == "remove" && p.BranchProtected {
		p.Reasons = append(p.Reasons, "protected branch "+strings.TrimPrefix(p.Branch, "refs/heads/")+" cannot be removed")
	}
	if kind == "remove" && p.Locked {
		p.Reasons = append(p.Reasons, "worktree is locked")
	}
	// Check actual filesystem existence before git status.
	if isMissingDir(ws.Path) {
		return nil, cli.NewError(cli.CodeNotFound, "worktree path missing on disk: "+ws.Path, cli.ExitInvalid)
	}
	gs, err := g.StatusSnapshot(ctx, ws.Path)
	if err != nil {
		return nil, cli.NewError(cli.CodeConflict, "cannot read git status safely: "+err.Error(), cli.ExitConflict)
	}
	p.Status = gs
	if kind == "remove" {
		if gs.TrackedCount > 0 {
			p.Reasons = append(p.Reasons, fmt.Sprintf("has %d tracked modifications", gs.TrackedCount))
		}
		if gs.UntrackedCount > 0 {
			p.Reasons = append(p.Reasons, fmt.Sprintf("has %d untracked files", gs.UntrackedCount))
		}
		if gs.IgnoredCount > 0 {
			p.Reasons = append(p.Reasons, fmt.Sprintf("has %d ignored files/directories", gs.IgnoredCount))
		}
	}

	// Check all DB bindings across sockets for cross-server safety.
	bindings, err := st.ListBindings(ctx, ws.WorkspaceID)
	if err != nil {
		return nil, err
	}
	sessCache := map[string][]tmux.SessionInfo{}
	sessCacheOK := map[string]bool{}
	for _, b := range bindings {
		if b.Status != "active" {
			continue
		}
		imp := EnvImpact{Socket: b.Socket, WorkspaceID: ws.WorkspaceID, SessionID: b.SessionID, SessionName: b.SessionName}
		tc := tmux.NewClient(b.Socket, cctx.Env)
		sessions, cached := sessCache[b.Socket]
		if !cached {
			if sList, err := tmux.ListManagedSessions(ctx, tc); err == nil {
				sessions = sList
				sessCache[b.Socket] = sList
				sessCacheOK[b.Socket] = true
			} else {
				sessCacheOK[b.Socket] = false
			}
		}
		if !sessCacheOK[b.Socket] {
			imp.State = "unreachable"
			imp.Note = "cannot verify tmux server on this socket"
			p.Environments = append(p.Environments, imp)
			continue
		}
		live, conflict, reason := VerifyBinding(ctx, tc, &b, ws, sessions)
		switch {
		case conflict:
			imp.State = "conflict"
			imp.Note = reason
			p.Environments = append(p.Environments, imp)
		case !live:
			// Binding exists in DB but session not running on socket (server restarted / session killed externally).
			imp.State = "stale"
			imp.Note = reason
			p.Environments = append(p.Environments, imp)
		default:
			imp.State = "running"
			imp.Clients = attachedClientsForSession(ctx, tc, b.SessionID)
			panes, _ := tmux.ListPanes(ctx, tc, b.SessionID)
			imp.PaneCount = len(panes)
			p.Environments = append(p.Environments, imp)
			if b.Socket == cctx.Socket {
				p.TargetEnvironment = &imp
			}
		}
	}

	// Window-mode environments live inside shared sessions without DB session bindings;
	// surface tagged windows as running environments so stop/remove see them safely.
	// Include all sockets where managed windows were previously opened or observed so a
	// window on another socket is never missed by remove/stop preflight.
	winSockSet := map[string]bool{cctx.Socket: true}
	for _, b := range bindings {
		winSockSet[b.Socket] = true
	}
	for _, sock := range loadManagedWindowSockets(ctx, st) {
		if sock != "" {
			winSockSet[sock] = true
		}
	}
	socks := make([]string, 0, len(winSockSet))
	for sock := range winSockSet {
		socks = append(socks, sock)
	}
	sort.Strings(socks)
	for _, sock := range socks {
		wtc := tmux.NewClient(sock, cctx.Env)
		wins, werr := tmux.ListManagedWindows(ctx, wtc)
		if werr != nil {
			continue
		}
		for _, w := range wins {
			if w.WorkspaceID != "" {
				_ = recordManagedWindowSocket(ctx, st, sock)
				break
			}
		}
		for _, w := range wins {
			if w.WorkspaceID != ws.WorkspaceID {
				continue
			}
			imp := EnvImpact{
				Socket: sock, WorkspaceID: ws.WorkspaceID, SessionID: w.SessionID,
				WindowID: w.ID, WindowName: w.Name, Generation: w.Generation,
				Scope: "window", State: "running",
				Clients: attachedClientsForWindow(ctx, wtc, w.ID), PaneCount: w.PaneCount,
			}
			p.Environments = append(p.Environments, imp)
			if sock == cctx.Socket && p.TargetEnvironment == nil {
				targetCopy := imp
				p.TargetEnvironment = &targetCopy
			}
		}
	}

	if kind == "stop" {
		if p.TargetEnvironment == nil {
			p.Blocked = true
			p.Reasons = append(p.Reasons, "workspace is not running on target socket")
		}
	} else {
		// remove blocks on running environments, unreachable/uncertain environments, conflict.
		// Stale bindings where session is verified absent can be cleaned on explicit unbind or ignored safely.
		runningCount := 0
		uncertainCount := 0
		for _, e := range p.Environments {
			if e.State == "running" {
				runningCount++
			} else if e.State == "unreachable" || e.State == "conflict" {
				uncertainCount++
			}
		}
		if runningCount > 0 {
			p.Blocked = true
			p.Reasons = append(p.Reasons, fmt.Sprintf("%d environment(s) still running on sockets; stop them before remove", runningCount))
		}
		if uncertainCount > 0 {
			p.Blocked = true
			p.Reasons = append(p.Reasons, fmt.Sprintf("%d environment binding(s) cannot be verified on their sockets; unbind manually after review", uncertainCount))
		}
	}
	p.Blocked = len(p.Reasons) > 0
	if kind == "remove" && p.Blocked {
		closable := 0
		otherEnvBlocker := false
		for _, e := range p.Environments {
			if e.State == "running" {
				if e.Scope == "window" && e.Socket == cctx.Socket {
					closable++
				} else {
					otherEnvBlocker = true
				}
			} else if e.State == "unreachable" || e.State == "conflict" {
				otherEnvBlocker = true
			}
		}
		p.ClosableWindowCount = closable
		gsClean := gs.TrackedCount == 0 && gs.UntrackedCount == 0 && gs.IgnoredCount == 0
		p.CanCloseWindows = closable > 0 && !otherEnvBlocker && !p.IsMain && !p.BranchProtected && !p.Locked && gsClean
	}
	return p, nil
}

func attachedClientsForWindow(ctx context.Context, tc *tmux.Client, windowID string) []string {
	out, err := tc.RunChecked(ctx, "list-clients", "-F", "#{window_id}\t#{client_name}")
	if err != nil {
		return []string{}
	}
	res := []string{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) == 2 && parts[0] == windowID {
			res = append(res, parts[1])
		}
	}
	return res
}

func attachedClientsForSession(ctx context.Context, tc *tmux.Client, sessionID string) []string {
	out, err := tc.RunChecked(ctx, "list-clients", "-F", "#{session_id}\t#{client_name}")
	if err != nil {
		return []string{}
	}
	res := []string{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) == 2 && parts[0] == sessionID {
			res = append(res, parts[1])
		}
	}
	return res
}

func saveConfirmToken(ctx context.Context, st *store.Store, p *PreflightResult) error {
	token := uuid.NewString()
	dig := computePreflightDigest(p)
	rec := confirmRecord{
		Token: token, Kind: p.Kind, WorkspaceID: p.WorkspaceID, Digest: dig,
		CreatedAt: time.Now().UnixMilli(), ExpiresAt: time.Now().Add(60 * time.Second).UnixMilli(),
	}
	raw, _ := json.Marshal(rec)
	if err := st.SetPreference(ctx, "confirm:"+token, string(raw)); err != nil {
		return err
	}
	p.ConfirmToken = token
	p.TokenExpiresAt = rec.ExpiresAt
	return nil
}

func verifyConfirmToken(ctx context.Context, st *store.Store, token, kind, wsID, wantDigest string) (string, error) {
	if token == "" {
		return "missing --confirm token", nil
	}
	raw, ok, err := st.GetPreference(ctx, "confirm:"+token)
	if err != nil || !ok {
		return "confirm token unknown (already used or expired); run preflight again", nil
	}
	var rec confirmRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return "corrupt confirm token record", nil
	}
	// Single-use: delete immediately after reading so token cannot be replayed.
	_ = st.DeletePreference(ctx, "confirm:"+token)
	if rec.Kind != kind || rec.WorkspaceID != wsID {
		return "confirm token does not match operation kind or workspace", nil
	}
	if time.Now().UnixMilli() > rec.ExpiresAt {
		return "confirm token expired; run preflight again", nil
	}
	if rec.Digest != wantDigest {
		return "state changed since confirmation was issued; review fresh preflight and confirm again", nil
	}
	return "", nil
}

func registerLifecycleHandlers(m map[string]HandlerFunc) {
	m["stop"] = handleStop
	m["remove"] = handleRemove
	m["unbind"] = handleUnbind
}

func resolveConfirmArg(args []string) (confirm string, rest []string) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--confirm" && i+1 < len(args) {
			confirm = args[i+1]
			i++
		} else {
			rest = append(rest, args[i])
		}
	}
	return
}

func handleStop(ctx context.Context, inv *Invocation) (any, []string, error) {
	confirm, rest := resolveConfirmArg(inv.Args)
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)
	ref := ""
	if len(rest) > 0 {
		ref = rest[0]
	}
	ws, err := inv.Service.ResolveWorkspace(ctx, st, g, inv.Ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	p, err := inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "stop")
	if err != nil {
		return nil, nil, err
	}
	if err := saveConfirmToken(ctx, st, p); err != nil {
		return nil, nil, err
	}
	if confirm == "" {
		msg := "stop requires confirmation token"
		if p.Blocked {
			msg = "stop preflight blocked: " + strings.Join(p.Reasons, "; ")
		}
		return p, nil, &cli.AppError{
			Code: cli.CodeConfirmationRequire, Exit: cli.ExitConflict,
			Message: msg, Phase: "stop_preflight", Result: p,
			Actions: []cli.Action{{Label: "Confirm stop", Action: "stop", Args: []string{"stop", ws.WorkspaceID, "--confirm", p.ConfirmToken}}},
		}
	}

	// Verify token with fresh preflight (digest comparison).
	pFresh, err := inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "stop")
	if err != nil {
		return nil, nil, err
	}
	if reason, _ := verifyConfirmToken(ctx, st, confirm, "stop", ws.WorkspaceID, computePreflightDigest(pFresh)); reason != "" {
		_ = saveConfirmToken(ctx, st, pFresh)
		return pFresh, nil, &cli.AppError{Code: cli.CodeConfirmationRequire, Exit: cli.ExitConflict, Phase: "stop_preflight", Message: reason, Result: pFresh}
	}
	if pFresh.Blocked || pFresh.TargetEnvironment == nil {
		return pFresh, nil, cli.NewError(cli.CodeConflict, "stop preflight blocked: "+strings.Join(pFresh.Reasons, "; "), cli.ExitConflict)
	}

	// Run trusted pre_stop hooks before killing session.
	tmplRes, _ := inv.Service.resolveTemplateForWorkspace(ctx, inv.Ctx, st, ws, "")
	if tmplRes != nil && tmplRes.Trusted && len(tmplRes.PreStopHooks) > 0 {
		if herr := template.RunHooks(ctx, tmplRes.PreStopHooks, ws.Path, inv.Ctx.Env, tmplRes.Env, map[string]string{
			"MUXGROVE_WORKTREE_PATH": ws.Path, "MUXGROVE_WORKSPACE_ID": ws.WorkspaceID,
		}); herr != nil {
			return pFresh, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "pre_stop_hook", Message: "pre_stop hook failed; session preserved: " + herr.Error(), Result: pFresh}
		}
	}

	// Re-verify target right before killing (hook may have changed tmux).
	tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
	if pFresh.TargetEnvironment.WindowID != "" {
		targetWinID := pFresh.TargetEnvironment.WindowID
		wins, werr := tmux.ListManagedWindows(ctx, tc)
		if werr != nil {
			return pFresh, nil, werr
		}
		var liveWin *tmux.ManagedWindowInfo
		for i := range wins {
			w := &wins[i]
			if w.ID == targetWinID && w.WorkspaceID == ws.WorkspaceID {
				if pFresh.TargetEnvironment.Generation == "" || w.Generation == pFresh.TargetEnvironment.Generation {
					liveWin = w
				}
			}
		}
		if liveWin == nil {
			return pFresh, nil, cli.NewError(cli.CodeConflict, "refusing to kill window: window verification failed", cli.ExitConflict)
		}
		clientsBefore := attachedClientsForWindow(ctx, tc, targetWinID)
		panesBefore, _ := tmux.ListPanesInWindow(ctx, tc, targetWinID)
		if _, err := tc.RunChecked(ctx, "kill-window", "-t", targetWinID); err != nil {
			return pFresh, nil, cli.NewError(cli.CodeInternal, "kill-window failed: "+err.Error(), cli.ExitInternal)
		}
		return map[string]any{
			"stopped": true, "workspace_id": ws.WorkspaceID, "window_id": targetWinID,
			"session_id": liveWin.SessionID, "scope": "window",
			"socket": inv.Ctx.Socket, "affected_clients": clientsBefore, "pane_count": len(panesBefore),
			"worktree_preserved": true, "conversations_preserved": true,
		}, nil, nil
	}
	binding, berr := st.GetBinding(ctx, ws.WorkspaceID, inv.Ctx.Socket)
	if berr != nil || binding.Status != "active" {
		return pFresh, nil, cli.NewError(cli.CodeConflict, "binding is no longer active on target socket; nothing stopped", cli.ExitConflict)
	}
	sessions, serr := tmux.ListManagedSessions(ctx, tc)
	if serr != nil {
		return pFresh, nil, serr
	}
	live, conflict, reason := VerifyBinding(ctx, tc, binding, ws, sessions)
	if conflict || !live {
		return pFresh, nil, cli.NewError(cli.CodeConflict, "refusing to kill session: binding verification failed ("+reason+")", cli.ExitConflict)
	}
	clientsBefore := attachedClientsForSession(ctx, tc, binding.SessionID)
	panesBefore, _ := tmux.ListPanes(ctx, tc, binding.SessionID)
	if _, err := tc.RunChecked(ctx, "kill-session", "-t", binding.SessionID); err != nil {
		return pFresh, nil, cli.NewError(cli.CodeInternal, "kill-session failed: "+err.Error(), cli.ExitInternal)
	}
	_ = st.SetBindingStatus(ctx, ws.WorkspaceID, inv.Ctx.Socket, "stopped")

	return map[string]any{
		"stopped": true, "workspace_id": ws.WorkspaceID, "session_id": binding.SessionID,
		"socket": inv.Ctx.Socket, "affected_clients": clientsBefore, "pane_count": len(panesBefore),
		"worktree_preserved": true, "conversations_preserved": true,
	}, nil, nil
}

func resolveRemoveArgs(args []string) (confirm string, closeWindows bool, rest []string) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--confirm" && i+1 < len(args) {
			confirm = args[i+1]
			i++
		} else if args[i] == "--close-windows" {
			closeWindows = true
		} else {
			rest = append(rest, args[i])
		}
	}
	return confirm, closeWindows, rest
}

func handleRemove(ctx context.Context, inv *Invocation) (any, []string, error) {
	confirm, closeWindows, rest := resolveRemoveArgs(inv.Args)
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)
	ref := ""
	if len(rest) > 0 {
		ref = rest[0]
	}
	ws, err := inv.Service.ResolveWorkspace(ctx, st, g, inv.Ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	p, err := inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "remove")
	if err != nil {
		return nil, nil, err
	}
	if err := saveConfirmToken(ctx, st, p); err != nil {
		return nil, nil, err
	}

	if confirm == "" {
		msg := "remove requires preflight review and --confirm token (active environments must be stopped first)"
		if closeWindows && p.Blocked && p.CanCloseWindows {
			msg = fmt.Sprintf("remove requires confirmation; confirmed run will close %d tmux window(s) on target socket", p.ClosableWindowCount)
		}
		confirmArgs := []string{"remove", ws.WorkspaceID, "--confirm", p.ConfirmToken}
		if closeWindows {
			confirmArgs = append(confirmArgs, "--close-windows")
		}
		return p, nil, &cli.AppError{
			Code: cli.CodeConfirmationRequire, Exit: cli.ExitConflict,
			Message: msg,
			Phase:   "remove_preflight", Result: p,
			Actions: []cli.Action{{Label: "Confirm remove (if unblocked)", Action: "remove", Args: confirmArgs}},
		}
	}

	pFresh, err := inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "remove")
	if err != nil {
		return nil, nil, err
	}
	if reason, _ := verifyConfirmToken(ctx, st, confirm, "remove", ws.WorkspaceID, computePreflightDigest(pFresh)); reason != "" {
		_ = saveConfirmToken(ctx, st, pFresh)
		return pFresh, nil, &cli.AppError{Code: cli.CodeConfirmationRequire, Exit: cli.ExitConflict, Phase: "remove_preflight", Message: reason, Result: pFresh}
	}
	if pFresh.Blocked && !(closeWindows && pFresh.CanCloseWindows) {
		_ = saveConfirmToken(ctx, st, pFresh)
		return pFresh, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "remove_preflight", Message: "remove blocked by preflight: " + strings.Join(pFresh.Reasons, "; "), Result: pFresh}
	}

	var closedWindowIDs []string
	if closeWindows {
		expectedGen := map[string]string{}
		for _, imp := range pFresh.Environments {
			if imp.Scope == "window" && imp.Socket == inv.Ctx.Socket && imp.WindowID != "" {
				expectedGen[imp.WindowID] = imp.Generation
			}
		}
		tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
		wins, werr := tmux.ListManagedWindows(ctx, tc)
		if werr != nil {
			return pFresh, nil, cli.NewError(cli.CodeInternal, "list managed windows failed: "+werr.Error(), cli.ExitInternal)
		}
		var targets []tmux.ManagedWindowInfo
		for _, w := range wins {
			if w.WorkspaceID != ws.WorkspaceID || w.ID == "" {
				continue
			}
			gen, tracked := expectedGen[w.ID]
			if !tracked {
				return pFresh, nil, cli.NewError(cli.CodeConflict, "tagged window appeared after preflight; run preflight again: "+w.ID, cli.ExitConflict)
			}
			if gen != "" && w.Generation != gen {
				return pFresh, nil, cli.NewError(cli.CodeConflict, "window changed since preflight; refusing to close "+w.ID, cli.ExitConflict)
			}
			targets = append(targets, w)
		}
		for _, w := range targets {
			if _, err := tc.RunChecked(ctx, "kill-window", "-t", w.ID); err != nil {
				return pFresh, nil, cli.NewError(cli.CodeInternal, "kill-window failed for "+w.ID+": "+err.Error(), cli.ExitInternal)
			}
			closedWindowIDs = append(closedWindowIDs, w.ID)
		}
		if len(closedWindowIDs) > 0 {
			pFresh, err = inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "remove")
			if err != nil {
				return nil, nil, err
			}
			if pFresh.Blocked {
				return pFresh, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "remove_preflight", Message: "remove blocked by preflight after closing windows: " + strings.Join(pFresh.Reasons, "; "), Result: pFresh}
			}
		}
	}

	// Verify worktree git identity before removal.
	gitDir, err := g.VerifyGitDir(ctx, ws.Path)
	if err != nil || (ws.GitDir != "" && gitDir != ws.GitDir) {
		return pFresh, nil, cli.NewError(cli.CodeConflict, "worktree git identity changed or unverifiable; refusing removal", cli.ExitConflict)
	}

	// Run trusted pre_remove hooks, then re-check state (hooks can create files).
	tmplRes, _ := inv.Service.resolveTemplateForWorkspace(ctx, inv.Ctx, st, ws, "")
	if tmplRes != nil && tmplRes.Trusted && len(tmplRes.PreRemoveHooks) > 0 {
		if herr := template.RunHooks(ctx, tmplRes.PreRemoveHooks, ws.Path, inv.Ctx.Env, tmplRes.Env, map[string]string{
			"MUXGROVE_WORKTREE_PATH": ws.Path, "MUXGROVE_WORKSPACE_ID": ws.WorkspaceID,
		}); herr != nil {
			return pFresh, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "pre_remove_hook", Message: "pre_remove hook failed; worktree preserved: " + herr.Error(), Result: pFresh}
		}
	}
	pAfterHook, err := inv.Service.buildPreflight(ctx, st, g, inv.Ctx, ws, "remove")
	if err != nil {
		return nil, nil, err
	}
	if pAfterHook.Blocked {
		_ = saveConfirmToken(ctx, st, pAfterHook)
		return pAfterHook, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "pre_remove_recheck", Message: "worktree state changed during pre_remove hook: " + strings.Join(pAfterHook.Reasons, "; "), Result: pAfterHook}
	}

	p2, _ := st.GetProject(ctx, ws.ProjectID)
	repoDir := ws.Path
	if p2 != nil {
		repoDir = p2.CommonDir
	}
	branch := ws.Branch
	wsID := ws.WorkspaceID
	pathRemoved := ws.Path
	if err := g.RemoveWorktree(ctx, repoDir, pathRemoved); err != nil {
		// Git refused -> keep workspace record and path untouched.
		return pAfterHook, nil, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "git_remove", Message: err.Error(), Result: pAfterHook}
	}
	if err := st.DeleteWorkspace(ctx, wsID); err != nil {
		// Path already removed by git; report partial rather than hiding.
		return map[string]any{"removed": true, "path": pathRemoved}, nil, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Phase: "db_cleanup", Message: "worktree removed in git but DB cleanup failed: " + err.Error()}
	}
	res := map[string]any{
		"removed": true, "workspace_id": wsID, "path": pathRemoved,
		"branch": branch, "branch_preserved": true,
	}
	if closeWindows {
		res["closed_window_count"] = len(closedWindowIDs)
		if len(closedWindowIDs) > 0 {
			res["closed_windows"] = closedWindowIDs
		}
	}
	return res, nil, nil
}

func handleUnbind(ctx context.Context, inv *Invocation) (any, []string, error) {
	sock := inv.Ctx.Socket
	var ref string
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--socket":
			if i+1 < len(inv.Args) {
				i++
				sock = inv.Args[i]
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
	ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	// Manual unbind never contacts or kills anything on the unbound socket; keeps conversations index.
	if err := st.SetBindingStatus(ctx, ws.WorkspaceID, sock, "unbound"); err != nil {
		return nil, nil, err
	}
	return map[string]any{
		"unbound": true, "workspace_id": ws.WorkspaceID, "socket": sock,
		"impact": "local binding record marked unbound; no commands sent to socket; conversations index preserved",
	}, nil, nil
}
