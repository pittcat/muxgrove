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
	case "capabilities":
		cl := agent.ClaudeProvider{}.Capabilities()
		cx := agent.CodexProvider{}.Capabilities()
		cl.BinaryAvailable = lookPathInEnv("claude", inv.Ctx.EnvValue("PATH")) != ""
		cx.BinaryAvailable = lookPathInEnv("codex", inv.Ctx.EnvValue("PATH")) != ""
		return map[string]any{"claude": cl, "codex": cx}, nil, nil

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
