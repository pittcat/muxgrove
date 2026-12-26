package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/tmux"
)

type EditorLocateResult struct {
	WorkspaceID     string `json:"workspace_id"`
	ProjectID       string `json:"project_id"`
	Path            string `json:"path"` // worktree root
	RelativePath    string `json:"relative_path,omitempty"`
	TargetPath      string `json:"target_path,omitempty"`
	Line            int    `json:"line"`
	FileExists      bool   `json:"file_exists"`
	SymlinkSafe     bool   `json:"symlink_safe"`
	WorkspaceOpened bool   `json:"workspace_opened"`
	SessionID       string `json:"session_id,omitempty"`
	Socket          string `json:"socket"`
	PaneID          string `json:"pane_id,omitempty"`
	NvimRPC         string `json:"nvim_rpc,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

func safeJoinUnderRoot(root, rel string) (string, string, error) {
	if filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("relative path expected, got absolute %s", rel)
	}
	cleanRoot := filepath.Clean(root)
	full := filepath.Clean(filepath.Join(cleanRoot, rel))
	relCheck, err := filepath.Rel(cleanRoot, full)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path %s escapes worktree root", rel)
	}
	// Symlink resolution check for existing targets.
	resRoot, rerr := filepath.EvalSymlinks(cleanRoot)
	if rerr != nil {
		return "", "", rerr
	}
	resTarget, terr := filepath.EvalSymlinks(full)
	if terr != nil {
		if os.IsNotExist(terr) {
			return full, relCheck, os.ErrNotExist
		}
		return "", "", terr
	}
	tRel, rerr2 := filepath.Rel(resRoot, resTarget)
	if rerr2 != nil || tRel == ".." || strings.HasPrefix(tRel, ".."+string(filepath.Separator)) {
		return full, relCheck, fmt.Errorf("symlink escape outside worktree")
	}
	return resTarget, relCheck, nil
}

func registerEditorHandlers(m map[string]HandlerFunc) {
	m["editor"] = handleEditorCmd
}

func handleEditorCmd(ctx context.Context, inv *Invocation) (any, []string, error) {
	if len(inv.Args) == 0 {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "editor requires subcommand: locate or register-rpc", cli.ExitInvalid)
	}
	sub := inv.Args[0]
	rest := inv.Args[1:]
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	g := inv.Service.Git(inv.Ctx)

	switch sub {
	case "register-rpc":
		paneFlag, rpcAddr := "", ""
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--pane":
				if i+1 < len(rest) {
					i++
					paneFlag = rest[i]
				}
			case "--rpc":
				if i+1 < len(rest) {
					i++
					rpcAddr = rest[i]
				}
			}
		}
		if paneFlag == "" {
			paneFlag = inv.Ctx.EnvValue("TMUX_PANE")
		}
		if paneFlag == "" || rpcAddr == "" {
			return map[string]any{"registered": false, "reason": "missing pane or rpc address"}, nil, nil
		}
		tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
		out, err := tc.RunChecked(ctx, "display-message", "-p", "-t", paneFlag, "#{@muxgrove_workspace}\t#{@muxgrove_generation}\t#{session_id}\t#{@muxgrove_window_workspace}\t#{@muxgrove_window_generation}\t#{window_id}")
		if err != nil {
			return map[string]any{"registered": false, "reason": "pane not found on socket"}, nil, nil
		}
		f := strings.Split(strings.TrimRight(out, "\r\n"), "\t")
		for len(f) < 6 {
			f = append(f, "")
		}
		if f[3] != "" {
			// Window-mode environment: verify window tag, generation and pane membership.
			winEnv, werr := tmux.ResolveWindowEnvironment(ctx, tc, f[3])
			if werr != nil || winEnv == nil || winEnv.WindowID != f[5] || winEnv.Generation != f[4] {
				return map[string]any{"registered": false, "reason": "window/pane does not match managed window"}, nil, nil
			}
			inWin := false
			for _, p := range winEnv.PaneList {
				if p.ID == paneFlag {
					inWin = true
					break
				}
			}
			if !inWin {
				return map[string]any{"registered": false, "reason": "pane not in managed window"}, nil, nil
			}
			if _, err := tc.RunChecked(ctx, "set-option", "-p", "-t", paneFlag, "@muxgrove_nvim_rpc", rpcAddr); err != nil {
				return nil, nil, err
			}
			return map[string]any{"registered": true, "pane_id": paneFlag, "window_id": winEnv.WindowID, "workspace_id": winEnv.WorkspaceID, "rpc": rpcAddr}, nil, nil
		}
		if f[0] == "" {
			return map[string]any{"registered": false, "reason": "pane is not inside a managed muxgrove session"}, nil, nil
		}
		b, berr := st.GetBinding(ctx, f[0], inv.Ctx.Socket)
		if berr != nil || b.Status != "active" || b.SessionID != f[2] || b.Generation != f[1] {
			return map[string]any{"registered": false, "reason": "session/pane does not match active binding"}, nil, nil
		}
		// Verify pane belongs to that session via tmux list-panes.
		panes, perr := tmux.ListPanes(ctx, tc, b.SessionID)
		if perr != nil {
			return map[string]any{"registered": false, "reason": "cannot list binding panes"}, nil, nil
		}
		inSession := false
		for _, p := range panes {
			if p.ID == paneFlag {
				inSession = true
			}
		}
		if !inSession {
			return map[string]any{"registered": false, "reason": "pane not in bound session"}, nil, nil
		}
		if _, err := tc.RunChecked(ctx, "set-option", "-p", "-t", paneFlag, "@muxgrove_nvim_rpc", rpcAddr); err != nil {
			return nil, nil, err
		}
		return map[string]any{"registered": true, "pane_id": paneFlag, "workspace_id": f[0], "rpc": rpcAddr}, nil, nil

	case "locate":
		fileArg, relArg, wsRef := "", "", ""
		openEnv := false
		line := 1
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--file":
				if i+1 < len(rest) {
					i++
					fileArg = rest[i]
				}
			case "--rel":
				if i+1 < len(rest) {
					i++
					relArg = rest[i]
				}
			case "--workspace":
				if i+1 < len(rest) {
					i++
					wsRef = rest[i]
				}
			case "--open":
				openEnv = true
			case "--line":
				if i+1 < len(rest) {
					i++
					fmt.Sscanf(rest[i], "%d", &line)
				}
			}
		}
		if line < 1 {
			line = 1
		}
		ws, err := inv.Service.ResolveWorkspace(ctx, st, g, inv.Ctx, wsRef)
		if err != nil {
			return nil, nil, err
		}
		res := &EditorLocateResult{
			WorkspaceID: ws.WorkspaceID, ProjectID: ws.ProjectID, Path: ws.Path,
			Line: line, Socket: inv.Ctx.Socket,
		}

		// Open environment first if requested (so env opens even when file missing or RPC fails).
		if openEnv {
			openRes, oerr := inv.Service.OpenWorkspace(ctx, inv.Ctx, ws.WorkspaceID, "", true, false, nil)
			if oerr != nil {
				return res, nil, oerr
			}
			res.WorkspaceOpened = true
			res.SessionID = openRes.SessionID
		} else if b, berr := st.GetBinding(ctx, ws.WorkspaceID, inv.Ctx.Socket); berr == nil && b.Status == "active" {
			res.SessionID = b.SessionID
		}

		// Compute relative path from source file if given.
		rel := relArg
		if rel == "" && fileArg != "" {
			// Find longest workspace path prefix containing fileArg.
			allWS, _ := st.ListWorkspaces(ctx, store.WorkspaceFilter{IncludeArchived: true})
			var bestRoot string
			fAbs := filepath.Clean(fileArg)
			for _, w := range allWS {
				wp := w.Path
				if fAbs == wp || strings.HasPrefix(fAbs, wp+string(filepath.Separator)) {
					if len(wp) > len(bestRoot) {
						bestRoot = wp
					}
				}
			}
			if bestRoot != "" {
				r, rerr := filepath.Rel(bestRoot, fAbs)
				if rerr == nil {
					rel = r
				}
			} else {
				// Fallback to filename when source file is outside all registered workspaces.
				rel = filepath.Base(fileArg)
			}
		}
		if rel == "" {
			return res, nil, cli.NewError(cli.CodeInvalidInput, "editor locate needs --file or --rel", cli.ExitInvalid)
		}

		target, cleanRel, jerr := safeJoinUnderRoot(ws.Path, rel)
		res.RelativePath = cleanRel
		if target != "" {
			res.TargetPath = target
		}
		if jerr != nil {
			res.SymlinkSafe = false
			if os.IsNotExist(jerr) {
				res.FileExists = false
				res.Reason = "target file does not exist in worktree; not creating a new file"
			} else {
				res.Reason = jerr.Error()
			}
			return res, nil, nil
		}
		res.SymlinkSafe = true
		stInfo, statErr := os.Stat(target)
		if statErr != nil || !stInfo.Mode().IsRegular() {
			res.FileExists = false
			res.Reason = "target path is missing or not a regular file"
			return res, nil, nil
		}
		res.FileExists = true

		// Find editor RPC only within the target environment (bound session or tagged window).
		binding, _ := st.GetBinding(ctx, ws.WorkspaceID, inv.Ctx.Socket)
		tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)
		winEnv, _ := tmux.ResolveWindowEnvironment(ctx, tc, ws.WorkspaceID)
		var panes []tmux.PaneInfo
		var perr error
		if inv.Ctx.Placement == "window" && winEnv != nil {
			res.SessionID = winEnv.SessionID
			panes, perr = tmux.ListPanesInWindow(ctx, tc, winEnv.WindowID)
		} else if binding != nil && binding.Status == "active" {
			res.SessionID = binding.SessionID
			panes, perr = tmux.ListPanes(ctx, tc, binding.SessionID)
		} else if winEnv != nil {
			res.SessionID = winEnv.SessionID
			panes, perr = tmux.ListPanesInWindow(ctx, tc, winEnv.WindowID)
		} else {
			res.Reason = "workspace environment is not running on socket"
			return res, nil, nil
		}
		if perr != nil {
			res.Reason = "cannot list environment panes: " + perr.Error()
			return res, nil, nil
		}
		type cand struct{ id, rpc, role string }
		var editorCands, otherCands []cand
		for _, p := range panes {
			if p.Dead {
				continue
			}
			rpcOut, rerr := tc.RunChecked(ctx, "display-message", "-p", "-t", p.ID, "#{@muxgrove_nvim_rpc}")
			rpc := strings.TrimSpace(rpcOut)
			if rerr != nil || rpc == "" {
				continue
			}
			if p.Role == "editor" {
				editorCands = append(editorCands, cand{p.ID, rpc, p.Role})
			} else {
				otherCands = append(otherCands, cand{p.ID, rpc, p.Role})
			}
		}
		var chosen *cand
		if len(editorCands) > 0 {
			chosen = &editorCands[0]
		} else if len(otherCands) > 0 {
			chosen = &otherCands[0]
		}
		if chosen != nil {
			res.PaneID = chosen.id
			res.NvimRPC = chosen.rpc
		} else {
			res.Reason = "no managed Neovim RPC registered in environment panes"
		}
		return res, nil, nil
	}
	return nil, nil, cli.NewError(cli.CodeInvalidInput, "unknown editor subcommand "+sub, cli.ExitInvalid)
}
