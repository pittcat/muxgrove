package app

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"muxgrove/internal/agent"
	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/tmux"
)

func registerAgentHandlers(m map[string]HandlerFunc) {
	m["agent"] = handleAgentCmd
}

func lookPathInEnv(name string, pathEnv string) string {
	if name == "" {
		return ""
	}
	if strings.Contains(name, "/") {
		return name
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	if full, err := exec.LookPath(name); err == nil {
		return full
	}
	return ""
}

func handleAgentCmd(ctx context.Context, inv *Invocation) (any, []string, error) {
	sub := "capabilities"
	rest := inv.Args
	if len(rest) > 0 {
		sub = rest[0]
		rest = rest[1:]
	}
	switch sub {
	case "hook":
		subInv := *inv
		subInv.Args = rest
		return runHookIngest(ctx, &subInv)
	case "status":
		subInv := *inv
		subInv.Args = rest
		r, err := handleAgentStatusLike(ctx, &subInv, false)
		return r, nil, err
	case "waiting":
		subInv := *inv
		subInv.Args = rest
		r, err := handleAgentStatusLike(ctx, &subInv, true)
		return r, nil, err
	case "hook-config":
		prov := inv.Ctx.Provider
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--provider" && i+1 < len(rest) {
				prov = rest[i+1]
			}
		}
		r, err := hookConfigForProvider(prov)
		return r, nil, err
	case "resume-options":
		wsRef := ""
		sock := inv.Ctx.Socket
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--workspace" && i+1 < len(rest) {
				i++
				wsRef = rest[i]
			} else if rest[i] == "--socket" && i+1 < len(rest) {
				i++
				sock = rest[i]
			}
		}
		st, err := inv.Service.OpenStore(inv.Ctx)
		if err != nil {
			return nil, nil, err
		}
		defer st.Close()
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, wsRef)
		if err != nil {
			return nil, nil, err
		}
		subCctx := *inv.Ctx
		subCctx.Socket = sock
		tc := tmux.NewClient(sock, subCctx.Env)
		roles, hints := templateRolesAndProviders(ctx, st, ws, &subCctx)
		ropts, err := agent.ListResumeOptions(ctx, st, tc, ws.WorkspaceID, sock, roles, hints)
		return map[string]any{"workspace_id": ws.WorkspaceID, "socket": sock, "options": ropts}, nil, err
	case "resume":
		req := agent.ResumeRequest{}
		wsRef := ""
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			next := func() string {
				if i+1 >= len(rest) {
					return ""
				}
				i++
				return rest[i]
			}
			switch a {
			case "--workspace":
				wsRef = next()
			case "--role":
				req.Role = next()
			case "--mode":
				req.Mode = next()
			case "--force":
				req.Force = true
			case "--bin":
				req.BinOverride = next()
			}
		}
		st, err := inv.Service.OpenStore(inv.Ctx)
		if err != nil {
			return nil, nil, err
		}
		defer st.Close()
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, wsRef)
		if err != nil {
			return nil, nil, err
		}
		// Ensure session & target pane exist when offline; reopen in background first without restarting live sessions.
		tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
		needReopen := false
		if b, berr := st.GetBinding(ctx, ws.WorkspaceID, inv.Ctx.Socket); berr != nil || b.Status != "active" || !tc.TargetExists(ctx, "session", b.SessionID) {
			needReopen = true
		}
		if needReopen {
			if _, oerr := inv.Service.OpenWorkspace(ctx, inv.Ctx, ws.WorkspaceID, "", true, false, nil); oerr != nil {
				return nil, nil, oerr
			}
			req.Force = true // user explicitly asked resume on offline session; replace freshly built pane command
		}
		// If role pane missing in running session, repair layout via open first.
		if req.Role != "" {
			// OpenWorkspace reuses running processes and fills missing panes via ApplyLayout.
			inv.Service.OpenWorkspace(ctx, inv.Ctx, ws.WorkspaceID, "", true, false, nil)
		}
		req.WorkspaceID = ws.WorkspaceID
		rr, err := agent.ResumeConversation(ctx, st, inv.Ctx, req)
		return rr, nil, err
	case "capabilities":
		cl := agent.ClaudeProvider{}.Capabilities()
		cx := agent.CodexProvider{}.Capabilities()
		om := agent.OMPProvider{}.Capabilities()
		cl.BinaryAvailable = lookPathInEnv("claude", inv.Ctx.EnvValue("PATH")) != ""
		cx.BinaryAvailable = lookPathInEnv("codex", inv.Ctx.EnvValue("PATH")) != ""
		om.BinaryAvailable = lookPathInEnv("omp", inv.Ctx.EnvValue("PATH")) != ""
		return map[string]any{"claude": cl, "codex": cx, "omp": om}, nil, nil

	case "launch", "send":
		req := agent.TaskRequest{Mode: "launch"}
		if sub == "send" {
			req.Mode = "send"
		}
		wsRef := ""
		taskFile := ""
		bins := map[string]string{}
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			next := func() (string, error) {
				if i+1 >= len(rest) {
					return "", cli.NewError(cli.CodeInvalidInput, "missing value for "+a, cli.ExitInvalid)
				}
				i++
				return rest[i], nil
			}
			switch a {
			case "--workspace":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				wsRef = v
			case "--task-role", "--role", "--target":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				req.Role = v
			case "--provider":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				req.Provider = v
			case "--task":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				req.Task = v
			case "--task-file":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				taskFile = v
			case "--task-stdin":
				req.UseStdin = true
			case "--mode":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				req.Mode = v
			case "--operation-id":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				req.OperationID = v
			case "--force-resend":
				req.ForceResend = true
			case "--claude-bin":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				bins["claude"] = v
			case "--codex-bin":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				bins["codex"] = v
			case "--omp-bin":
				v, err := next()
				if err != nil {
					return nil, nil, err
				}
				bins["omp"] = v
			default:
				if strings.HasPrefix(a, "--") {
					return nil, nil, cli.NewError(cli.CodeInvalidInput, "unknown agent flag "+a, cli.ExitInvalid)
				}
				if wsRef == "" {
					wsRef = a
				}
			}
		}
		if req.Provider == "" {
			req.Provider = inv.Ctx.Provider
		}
		if taskFile != "" {
			b, err := os.ReadFile(taskFile)
			if err != nil {
				return nil, nil, cli.NewError(cli.CodeInvalidInput, "cannot read task file: "+err.Error(), cli.ExitInvalid)
			}
			req.Task = string(b)
		}
		if req.UseStdin {
			b, err := io.ReadAll(io.LimitReader(inv.Stdin, 1<<20))
			if err != nil {
				return nil, nil, cli.NewError(cli.CodeInvalidInput, "cannot read task stdin: "+err.Error(), cli.ExitInvalid)
			}
			req.Task = string(b)
			req.UseStdin = false
		}
		if bins["claude"] == "" {
			if full := lookPathInEnv("claude", inv.Ctx.EnvValue("PATH")); full != "" {
				bins["claude"] = full
			}
		}
		if bins["codex"] == "" {
			if full := lookPathInEnv("codex", inv.Ctx.EnvValue("PATH")); full != "" {
				bins["codex"] = full
			}
		}
		if bins["omp"] == "" {
			if full := lookPathInEnv("omp", inv.Ctx.EnvValue("PATH")); full != "" {
				bins["omp"] = full
			}
		}
		req.BinOverrides = bins

		st, err := inv.Service.OpenStore(inv.Ctx)
		if err != nil {
			return nil, nil, err
		}
		defer st.Close()
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, wsRef)
		if err != nil {
			return nil, nil, err
		}
		req.WorkspaceID = ws.WorkspaceID
		dr, err := agent.DeliverTask(ctx, st, inv.Ctx, req)
		return dr, nil, err
	}
	return nil, nil, cli.NewError(cli.CodeInvalidInput, "unknown agent subcommand "+sub, cli.ExitInvalid)
}

func templateRolesAndProviders(ctx context.Context, st *store.Store, ws *store.Workspace, cctx *cli.Context) ([]string, map[string]string) {
	roles := []string{}
	hints := map[string]string{}
	if p, err := st.GetProject(ctx, ws.ProjectID); err == nil {
		if tmpl, err := resolveTemplateMetaPure(ws.Path, p.RootDir, ws.Template, p.DefaultTemplate, userConfigDir(cctx), p.TrustedDigest); err == nil {
			for _, rp := range tmpl.Panes {
				if rp.Provider != "" {
					hints[rp.Role] = rp.Provider
					roles = append(roles, rp.Role)
				} else if strings.Contains(rp.Role, "claude") || strings.Contains(rp.Role, "codex") || rp.Role == "omp" {
					roles = append(roles, rp.Role)
				}
			}
		}
	}
	return roles, hints
}
