package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/tmux"
)

type ResumeRoleOption struct {
	Role           string   `json:"role"`
	Provider       string   `json:"provider"`
	PaneID         string   `json:"pane_id,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	Status         string   `json:"status"`
	ProcessAlive   bool     `json:"process_alive"`
	CanExactResume bool     `json:"can_exact_resume"`
	Options        []string `json:"options"` // subset of reuse_process, exact_resume, new
	Reason         string   `json:"reason,omitempty"`
}

type ResumeRequest struct {
	WorkspaceID string
	Role        string
	Mode        string // "exact" or "new" ("" prompts/returns options when choice ambiguous)
	Force       bool   // restart even if process alive
	StaleAfter  int64  // seconds; optional for status computation
	BinOverride string // provider binary override
	Generation  string // expected current generation for offline resume? session checked live.
}

type ResumeResult struct {
	WorkspaceID    string             `json:"workspace_id"`
	Role           string             `json:"role"`
	Provider       string             `json:"provider"`
	Action         string             `json:"action"` // reuse_process, exact_resume, new, choose
	Resumed        bool               `json:"resumed"`
	ReusedProcess  bool               `json:"reused_process"`
	PaneID         string             `json:"pane_id,omitempty"`
	SessionID      string             `json:"session_id,omitempty"`
	ConversationID string             `json:"conversation_id,omitempty"`
	Args           []string           `json:"args,omitempty"`
	Options        []ResumeRoleOption `json:"options,omitempty"`
	Reason         string             `json:"reason,omitempty"`
	Actions        []cli.Action       `json:"actions,omitempty"`
}

func buildResumeCommand(provider, mode, convID, binOverride string) ([]string, error) {
	switch provider {
	case "claude":
		p := ClaudeProvider{}
		if mode == "new" {
			return p.NewCommand(binOverride), nil
		}
		return p.ResumeCommand(convID, binOverride)
	case "codex":
		p := CodexProvider{}
		if mode == "new" {
			return p.NewCommand(binOverride), nil
		}
		return p.ResumeCommand(convID, binOverride)
	case "omp":
		p := OMPProvider{}
		if mode == "new" {
			return p.NewCommand(binOverride), nil
		}
		return p.ResumeCommand(convID, binOverride)
	}
	return nil, fmt.Errorf("unsupported provider %q", provider)
}

func binaryNameForProvider(prov string) string {
	if prov == "codex" || prov == "omp" {
		return prov
	}
	return "claude"
}

// ListResumeOptions computes per-role resume options using ONLY conversations recorded
// for (workspace, socket, provider, role). Process liveness is checked from tmux.
func ListResumeOptions(ctx context.Context, st *store.Store, tc *tmux.Client, wsID, socket string, roles []string, providerHint map[string]string) ([]ResumeRoleOption, error) {
	binding, err := st.GetBinding(ctx, wsID, socket)
	if err != nil {
		return nil, cli.NewError(cli.CodeNotFound, "workspace has no binding on socket "+socket, cli.ExitInvalid)
	}
	sessions, err := tmux.ListManagedSessions(ctx, tc)
	if err != nil {
		return nil, err
	}
	liveSession := false
	for _, s := range sessions {
		if s.ID == binding.SessionID && s.Generation == binding.Generation && s.WorkspaceID == wsID {
			liveSession = true
		}
	}
	var tmuxPanes []tmux.PaneInfo
	if liveSession {
		tmuxPanes, _ = tmux.ListPanes(ctx, tc, binding.SessionID)
	}

	// Candidate roles: provided explicit roles plus any recorded conversations on this socket (not other sockets!).
	roleSet := map[string]bool{}
	var orderedRoles []string
	for _, r := range roles {
		if r != "" && !roleSet[r] {
			roleSet[r] = true
			orderedRoles = append(orderedRoles, r)
		}
	}
	convs, err := st.ListConversations(ctx, wsID, socket)
	if err != nil {
		return nil, err
	}
	convByKey := map[string]*store.Conversation{}
	for i := range convs {
		c := &convs[i]
		convByKey[c.Provider+"\x00"+c.Role] = c
		if !roleSet[c.Role] {
			roleSet[c.Role] = true
			orderedRoles = append(orderedRoles, c.Role)
		}
	}
	// Also discover role panes currently in tmux with provider set.
	for _, p := range tmuxPanes {
		if p.Role == "" || roleSet[p.Role] {
			continue
		}
		prov := providerHint[p.Role]
		if prov == "claude" || prov == "codex" || prov == "omp" || strings.Contains(p.Role, "claude") || strings.Contains(p.Role, "codex") || p.Role == "omp" {
			roleSet[p.Role] = true
			orderedRoles = append(orderedRoles, p.Role)
		}
	}

	out := []ResumeRoleOption{}
	for _, role := range orderedRoles {
		// Find pane for role from live tmux panes.
		paneID := ""
		var selPane *tmux.PaneInfo
		for i := range tmuxPanes {
			if tmuxPanes[i].Role == role {
				paneID = tmuxPanes[i].ID
				pc := tmuxPanes[i]
				selPane = &pc
				break
			}
		}
		if paneID == "" && binding.Panes != nil {
			paneID = binding.Panes[role]
		}
		prov := providerHint[role]
		var conv *store.Conversation
		for key, c := range convByKey {
			if c.Role != role {
				continue
			}
			if prov != "" && key != prov+"\x00"+role {
				continue
			}
			conv = c
			if prov == "" {
				prov = c.Provider
			}
			break
		}
		if prov == "" {
			prov = "claude"
		}
		alive := selPane != nil && !selPane.Dead && !selPane.FallbackShell
		opt := ResumeRoleOption{Role: role, Provider: prov, PaneID: paneID, Status: "unknown", ProcessAlive: alive, Options: []string{}}
		if conv != nil {
			opt.Status = conv.Status
			opt.ConversationID = conv.ConversationID
		}
		if !liveSession || !alive {
			opt.ProcessAlive = false
		}
		switch {
		case opt.ProcessAlive:
			opt.Options = []string{"reuse_process"}
			opt.CanExactResume = opt.ConversationID != ""
			opt.Reason = "agent process is already running; reuse it without restarting"
		case opt.ConversationID != "":
			opt.CanExactResume = true
			opt.Options = []string{"exact_resume", "new"}
			opt.Reason = "exact recorded conversation available"
		default:
			opt.CanExactResume = false
			opt.Options = []string{"new"}
			opt.Reason = "no conversation ID recorded for this role on this socket; choose a new conversation"
		}
		out = append(out, opt)
	}
	return out, nil
}

// ResumeConversation performs exact resume or new conversation per explicit choice.
// Never falls back to --continue and never sends any previous task text.
func ResumeConversation(ctx context.Context, st *store.Store, cctx *cli.Context, req ResumeRequest) (*ResumeResult, error) {
	tc := tmux.NewClient(cctx.Socket, cctx.Env)
	binding, err := st.GetBinding(ctx, req.WorkspaceID, cctx.Socket)
	if err != nil {
		return nil, cli.NewError(cli.CodeNotFound, "workspace has no binding on this socket", cli.ExitInvalid)
	}
	providerHint := map[string]string{}
	opts, err := ListResumeOptions(ctx, st, tc, req.WorkspaceID, cctx.Socket, []string{req.Role}, providerHint)
	if err != nil {
		return nil, err
	}
	// If Role was empty, collect all role options and require selection if >1.
	if req.Role == "" {
		allOpts, err := ListResumeOptions(ctx, st, tc, req.WorkspaceID, cctx.Socket, nil, providerHint)
		if err != nil {
			return nil, err
		}
		res := &ResumeResult{WorkspaceID: req.WorkspaceID, Action: "choose", Options: allOpts}
		if len(allOpts) == 1 {
			req.Role = allOpts[0].Role
		} else {
			res.Reason = "select a role to resume or start"
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "resume_role", Result: res,
				Message: "multiple agent roles; specify --role for resume",
			}
		}
	}
	var opt *ResumeRoleOption
	for i := range opts {
		if opts[i].Role == req.Role {
			opt = &opts[i]
		}
	}
	res := &ResumeResult{WorkspaceID: req.WorkspaceID, Role: req.Role, SessionID: binding.SessionID}
	if opt == nil {
		return nil, cli.NewError(cli.CodeNotFound, "agent role "+req.Role+" not found", cli.ExitInvalid)
	}
	res.Provider = opt.Provider
	res.PaneID = opt.PaneID
	res.ConversationID = opt.ConversationID

	if opt.ProcessAlive && !req.Force {
		res.Action = "reuse_process"
		res.ReusedProcess = true
		res.Reason = "process already running; not restarted"
		return res, nil
	}

	mode := req.Mode
	if mode == "" {
		if opt.CanExactResume {
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "resume_mode", Message: "choose --mode exact or --mode new for resuming", Result: map[string]any{"option": opt},
			}
		}
		mode = "new"
	}
	if mode != "exact" && mode != "new" {
		return nil, cli.NewError(cli.CodeInvalidInput, "resume mode must be exact or new", cli.ExitInvalid)
	}
	if mode == "exact" && !opt.CanExactResume {
		res.Action = "choose"
		res.Options = []ResumeRoleOption{*opt}
		res.Reason = "exact conversation ID missing; choose new conversation explicitly"
		res.Actions = []cli.Action{{Label: "Start new conversation", Action: "agent_resume", Args: []string{"agent", "resume", "--workspace", req.WorkspaceID, "--role", req.Role, "--mode", "new"}}}
		return res, &cli.AppError{
			Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "resume_exact", Result: res, Message: res.Reason,
		}
	}

	args, err := buildResumeCommand(opt.Provider, mode, opt.ConversationID, req.BinOverride)
	if err != nil {
		return nil, cli.NewError(cli.CodeInvalidInput, err.Error(), cli.ExitInvalid)
	}
	if req.BinOverride == "" {
		// Leave binary name as resolved by PATH or explicit override from caller.
	}
	if opt.PaneID == "" || !tc.TargetExists(ctx, "pane", opt.PaneID) {
		return res, cli.NewError(cli.CodeNotFound, "target agent pane is not running on this socket; open workspace first", cli.ExitInvalid)
	}
	ws, err := st.GetWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	targs := []string{"respawn-pane", "-k", "-t", opt.PaneID}
	if ws.Path != "" {
		targs = append(targs, "-c", ws.Path)
	}
	targs = append(targs, "--")
	targs = append(targs, tmux.ShellFallbackCommand(args, req.Role)...)
	if _, err := tc.RunChecked(ctx, targs...); err != nil {
		return res, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Phase: "resume_spawn", Message: "failed to start resume command: " + err.Error(), Result: res}
	}
	_ = tc.SetPaneRole(ctx, opt.PaneID, req.Role)
	_, _ = tc.RunChecked(ctx, "set-option", "-p", "-t", opt.PaneID, "@muxgrove_shell_fallback", "0")

	// Detect immediate resume rejection (e.g. deleted conversation -> provider exits non-zero).
	// Poll pane_dead or fallback-shell marker; break early once startup survives 350ms.
	if mode == "exact" {
		start := time.Now()
		for time.Now().Sub(start) < 1500*time.Millisecond {
			panes, _ := tmux.ListPanes(ctx, tc, binding.SessionID)
			dead := false
			for _, p := range panes {
				if p.ID == opt.PaneID {
					dead = p.Dead || p.FallbackShell
				}
			}
			if dead {
				res.Action = "choose"
				res.Resumed = false
				res.Options = []ResumeRoleOption{*opt}
				res.Reason = "provider rejected resume (conversation missing or expired); start a new conversation explicitly"
				res.Actions = []cli.Action{{Label: "Start new conversation", Action: "agent_resume", Args: []string{"agent", "resume", "--workspace", req.WorkspaceID, "--role", req.Role, "--mode", "new"}}}
				return res, &cli.AppError{Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "resume_rejected", Message: res.Reason, Result: res}
			}
			if time.Since(start) >= 350*time.Millisecond {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	res.Action = map[string]string{"exact": "exact_resume", "new": "new"}[mode]
	res.Resumed = true
	res.Args = args
	return res, nil
}
