package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/template"
	"muxgrove/internal/tmux"
)

type Candidate struct {
	Role     string `json:"role"`
	PaneID   string `json:"pane_id"`
	Provider string `json:"provider"`
}

type TaskRequest struct {
	WorkspaceID  string
	Role         string
	Provider     string
	Task         string
	Mode         string // launch (default) or send
	OperationID  string
	ForceResend  bool
	TaskStdin    io.Reader // optional stdin source if Task empty and UseStdin
	UseStdin     bool
	BinOverrides map[string]string // provider binary override for tests/custom installs
}

type DeliveryResult struct {
	WorkspaceID      string      `json:"workspace_id"`
	Role             string      `json:"role"`
	PaneID           string      `json:"pane_id"`
	Provider         string      `json:"provider"`
	Mode             string      `json:"mode"`
	Delivered        bool        `json:"delivered"`
	Skipped          bool        `json:"skipped"`        // already delivered in this generation; not replayed
	DeliveryState    string      `json:"delivery_state"` // sent, unknown, not_sent
	OperationID      string      `json:"operation_id"`
	PendingVerify    bool        `json:"pending_verify"` // previous send outcome uncertain; needs manual check
	Candidates       []Candidate `json:"candidates,omitempty"`
	PromptVisibility string      `json:"prompt_visibility,omitempty"`
	Args             []string    `json:"args,omitempty"` // launch argv for inspection (may include task per visibility note)
}

type deliveryRecord struct {
	OperationID string `json:"operation_id"`
	Generation  string `json:"generation"`
	PaneID      string `json:"pane_id"`
	Provider    string `json:"provider"`
	State       string `json:"state"` // sending, sent, unknown
	UpdatedAt   int64  `json:"updated_at"`
}

func providerImpl(name string) (interface {
	Name() string
	Capabilities() Capabilities
	LaunchCommand(string, string) []string
}, error) {
	switch name {
	case "claude":
		return ClaudeProvider{}, nil
	case "codex":
		return CodexProvider{}, nil
	case "omp":
		return OMPProvider{}, nil
	}
	return nil, fmt.Errorf("unsupported provider %q (supported: claude, codex, omp)", name)
}

func inferProvider(pane tmux.PaneInfo) string {
	if pane.Role != "" {
		if strings.Contains(pane.Role, "claude") {
			return "claude"
		}
		if strings.Contains(pane.Role, "codex") {
			return "codex"
		}
		if pane.Role == "omp" || strings.HasPrefix(pane.Role, "omp-") {
			return "omp"
		}
	}
	cmd := strings.TrimSpace(pane.Command)
	if strings.Contains(cmd, "claude") {
		return "claude"
	}
	if strings.Contains(cmd, "codex") {
		return "codex"
	}
	if cmd == "omp" || strings.HasSuffix(cmd, "/omp") {
		return "omp"
	}
	return ""
}

func deliveryKey(wsID, socket, role string) string {
	return "task-delivery:" + wsID + ":" + socket + ":" + role
}

func loadDelivery(ctx context.Context, st *store.Store, wsID, socket, role string) (*deliveryRecord, error) {
	raw, ok, err := st.GetPreference(ctx, deliveryKey(wsID, socket, role))
	if err != nil || !ok {
		return nil, err
	}
	var rec deliveryRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return nil, nil
	}
	return &rec, nil
}

func saveDelivery(ctx context.Context, st *store.Store, wsID, socket, role string, rec *deliveryRecord) error {
	rec.UpdatedAt = time.Now().UnixMilli()
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return st.SetPreference(ctx, deliveryKey(wsID, socket, role), string(raw))
}

// TaskTempFile writes a 0600 task file inside a 0700 dir and returns a cleanup func.
// Callers must defer cleanup() so the body is never left behind.
func TaskTempFile(stateDir, content string) (string, func(), error) {
	dir := filepath.Join(stateDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(dir, "task-*")
	if err != nil {
		return "", nil, err
	}
	path := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(path)
		return "", nil, err
	}
	if _, err := io.WriteString(f, content); err != nil {
		f.Close()
		os.Remove(path)
		return "", nil, err
	}
	f.Close()
	cleanup := func() { _ = os.Remove(path) }
	return path, cleanup, nil
}

// DeliverTask resolves a single target role and delivers a one-shot task to it.
// Task text is NEVER written to logs, preferences or database.
func DeliverTask(ctx context.Context, st *store.Store, cctx *cli.Context, req TaskRequest) (*DeliveryResult, error) {
	tc := tmux.NewClient(cctx.Socket, cctx.Env)
	binding, berr := st.GetBinding(ctx, req.WorkspaceID, cctx.Socket)
	hasBinding := berr == nil && binding != nil
	var panes []tmux.PaneInfo
	if hasBinding {
		sessions, serr := tmux.ListManagedSessions(ctx, tc)
		if serr != nil {
			return nil, serr
		}
		live, conflict, reason := false, false, ""
		for _, s := range sessions {
			if s.ID == binding.SessionID {
				if s.Generation != binding.Generation {
					conflict, reason = true, "binding generation mismatch"
				} else {
					live = true
				}
			}
		}
		if conflict {
			return nil, cli.NewError(cli.CodeConflict, reason, cli.ExitConflict)
		}
		if live {
			var perr error
			panes, perr = tmux.ListPanes(ctx, tc, binding.SessionID)
			if perr != nil {
				return nil, perr
			}
		}
	}
	if panes == nil {
		// Window-mode fallback: verify tagged window inside shared session.
		winEnv, werr := tmux.ResolveWindowEnvironment(ctx, tc, req.WorkspaceID)
		if werr != nil {
			return nil, werr
		}
		if winEnv == nil {
			if hasBinding {
				return nil, cli.NewError(cli.CodeNotFound, "workspace session is not running on this socket", cli.ExitInvalid)
			}
			return nil, cli.NewError(cli.CodeNotFound, "workspace has no binding on this socket; open it first", cli.ExitInvalid)
		}
		binding = &store.Binding{
			WorkspaceID: req.WorkspaceID, Socket: cctx.Socket, Generation: winEnv.Generation,
			SessionID: winEnv.SessionID, Status: "active", Panes: winEnv.Panes,
		}
		panes = winEnv.PaneList
	}
	roleProviderMap := roleProvidersForWorkspace(ctx, cctx, st, req.WorkspaceID)
	var candidates []Candidate
	for _, p := range panes {
		prov := paneProviderOption(ctx, tc, p.ID)
		if prov == "" {
			prov = roleProviderMap[p.Role]
		}
		if prov == "" {
			prov = inferProvider(p)
		}
		if prov != "claude" && prov != "codex" && prov != "omp" {
			continue
		}
		if req.Provider != "" && prov != req.Provider {
			continue
		}
		candidates = append(candidates, Candidate{Role: p.Role, PaneID: p.ID, Provider: prov})
	}

	res := &DeliveryResult{WorkspaceID: req.WorkspaceID, Candidates: candidates}
	role := req.Role
	if role == "" {
		if len(candidates) == 1 {
			role = candidates[0].Role
		} else if len(candidates) == 0 {
			return res, cli.NewError(cli.CodeNotFound, "no agent pane matching provider selection in this workspace", cli.ExitInvalid)
		} else {
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict,
				Message: "multiple agent panes available; choose target role with --task-role before sending task",
				Phase:   "agent_target", Result: res,
				Actions: roleChoiceActions(candidates),
			}
		}
	}
	var chosen *Candidate
	for i := range candidates {
		if candidates[i].Role == role {
			chosen = &candidates[i]
			break
		}
	}
	if chosen == nil {
		return res, &cli.AppError{
			Code: cli.CodeInvalidInput, Exit: cli.ExitInvalid,
			Message: fmt.Sprintf("no agent pane with role %q for selected provider", role),
			Phase:   "agent_target", Result: res,
			Actions: roleChoiceActions(candidates),
		}
	}
	res.Role = chosen.Role
	res.PaneID = chosen.PaneID
	res.Provider = chosen.Provider

	task := req.Task
	if task == "" && req.UseStdin && req.TaskStdin != nil {
		b, err := io.ReadAll(io.LimitReader(req.TaskStdin, 1<<20))
		if err != nil {
			return res, cli.NewError(cli.CodeInvalidInput, "failed reading task from stdin: "+err.Error(), cli.ExitInvalid)
		}
		task = string(b)
	}
	if strings.TrimSpace(task) == "" {
		return res, cli.NewError(cli.CodeInvalidInput, "task is empty; provide --task or --task-stdin", cli.ExitInvalid)
	}

	pImpl, err := providerImpl(chosen.Provider)
	if err != nil {
		return res, cli.NewError(cli.CodeInvalidInput, err.Error(), cli.ExitInvalid)
	}
	caps := pImpl.Capabilities()
	res.PromptVisibility = caps.PromptVisibilityNote
	binOverride := ""
	if req.BinOverrides != nil {
		binOverride = req.BinOverrides[chosen.Provider]
	}

	mode := req.Mode
	if mode == "" {
		mode = "launch"
	}
	res.Mode = mode

	prevRec, _ := loadDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role)
	opID := req.OperationID
	if opID == "" {
		opID = uuid.NewString()
	}
	res.OperationID = opID

	// Idempotency: initial launch task never auto-replayed within same session generation.
	if mode == "launch" && !req.ForceResend && prevRec != nil && prevRec.Generation == binding.Generation {
		if prevRec.State == "sent" && (req.OperationID == "" || prevRec.OperationID == req.OperationID || prevRec.PaneID == chosen.PaneID) {
			res.Skipped = true
			res.DeliveryState = "sent"
			return res, nil
		}
		if prevRec.State == "sending" || prevRec.State == "unknown" {
			// Outcome of prior send is uncertain (e.g. crash after delivery): mark unknown and forbid auto replay.
			res.PendingVerify = true
			res.DeliveryState = "unknown"
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "task_verify",
				Message: "previous task delivery outcome is unknown (possible interruption); verify pane state manually before using --force-resend",
				Result:  res,
				Actions: []cli.Action{{Label: "Resend after verifying manually", Action: "agent_launch", Args: []string{"agent", "launch", "--workspace", req.WorkspaceID, "--task-role", role, "--force-resend"}}},
			}
		}
	}

	// Persist pre-send marker BEFORE external side effect (crash-safe, no task body stored).
	pre := &deliveryRecord{OperationID: opID, Generation: binding.Generation, PaneID: chosen.PaneID, Provider: chosen.Provider, State: "sending"}
	if err := saveDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role, pre); err != nil {
		return res, err
	}

	if mode == "send" {
		// Literal send-keys (-l prevents key name expansion); Enter separately.
		if _, err := tc.RunChecked(ctx, "send-keys", "-t", chosen.PaneID, "-l", "--", task); err != nil {
			_ = saveDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role, &deliveryRecord{OperationID: opID, Generation: binding.Generation, PaneID: chosen.PaneID, Provider: chosen.Provider, State: "unknown"})
			return res, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Message: "send-keys text failed; delivery unknown: " + err.Error(), Phase: "task_send", Result: res}
		}
		if _, err := tc.RunChecked(ctx, "send-keys", "-t", chosen.PaneID, "Enter"); err != nil {
			_ = saveDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role, &deliveryRecord{OperationID: opID, Generation: binding.Generation, PaneID: chosen.PaneID, Provider: chosen.Provider, State: "unknown"})
			return res, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Message: "send-keys Enter failed; delivery unknown: " + err.Error(), Phase: "task_send", Result: res}
		}
	} else {
		if binOverride == "" {
			binOverride = lookPathEnv(caps.Binary, cctx.EnvValue("PATH"))
		}
		args := pImpl.LaunchCommand(task, binOverride)
		res.Args = args
		tmuxArgs := []string{"respawn-pane", "-k", "-t", chosen.PaneID, "-c", wsPathForWorkspace(ctx, st, req.WorkspaceID), "--"}
		tmuxArgs = append(tmuxArgs, tmux.ShellFallbackCommand(args, chosen.Role)...)
		if _, err := tc.RunChecked(ctx, tmuxArgs...); err != nil {
			_ = saveDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role, &deliveryRecord{OperationID: opID, Generation: binding.Generation, PaneID: chosen.PaneID, Provider: chosen.Provider, State: "unknown"})
			return res, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Message: "agent launch failed: " + err.Error(), Phase: "agent_launch", Result: res}
		}
		_ = tc.SetPaneRole(ctx, chosen.PaneID, chosen.Role)
		_, _ = tc.RunChecked(ctx, "set-option", "-p", "-t", chosen.PaneID, "@muxgrove_shell_fallback", "0")
		_, _ = tc.RunChecked(ctx, "set-option", "-p", "-t", chosen.PaneID, "@muxgrove_provider", chosen.Provider)
	}

	sentRec := &deliveryRecord{OperationID: opID, Generation: binding.Generation, PaneID: chosen.PaneID, Provider: chosen.Provider, State: "sent"}
	if err := saveDelivery(ctx, st, req.WorkspaceID, cctx.Socket, role, sentRec); err != nil {
		// DB write failed AFTER external delivery: outcome uncertain on restart; report pending verify.
		res.Delivered = true
		res.DeliveryState = "unknown"
		res.PendingVerify = true
		return res, &cli.AppError{Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true, Message: "task sent but delivery record could not be persisted; please verify pane", Phase: "delivery_record", Result: res}
	}
	res.Delivered = true
	res.DeliveryState = "sent"
	return res, nil
}

func roleChoiceActions(cands []Candidate) []cli.Action {
	actions := make([]cli.Action, 0, len(cands))
	for _, c := range cands {
		actions = append(actions, cli.Action{Label: "Send to role " + c.Role + " (" + c.Provider + ")", Action: "choose_role", Args: []string{"--task-role", c.Role}})
	}
	return actions
}

func paneProviderOption(ctx context.Context, tc *tmux.Client, paneID string) string {
	out, err := tc.RunChecked(ctx, "display-message", "-p", "-t", paneID, "#{@muxgrove_provider}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func wsPathForWorkspace(ctx context.Context, st *store.Store, wsID string) string {
	ws, err := st.GetWorkspace(ctx, wsID)
	if err != nil {
		return ""
	}
	return ws.Path
}

func roleProvidersForWorkspace(ctx context.Context, cctx *cli.Context, st *store.Store, wsID string) map[string]string {
	out := map[string]string{}
	ws, err := st.GetWorkspace(ctx, wsID)
	if err != nil {
		return out
	}
	p, err := st.GetProject(ctx, ws.ProjectID)
	if err != nil {
		return out
	}
	_ = cctx
	// Use lightweight template resolve without requiring trust for reading role->provider mapping.
	tmpl, err := template.Resolve("", template.ResolveOptions{
		WorktreePath: ws.Path, ProjectRoot: p.RootDir, ProjectDefault: p.DefaultTemplate,
		TrustedDigest: p.TrustedDigest,
	})
	if err == nil {
		for _, rp := range tmpl.Panes {
			if rp.Provider != "" {
				out[rp.Role] = rp.Provider
			}
		}
	}
	return out
}

func lookPathEnv(name, pathEnv string) string {
	if name == "" || strings.Contains(name, "/") {
		return name
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cand
		}
	}
	if full, err := exec.LookPath(name); err == nil {
		return full
	}
	return name
}
