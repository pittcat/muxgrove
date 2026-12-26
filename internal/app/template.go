package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/template"
	"muxgrove/internal/tmux"
)

func envFromList(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func userConfigDir(cctx *cli.Context) string {
	if xdg := envFromList(cctx.Env, "XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "muxgrove")
	}
	return filepath.Join(cctx.HomeDir, ".config", "muxgrove")
}

func (s *Service) resolveTemplateForWorkspace(ctx context.Context, cctx *cli.Context, st *store.Store, ws *store.Workspace, override string) (*template.Resolved, error) {
	p, err := st.GetProject(ctx, ws.ProjectID)
	if err != nil {
		return nil, err
	}
	name := override
	if name == "" {
		name = ws.Template
	}
	if name == "" {
		name = p.DefaultTemplate
	}
	// If still empty, read project default_template from TOML inside Resolve.
	res, err := template.Resolve(name, template.ResolveOptions{
		WorktreePath:   ws.Path,
		ProjectRoot:    p.RootDir,
		ConfigDir:      userConfigDir(cctx),
		ExplicitPath:   cctx.ConfigPath,
		TemplateName:   name,
		ProjectDefault: p.DefaultTemplate,
		TrustedDigest:  p.TrustedDigest,
	})
	return res, err
}

func (s *Service) runProvisionAndLayout(ctx context.Context, cctx *cli.Context, tc *tmux.Client, st *store.Store, ws *store.Workspace, tmplRes *template.Resolved, sessionID, basePaneID string, res *OpenResult, isNew bool) error {
	if !ws.Provisioned {
		_, perr := template.Provision(ctx, st, ws.WorkspaceID, tmplRes, ws.Path, cctx.Env)
		if perr != nil {
			res.Phase = "provision"
			return &cli.AppError{
				Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true,
				Message: "template provisioning failed: " + perr.Error(),
				Phase:   "provision", Result: res, Cause: perr,
				Actions: []cli.Action{{Label: "Retry open (skips completed init steps)", Action: "open", Args: []string{"open", ws.WorkspaceID}}},
			}
		}
	}
	// Persist template name on workspace if not already stored.
	if ws.Template != tmplRes.Name {
		_ = st.SetWorkspaceTemplate(ctx, ws.WorkspaceID, tmplRes.Name)
	}
	panes, lerr := tmux.ApplyLayout(ctx, tc, sessionID, tmplRes, basePaneID)
	if lerr != nil {
		res.Panes = panes
		res.Phase = "layout"
		return &cli.AppError{
			Code: cli.CodePartial, Exit: cli.ExitPartial, Partial: true,
			Message: "layout incomplete: " + lerr.Error(),
			Phase:   "layout", Result: res, Cause: lerr,
			Actions: []cli.Action{{Label: "Retry open to fill missing panes", Action: "open", Args: []string{"open", ws.WorkspaceID}}},
		}
	}
	res.Panes = panes
	res.Template = tmplRes.Name
	_ = st.UpdateBindingPanes(ctx, ws.WorkspaceID, cctx.Socket, panes)
	return nil
}

func registerTemplateHandlers(m map[string]HandlerFunc) {
	m["template"] = handleTemplateCmd
}

func handleTemplateCmd(ctx context.Context, inv *Invocation) (any, []string, error) {
	sub := "list"
	rest := inv.Args
	if len(rest) > 0 {
		sub = rest[0]
		rest = rest[1:]
	}
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)

	switch sub {
	case "list":
		// Resolve builtin templates and any project config.
		var names []string
		for _, b := range []string{"minimal", "claude", "codex", "multi-agent"} {
			names = append(names, b)
		}
		return map[string]any{"templates": names, "user_config": filepath.Join(userConfigDir(inv.Ctx), "config.toml")}, nil, nil

	case "preview":
		tmplName, workspaceRef, projRef := parseTemplateSubFlags(rest)
		if tmplName == "" {
			tmplName = inv.Ctx.Template
		}
		resolved, proj, err := previewResolve(ctx, st, g, inv, tmplName, workspaceRef, projRef)
		if err != nil {
			return nil, nil, &cli.AppError{Code: cli.CodeInvalidInput, Exit: cli.ExitInvalid, Phase: "preview", Message: err.Error()}
		}
		out := map[string]any{
			"preview":    resolved,
			"trusted":    resolved.Trusted,
			"project_id": "",
		}
		if proj != nil {
			out["project_id"] = proj.ProjectID
		}
		if !resolved.Trusted {
			out["actions"] = []cli.Action{{Label: "Trust this project config digest", Action: "trust", Args: []string{"template", "trust", "--project", fmt.Sprint(out["project_id"])}}}
		}
		return out, nil, nil

	case "trust":
		_, _, projRef := parseTemplateSubFlags(rest)
		_, proj, err := previewResolve(ctx, st, g, inv, "", "", projRef)
		if err != nil {
			return nil, nil, err
		}
		pPath := filepath.Join(proj.RootDir, ".muxgrove.toml")
		b, err := os.ReadFile(pPath)
		if err != nil {
			return nil, nil, cli.NewError(cli.CodeInvalidInput, "no .muxgrove.toml found at "+pPath, cli.ExitInvalid)
		}
		sum := sha256.Sum256(b)
		dig := hex.EncodeToString(sum[:])
		if err := st.UpdateProjectMeta(ctx, proj.ProjectID, nil, nil, nil, &dig); err != nil {
			return nil, nil, err
		}
		return map[string]any{"project_id": proj.ProjectID, "trusted_digest": dig, "config_path": pPath}, nil, nil

	case "revoke":
		_, _, projRef := parseTemplateSubFlags(rest)
		p, err := resolveProject(ctx, st, inv, projRef)
		if err != nil {
			return nil, nil, err
		}
		empty := ""
		if err := st.UpdateProjectMeta(ctx, p.ProjectID, nil, nil, nil, &empty); err != nil {
			return nil, nil, err
		}
		return map[string]any{"project_id": p.ProjectID, "trusted_digest": ""}, nil, nil
	}
	return nil, nil, cli.NewError(cli.CodeInvalidInput, "unknown template subcommand "+sub, cli.ExitInvalid)
}

func parseTemplateSubFlags(args []string) (tmplName, workspaceRef, projRef string) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--template":
			if i+1 < len(args) {
				i++
				tmplName = args[i]
			}
		case "--workspace":
			if i+1 < len(args) {
				i++
				workspaceRef = args[i]
			}
		case "--project":
			if i+1 < len(args) {
				i++
				projRef = args[i]
			}
		}
	}
	return
}

func previewResolve(ctx context.Context, st *store.Store, g interface {
	ResolveCommonDir(context.Context, string) (string, string, error)
}, inv *Invocation, tmplName, workspaceRef, projRef string) (*template.Resolved, *store.Project, error) {
	// Find project for worktree path.
	var wsPath, projRoot, trustedDig string
	var proj *store.Project
	if workspaceRef != "" {
		ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, workspaceRef)
		if err != nil {
			return nil, nil, err
		}
		wsPath = ws.Path
		projRoot = ws.Path
		proj, _ = st.GetProject(ctx, ws.ProjectID)
		if proj != nil {
			projRoot = proj.RootDir
			trustedDig = proj.TrustedDigest
		}
	} else if projRef != "" {
		p, err := resolveProject(ctx, st, inv, projRef)
		if err != nil {
			return nil, nil, err
		}
		proj = p
		projRoot = p.RootDir
		wsPath = p.RootDir
		trustedDig = p.TrustedDigest
	} else if ws, err := inv.Service.ResolveWorkspace(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx, ""); err == nil {
		wsPath = ws.Path
		projRoot = ws.Path
		proj, _ = st.GetProject(ctx, ws.ProjectID)
		if proj != nil {
			projRoot = proj.RootDir
			trustedDig = proj.TrustedDigest
		}
	} else {
		wsPath = inv.Ctx.WorkDir
		if p, err := inv.Service.FindOrRegisterProjectForDir(ctx, st, inv.Service.Git(inv.Ctx), inv.Ctx.WorkDir); err == nil {
			proj = p
			projRoot = p.RootDir
			trustedDig = p.TrustedDigest
		}
	}
	if tmplName == "" {
		if proj != nil {
			tmplName = proj.DefaultTemplate
		}
	}
	res, err := template.Resolve(tmplName, template.ResolveOptions{
		WorktreePath: wsPath, ProjectRoot: projRoot,
		ConfigDir: userConfigDir(inv.Ctx), ExplicitPath: inv.Ctx.ConfigPath,
		TemplateName:  tmplName,
		TrustedDigest: trustedDig,
	})
	return res, proj, err
}
