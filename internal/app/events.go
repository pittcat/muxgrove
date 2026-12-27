package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"muxgrove/internal/agent"
	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/template"
	"muxgrove/internal/tmux"
)

type AgentStatusItem struct {
	WorkspaceID    string `json:"workspace_id"`
	ProjectID      string `json:"project_id,omitempty"`
	Path           string `json:"path,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Socket         string `json:"socket"`
	SessionID      string `json:"session_id,omitempty"`
	Role           string `json:"role"`
	Provider       string `json:"provider"`
	PaneID         string `json:"pane_id,omitempty"`
	Status         string `json:"status"` // working, waiting, idle, unknown, stopped
	ConversationID string `json:"conversation_id,omitempty"`
	EventAt        int64  `json:"event_at,omitempty"`
	ProcessAlive   bool   `json:"process_alive"`
	CanExactResume bool   `json:"can_exact_resume"`
}

func registerEventHandlers(m map[string]HandlerFunc) {
	m["hook"] = func(ctx context.Context, inv *Invocation) (any, []string, error) {
		return runHookIngest(ctx, inv)
	}
}

// runHookIngest ingests one hook JSON from stdin. Never logs prompt body or raw payload.
func runHookIngest(ctx context.Context, inv *Invocation) (any, []string, error) {
	provider := inv.Ctx.Provider
	ec := agent.EventContext{Socket: inv.Ctx.Socket, Provider: provider}
	var paneFlag string
	for i := 0; i < len(inv.Args); i++ {
		a := inv.Args[i]
		next := func() string {
			if i+1 >= len(inv.Args) {
				return ""
			}
			i++
			return inv.Args[i]
		}
		switch a {
		case "--provider":
			provider = next()
		case "--workspace":
			ec.WorkspaceID = next()
		case "--role":
			ec.Role = next()
		case "--pane":
			paneFlag = next()
		case "--generation":
			ec.Generation = next()
		case "--event-time":
			fmt.Sscanf(next(), "%d", &ec.EventTime)
		}
	}
	ec.Provider = provider
	tc := tmux.NewClient(inv.Ctx.Socket, inv.Ctx.Env)

	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()

	// Derive missing identity from tmux pane options (runtime truth, never event payload).
	paneID := paneFlag
	if paneID == "" {
		paneID = inv.Ctx.EnvValue("TMUX_PANE")
	}
	if (ec.WorkspaceID == "" || ec.Role == "" || ec.Generation == "") && paneID != "" {
		out, err := tc.RunChecked(ctx, "display-message", "-p", "-t", paneID, "#{@muxgrove_window_workspace}\t#{@muxgrove_window_generation}\t#{@muxgrove_workspace}\t#{@muxgrove_generation}\t#{@muxgrove_role}\t#{session_id}")
		if err == nil {
			f := strings.Split(strings.TrimRight(out, "\r\n"), "\t")
			for len(f) < 6 {
				f = append(f, "")
			}
			wsOpt, genOpt := f[2], f[3]
			if f[0] != "" {
				wsOpt, genOpt = f[0], f[1]
			}
			if ec.WorkspaceID == "" {
				ec.WorkspaceID = wsOpt
			}
			if ec.Generation == "" {
				ec.Generation = genOpt
			}
			if ec.Role == "" {
				ec.Role = f[4]
			}
			ec.SessionID = f[5]
		}
	}
	if ec.PaneID == "" {
		ec.PaneID = paneID
	}
	if ec.WorkspaceID == "" || ec.Role == "" {
		return &agent.EventOutcome{Accepted: false, Ignored: true, Reason: "cannot determine workspace/role from pane or flags", Status: "unknown"}, nil, nil
	}
	if ec.SessionID == "" || ec.Generation == "" {
		if b, err := st.GetBinding(ctx, ec.WorkspaceID, inv.Ctx.Socket); err == nil {
			if ec.SessionID == "" {
				ec.SessionID = b.SessionID
			}
			if ec.Generation == "" {
				ec.Generation = b.Generation
			}
		}
	}

	raw, err := io.ReadAll(io.LimitReader(inv.Stdin, 2<<20))
	if err != nil {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "failed to read hook stdin: "+err.Error(), cli.ExitInvalid)
	}
	out, err := agent.HandleHookEvent(ctx, st, tc, ec, raw)
	return out, nil, err
}

func handleAgentStatusLike(ctx context.Context, inv *Invocation, waitingOnly bool) (any, error) {
	projectRef := ""
	socketFilter := inv.Ctx.Socket
	allSockets := false
	staleAfter := int64(0) // opt-in staleness window (--stale-after seconds)
	for i := 0; i < len(inv.Args); i++ {
		switch inv.Args[i] {
		case "--project":
			if i+1 < len(inv.Args) {
				i++
				projectRef = inv.Args[i]
			}
		case "--all-sockets", "--global":
			allSockets = true
		case "--stale-after":
			if i+1 < len(inv.Args) {
				i++
				fmt.Sscanf(inv.Args[i], "%d", &staleAfter)
			}
		}
	}
	st, err := inv.Service.OpenStore(inv.Ctx)
	if err != nil {
		return nil, err
	}
	defer st.Close()

	wsFilter := ""
	if projectRef != "" {
		p, err := resolveProject(ctx, st, inv, projectRef)
		if err != nil {
			return nil, err
		}
		wsFilter = p.ProjectID
	}
	workspaces, err := st.ListWorkspaces(ctx, store.WorkspaceFilter{ProjectID: wsFilter, IncludeArchived: false})
	if err != nil {
		return nil, err
	}
	bindings, err := st.ListBindings(ctx, "")
	if err != nil {
		return nil, err
	}
	bindByKey := map[string]*store.Binding{}
	for i := range bindings {
		b := &bindings[i]
		bindByKey[b.WorkspaceID+"\x00"+b.Socket] = b
	}
	convs, err := st.ListConversations(ctx, "", "")
	if err != nil {
		return nil, err
	}
	convByKey := map[string]*store.Conversation{}
	for i := range convs {
		c := &convs[i]
		convByKey[c.WorkspaceID+"\x00"+c.Socket+"\x00"+c.Provider+"\x00"+c.Role] = c
	}

	// Cache sessions and panes per socket with active bindings: batched, no per-worktree session queries.
	sockSessions := map[string][]tmux.SessionInfo{}
	sockPanes := map[string][]tmux.PaneInfo{}
	sockReachable := map[string]bool{}
	tmuxQueried := map[string]bool{}
	ensureSocketData := func(sock string) {
		if tmuxQueried[sock] {
			return
		}
		tmuxQueried[sock] = true
		tc := tmux.NewClient(sock, inv.Ctx.Env)
		sessions, err := tmux.ListManagedSessions(ctx, tc)
		if err != nil {
			sockReachable[sock] = false
			return
		}
		sockReachable[sock] = true
		sockSessions[sock] = sessions
		panes, err := tmux.ListPanes(ctx, tc, "")
		if err == nil {
			sockPanes[sock] = panes
		}
	}

	socketsToConsider := map[string]bool{}
	for _, b := range bindings {
		if b.Status == "active" && (allSockets || b.Socket == socketFilter) {
			socketsToConsider[b.Socket] = true
		}
	}
	if !allSockets {
		socketsToConsider[socketFilter] = true
	}

	items := []AgentStatusItem{}
	now := time.Now().UnixMilli()
	roleMetaCache := map[string]map[string]string{} // wsID -> role->provider

	for _, ws := range workspaces {
		for sock := range socketsToConsider {
			ensureSocketData(sock)
			b := bindByKey[ws.WorkspaceID+"\x00"+sock]
			// Collect candidate roles from binding panes and conversations for this ws+socket.
			roleSet := map[string]bool{}
			roleProv := map[string]string{}
			if b != nil {
				for r := range b.Panes {
					roleSet[r] = true
				}
			}
			if sockReachable[sock] {
				for _, p := range sockPanes[sock] {
					prov := pRoleProviderFromPane(roleMetaForWS(ctx, st, inv, ws, roleMetaCache), &p)
					if (prov == "claude" || prov == "codex" || prov == "omp") && (b == nil || b.SessionID == "" || p.SessionID == b.SessionID) {
						roleSet[p.Role] = true
						roleProv[p.Role] = prov
					}
				}
			}
			for i := range convs {
				c := &convs[i]
				if c.WorkspaceID == ws.WorkspaceID && c.Socket == sock {
					roleSet[c.Role] = true
					if roleProv[c.Role] == "" {
						roleProv[c.Role] = c.Provider
					}
				}
			}
			if len(roleSet) == 0 {
				continue
			}
			for role := range roleSet {
				prov := roleProv[role]
				if prov == "" {
					prov = "claude"
					if strings.Contains(role, "codex") {
						prov = "codex"
					} else if role == "omp" {
						prov = "omp"
					}
				}
				item := AgentStatusItem{
					WorkspaceID: ws.WorkspaceID, ProjectID: ws.ProjectID, Path: ws.Path, Branch: ws.Branch,
					Socket: sock, Role: role, Provider: prov, Status: "unknown",
				}
				paneAlive := false
				if b != nil && b.Status == "active" {
					item.SessionID = b.SessionID
					item.PaneID = b.Panes[role]
					if sockReachable[sock] {
						for _, s := range sockSessions[sock] {
							if s.ID == b.SessionID && s.Generation == b.Generation && s.WorkspaceID == ws.WorkspaceID {
								for _, p := range sockPanes[sock] {
									if p.SessionID == b.SessionID && (p.Role == role || (item.PaneID != "" && p.ID == item.PaneID)) {
										paneAlive = !p.Dead && !p.FallbackShell
										item.PaneID = p.ID
										break
									}
								}
							}
						}
					}
				}
				item.ProcessAlive = paneAlive
				var conv *store.Conversation
				for _, pr := range []string{prov, "claude", "codex", "omp"} {
					if c := convByKey[ws.WorkspaceID+"\x00"+sock+"\x00"+pr+"\x00"+role]; c != nil {
						conv = c
						item.ConversationID = c.ConversationID
						item.EventAt = c.EventAt
						break
					}
				}
				switch {
				case b == nil || b.Status != "active" || !paneAlive:
					item.Status = "stopped"
					item.ProcessAlive = false
				case conv == nil || conv.LastEvent == "" || conv.EventAt == 0:
					item.Status = "unknown"
				case staleAfter > 0 && now-conv.EventAt > staleAfter*1000:
					item.Status = "unknown"
				default:
					item.Status = conv.Status
				}
				item.CanExactResume = item.ConversationID != ""
				if waitingOnly && item.Status != "waiting" {
					continue
				}
				items = append(items, item)
			}
		}
	}
	out := map[string]any{
		"socket": socketFilter,
		"items":  items,
		"count":  len(items),
	}
	return out, nil
}

func pRoleProviderFromPane(meta map[string]string, p *tmux.PaneInfo) string {
	if v := meta[p.Role]; v != "" {
		return v
	}
	if p.Role != "" {
		if strings.Contains(p.Role, "claude") {
			return "claude"
		}
		if strings.Contains(p.Role, "codex") {
			return "codex"
		}
		if p.Role == "omp" || strings.HasPrefix(p.Role, "omp-") {
			return "omp"
		}
	}
	return ""
}

func roleMetaForWS(ctx context.Context, st *store.Store, inv *Invocation, ws store.Workspace, cache map[string]map[string]string) map[string]string {
	if m, ok := cache[ws.WorkspaceID]; ok {
		return m
	}
	m := map[string]string{}
	p, err := st.GetProject(ctx, ws.ProjectID)
	if err != nil {
		return m
	}
	// Pure parse without trust needed for role->provider metadata.
	tmpl, err := resolveTemplateMetaPure(ws.Path, p.RootDir, ws.Template, p.DefaultTemplate, userConfigDir(inv.Ctx), p.TrustedDigest)
	if err == nil {
		for _, rp := range tmpl.Panes {
			if rp.Provider != "" {
				m[rp.Role] = rp.Provider
			}
		}
	}
	cache[ws.WorkspaceID] = m
	return m
}

func hookConfigForProvider(provider string) (map[string]any, error) {
	if provider != "claude" && provider != "codex" {
		return nil, cli.NewError(cli.CodeInvalidInput, "provider must be claude or codex", cli.ExitInvalid)
	}
	// Hook command uses dynamic tmux pane context; --json omitted so stdout is pure "{}" object JSON.
	cmd := "muxgrove agent hook --provider " + provider
	events := map[string][]string{
		"SessionStart":     {cmd},
		"SessionEnd":       {cmd},
		"UserPromptSubmit": {cmd},
		"Stop":             {cmd},
		"SubagentStop":     {cmd},
		"Notification":     {cmd},
	}
	hooksObj := map[string]any{}
	for ev, cmds := range events {
		var inner []any
		for _, c := range cmds {
			inner = append(inner, map[string]any{"type": "command", "command": c, "timeout": 5})
		}
		entry := map[string]any{"hooks": inner}
		if ev == "SessionStart" {
			entry["matcher"] = "startup|resume|clear|compact"
		}
		hooksObj[ev] = []any{entry}
	}
	notes := []string{}
	if provider == "codex" {
		notes = append(notes, "Codex loads hooks from $CODEX_HOME/hooks.json or .codex/hooks.json; review and trust hook hashes via /hooks before Codex executes them. Codex expects JSON stdout from Stop/SubagentStop hooks (muxgrove emits {}).")
	} else {
		notes = append(notes, "Claude Code loads hooks from ~/.claude/settings.json or project .claude/settings.json; review and merge the 'hooks' key without deleting existing hooks.")
	}
	notes = append(notes, "Revoke by removing only the muxgrove hook command entries from the settings file; muxgrove never edits user dotfiles automatically.")
	return map[string]any{"provider": provider, "config": map[string]any{"hooks": hooksObj}, "notes": notes}, nil
}

func resolveTemplateMetaPure(wsPath, projRoot, wsTemplate, projDefault, cfgDir, trustedDig string) (*template.Resolved, error) {
	name := wsTemplate
	if name == "" {
		name = projDefault
	}
	return template.Resolve(name, template.ResolveOptions{
		WorktreePath: wsPath, ProjectRoot: projRoot, ConfigDir: cfgDir,
		ProjectDefault: projDefault, TrustedDigest: trustedDig,
	})
}
