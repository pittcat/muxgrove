package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
)

type CreateResult struct {
	OperationID     string                `json:"operation_id"`
	Phase           string                `json:"phase"`
	CompletedPhases []string              `json:"completed_phases"`
	WorkspaceID     string                `json:"workspace_id,omitempty"`
	Path            string                `json:"path,omitempty"`
	Branch          string                `json:"branch"`
	CreatedBranch   bool                  `json:"created_branch"`
	WorktreeReused  bool                  `json:"worktree_reused"`
	ResidualPath    string                `json:"residual_path,omitempty"`
	Open            *OpenResult           `json:"open,omitempty"`
	TaskDelivery    *agent.DeliveryResult `json:"task_delivery,omitempty"`
}

type createOptions struct {
	Branch      string
	Mode        string // "new" or "checkout" (or "auto")
	StartPoint  string
	TargetPath  string
	ProjectRef  string
	Background  bool
	NoOpen      bool
	OperationID string
	Template    string
	Task        string
	TaskRole    string
}

func parseCreateArgs(cctx *cli.Context, args []string) (createOptions, error) {
	o := createOptions{Mode: "auto", StartPoint: "HEAD", Template: cctx.Template}
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", cli.NewError(cli.CodeInvalidInput, "missing value for "+a, cli.ExitInvalid)
			}
			i++
			return args[i], nil
		}
		switch a {
		case "--branch":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.Branch = v
		case "--new":
			o.Mode = "new"
		case "--checkout":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				v, _ := next()
				o.Branch = v
			}
			o.Mode = "checkout"
		case "--start", "--base":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.StartPoint = v
		case "--path":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.TargetPath = v
		case "--project":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.ProjectRef = v
		case "--background", "-b":
			o.Background = true
		case "--no-open":
			o.NoOpen = true
		case "--operation-id":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.OperationID = v
		case "--task":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.Task = v
		case "--task-role":
			v, err := next()
			if err != nil {
				return o, err
			}
			o.TaskRole = v
		default:
			if strings.HasPrefix(a, "--") {
				return o, cli.NewError(cli.CodeInvalidInput, "unknown flag for new: "+a, cli.ExitInvalid)
			}
			if o.Branch == "" {
				o.Branch = a
			} else {
				return o, cli.NewError(cli.CodeInvalidInput, "unexpected extra argument: "+a, cli.ExitInvalid)
			}
		}
	}
	if o.Branch == "" {
		return o, cli.NewError(cli.CodeInvalidInput, "branch name is required (--branch or positional)", cli.ExitInvalid)
	}
	return o, nil
}

func slugifyBranch(branch string) string {
	var b strings.Builder
	for _, r := range branch {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	if s == "" {
		s = "wt"
	}
	return s
}

func defaultWorktreePath(p *store.Project, branch string) string {
	mainRoot := p.RootDir
	parent := filepath.Dir(mainRoot)
	baseName := filepath.Base(mainRoot) + "-worktrees"
	sum := sha256.Sum256([]byte(p.ProjectID + "\x00" + branch))
	short := hex.EncodeToString(sum[:4])
	return filepath.Join(parent, baseName, slugifyBranch(branch)+"-"+short)
}

func isDirEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return len(entries) == 0
}

func registerCreateHandlers(m map[string]HandlerFunc) {
	m["new"] = handleCreate
}

func handleCreate(ctx context.Context, inv *Invocation) (any, []string, error) {
	opts, err := parseCreateArgs(inv.Ctx, inv.Args)
	if err != nil {
		return nil, nil, err
	}
	res, runErr := inv.Service.CreateAndOpen(ctx, inv.Ctx, opts)
	if runErr != nil {
		return res, nil, runErr
	}
	if res != nil && res.Open != nil {
		return res, res.Open.Warnings, nil
	}
	return res, nil, nil
}

func (s *Service) CreateAndOpen(ctx context.Context, cctx *cli.Context, opts createOptions) (*CreateResult, error) {
	st, err := s.OpenStore(cctx)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	g := s.Git(cctx)

	// Resolve project.
	var p *store.Project
	if opts.ProjectRef != "" {
		p, err = resolveProject(ctx, st, &Invocation{Service: s, Ctx: cctx}, opts.ProjectRef)
	} else {
		p, err = s.FindOrRegisterProjectForDir(ctx, st, g, cctx.WorkDir)
		if err != nil {
			// Try single registered project fallback.
			projs, lerr := st.ListProjects(ctx)
			if lerr == nil && len(projs) == 1 {
				p = &projs[0]
				err = nil
			}
		}
	}
	if err != nil || p == nil {
		return nil, cli.NewError(cli.CodeInvalidInput, "cannot determine project; pass --project or run inside a registered repository", cli.ExitInvalid)
	}
	projDir := p.RootDir
	if info, err := os.Stat(projDir); err != nil || !info.IsDir() {
		projDir = p.CommonDir
	}
	if err := g.CheckBranchName(ctx, projDir, opts.Branch); err != nil {
		return nil, cli.NewError(cli.CodeInvalidInput, err.Error(), cli.ExitInvalid)
	}

	// Lock per project + branch for deterministic ordering and single worktree creation.
	lockKey := "create-" + p.ProjectID + "-" + opts.Branch
	lock, err := acquireLock(cctx, lockKey)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	wts, err := g.ListWorktrees(ctx, projDir)
	if err != nil {
		return nil, cli.NewError(cli.CodeDependencyMissing, "git worktree list failed: "+err.Error(), cli.ExitDependency)
	}
	_, _ = s.SyncProjectWorktrees(ctx, st, g, p)

	// Operation record for resumable phases.
	opID := opts.OperationID
	if opID == "" {
		opID = uuid.NewString()
	}
	res := &CreateResult{
		OperationID: opID,
		Phase:       "preflight",
		Branch:      opts.Branch,
	}

	branchExists, err := g.BranchExists(ctx, projDir, opts.Branch)
	if err != nil {
		return res, err
	}
	if opts.Mode == "new" && branchExists {
		return res, &cli.AppError{
			Code: cli.CodeConflict, Exit: cli.ExitConflict, Phase: "preflight",
			Message: fmt.Sprintf("local branch %q already exists; use --checkout to check it out or open its worktree", opts.Branch),
			Result:  res,
		}
	}

	// Re-check inside lock: branch already checked out -> reuse and offer/open it.
	if existing := git.WorktreeForBranch(wts, opts.Branch); existing != nil {
		ws, err := st.FindWorkspaceByPath(ctx, existing.Path)
		if err != nil || ws == nil {
			_, _ = s.SyncProjectWorktrees(ctx, st, g, p)
			ws, err = st.FindWorkspaceByPath(ctx, existing.Path)
		}
		res.WorktreeReused = true
		res.CompletedPhases = []string{"reuse_existing_worktree"}
		res.Phase = "worktree_reused"
		if ws == nil {
			return res, cli.NewError(cli.CodeConflict, "branch is checked out at "+existing.Path+" but workspace registration failed", cli.ExitConflict)
		}
		res.WorkspaceID = ws.WorkspaceID
		res.Path = ws.Path
		saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "worktree_reused", "succeeded", "", "", map[string]any{"path": ws.Path, "reused": true})
		if opts.NoOpen {
			return res, nil
		}
		var taskReq *agent.TaskRequest
		if opts.Task != "" {
			taskReq = &agent.TaskRequest{Task: opts.Task, Role: opts.TaskRole, Provider: cctx.Provider}
		}
		openRes, oerr := s.OpenWorkspaceByID(ctx, cctx, st, g, ws, opts.Template, opts.Background, false, taskReq)
		res.Open = openRes
		if openRes != nil {
			res.TaskDelivery = openRes.TaskDelivery
		}
		if openRes != nil {
			res.Phase = openRes.Phase
		}
		if oerr != nil {
			return res, attachCreateActions(oerr, ws.WorkspaceID)
		}
		res.CompletedPhases = append(res.CompletedPhases, "session_ready")
		saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "done", "succeeded", "", "", map[string]any{"path": ws.Path, "reused": true})
		return res, nil
	}

	createBranch := false
	switch opts.Mode {
	case "new":
		if branchExists {
			return res, cli.NewError(cli.CodeConflict, fmt.Sprintf("local branch %q already exists; use --checkout to check it out or open its worktree", opts.Branch), cli.ExitConflict)
		}
		createBranch = true
	case "checkout":
		if !branchExists {
			return res, cli.NewError(cli.CodeConflict, fmt.Sprintf("local branch %q does not exist for checkout", opts.Branch), cli.ExitConflict)
		}
		createBranch = false
	default: // auto
		createBranch = !branchExists
	}
	res.CreatedBranch = createBranch

	startPoint := opts.StartPoint
	if startPoint == "" {
		startPoint = "HEAD"
	}
	if createBranch {
		// Verify start point before any filesystem side effect.
		if _, err := g.VerifyStartPoint(ctx, projDir, startPoint); err != nil {
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict, Message: err.Error(),
				Phase: "preflight", Result: res,
			}
		}
	}

	targetPath := opts.TargetPath
	if targetPath == "" {
		targetPath = defaultWorktreePath(p, opts.Branch)
	} else if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(cctx.WorkDir, targetPath)
	}
	targetPath = filepath.Clean(targetPath)
	res.Path = targetPath

	// Path collision check: never overwrite an existing non-worktree directory.
	if info, statErr := os.Stat(targetPath); statErr == nil && info.IsDir() {
		prevOp, _ := st.FindOperationByBranch(ctx, p.ProjectID, opts.Branch)
		resumeOwned := false
		if prevOp != nil && prevOp.Payload != nil {
			if prevPath, ok := prevOp.Payload["path"].(string); ok && prevPath == targetPath && prevOp.Status != "succeeded" {
				resumeOwned = true
			}
		}
		if resumeOwned && isDirEmpty(targetPath) {
			// Safe non-recursive removal of empty dir only.
			_ = os.Remove(targetPath)
		} else {
			return res, &cli.AppError{
				Code: cli.CodeConflict, Exit: cli.ExitConflict,
				Message: fmt.Sprintf("target directory %s already exists and is not a registered worktree for %s; refusing to overwrite", targetPath, opts.Branch),
				Phase:   "preflight", Result: res,
				Actions: []cli.Action{{Label: "Specify another path with --path", Action: "retry_with_path", Args: []string{"new", opts.Branch, "--path"}}},
			}
		}
	}

	saveOpPhase(ctx, st, opID, p.ProjectID, "", opts.Branch, "git_creating", "running", "", "", map[string]any{"path": targetPath, "create_branch": createBranch, "start_point": startPoint})
	res.Phase = "git_creating"

	err = g.CreateWorktree(ctx, projDir, targetPath, opts.Branch, createBranch, startPoint)
	if err != nil {
		residual := ""
		if _, serr := os.Stat(targetPath); serr == nil {
			residual = targetPath
		}
		res.ResidualPath = residual
		res.Phase = "git_create_failed"
		saveOpPhase(ctx, st, opID, p.ProjectID, "", opts.Branch, "git_create", "failed", cli.CodeConflict, err.Error(), map[string]any{"path": targetPath, "residual_path": residual})
		return res, &cli.AppError{
			Code: cli.CodeConflict, Exit: cli.ExitConflict,
			Message: "git worktree creation failed: " + err.Error(),
			Phase:   "git_create", Result: res,
			Details: map[string]any{"completed_phases": res.CompletedPhases, "residual_path": residual},
			Actions: []cli.Action{
				{Label: "Retry create", Action: "retry", Args: []string{"new", opts.Branch, "--operation-id", opID}},
			},
		}
	}

	// Sync workspaces so new worktree gets stable ID.
	if _, err := s.SyncProjectWorktrees(ctx, st, g, p); err != nil {
		return res, err
	}
	ws, err := st.FindWorkspaceByPath(ctx, targetPath)
	if err != nil {
		return res, err
	}
	res.WorkspaceID = ws.WorkspaceID
	if opts.Template != "" {
		tmpl := opts.Template
		_ = st.SetWorkspaceFlags(ctx, ws.WorkspaceID, nil, nil, &tmpl)
		ws.Template = tmpl
	}
	res.CompletedPhases = append(res.CompletedPhases, "worktree_created")
	res.Phase = "worktree_created"
	saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "worktree_created", "running", "", "", map[string]any{"path": targetPath})

	if opts.NoOpen {
		res.Phase = "done"
		saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "done", "succeeded", "", "", map[string]any{"path": targetPath})
		return res, nil
	}

	var taskReq *agent.TaskRequest
	if opts.Task != "" {
		taskReq = &agent.TaskRequest{Task: opts.Task, Role: opts.TaskRole, Provider: cctx.Provider}
	}
	openRes, oerr := s.OpenWorkspaceByID(ctx, cctx, st, g, ws, opts.Template, opts.Background, false, taskReq)
	res.Open = openRes
	if openRes != nil {
		res.TaskDelivery = openRes.TaskDelivery
	}
	if openRes != nil {
		res.Phase = openRes.Phase
	}
	if oerr != nil {
		saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "open_failed", "partial", "open_failed", oerr.Error(), map[string]any{"path": targetPath})
		return res, attachCreateActions(oerr, ws.WorkspaceID)
	}
	res.CompletedPhases = append(res.CompletedPhases, "session_ready")
	res.Phase = "done"
	saveOpPhase(ctx, st, opID, p.ProjectID, ws.WorkspaceID, opts.Branch, "done", "succeeded", "", "", map[string]any{"path": targetPath})
	return res, nil
}

func attachCreateActions(err error, wsID string) error {
	var ae *cli.AppError
	if errors.As(err, &ae) {
		cp := *ae
		cp.Actions = append(cp.Actions, cli.Action{Label: "Open workspace (reuses existing worktree)", Action: "open", Args: []string{"open", wsID}})
		return &cp
	}
	return err
}

func saveOpPhase(ctx context.Context, st *store.Store, id, projID, wsID, branch, phase, status, errCode, errMsg string, payload map[string]any) {
	_ = st.SaveOperation(ctx, &store.Operation{
		OperationID: id, ProjectID: projID, WorkspaceID: wsID, TargetBranch: branch,
		Phase: phase, Status: status, ErrorCode: errCode, ErrorMessage: errMsg, Payload: payload,
	})
}

func operationPayloadSummary(op *store.Operation) string {
	b, _ := json.Marshal(op.Payload)
	return string(b)
}
