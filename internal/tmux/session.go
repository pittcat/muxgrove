package tmux

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const (
	OptWorkspaceID = "@muxgrove_workspace"
	OptGeneration  = "@muxgrove_generation"
	OptPath        = "@muxgrove_path"
	OptRole        = "@muxgrove_role"
)

type SessionInfo struct {
	ID            string `json:"id"` // $N
	Name          string `json:"name"`
	WorkspaceID   string `json:"workspace_id"`
	Generation    string `json:"generation"`
	WorktreePath  string `json:"worktree_path"`
	AttachedCount int    `json:"attached_count"`
}

type PaneInfo struct {
	ID            string `json:"id"` // %N
	WindowID      string `json:"window_id"`
	SessionID     string `json:"session_id"`
	Role          string `json:"role"`
	Command       string `json:"command"`
	CWD           string `json:"cwd"`
	Dead          bool   `json:"dead"`
	PID           int    `json:"pid,omitempty"`
	FallbackShell bool   `json:"fallback_shell,omitempty"`
}

func splitFields(line string, n int) []string {
	parts := strings.Split(line, "\t")
	for len(parts) < n {
		parts = append(parts, "")
	}
	return parts
}

// ListManagedSessions fetches all tmux sessions and their muxgrove user options
// in a single tmux invocation.
func ListManagedSessions(ctx context.Context, c *Client) ([]SessionInfo, error) {
	format := "#{session_id}\t#{session_name}\t#{@muxgrove_workspace}\t#{@muxgrove_generation}\t#{@muxgrove_path}\t#{session_attached}"
	resRun, err := c.Run(ctx, "list-sessions", "-F", format)
	if err != nil {
		return nil, err
	}
	if resRun.ExitCode != 0 {
		msg := resRun.Stderr + resRun.Stdout
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") || strings.Contains(msg, "No such file or directory") {
			return []SessionInfo{}, nil
		}
		return nil, fmt.Errorf("tmux list-sessions failed: %s", strings.TrimSpace(msg))
	}
	out := strings.TrimRight(resRun.Stdout, "\n")
	var res []SessionInfo
	if strings.TrimSpace(out) == "" {
		return res, nil
	}
	for _, line := range strings.Split(out, "\n") {
		f := splitFields(line, 6)
		attached := 0
		fmt.Sscanf(f[5], "%d", &attached)
		res = append(res, SessionInfo{
			ID: f[0], Name: f[1], WorkspaceID: f[2], Generation: f[3], WorktreePath: f[4], AttachedCount: attached,
		})
	}
	return res, nil
}

func trimAt(opt string) string { return strings.TrimPrefix(opt, "@") }

func ListPanes(ctx context.Context, c *Client, sessionID string) ([]PaneInfo, error) {
	args := []string{"list-panes", "-a"}
	if sessionID != "" {
		args = []string{"list-panes", "-s", "-t", sessionID}
	}
	format := "#{pane_id}\t#{window_id}\t#{session_id}\t#{@muxgrove_role}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_dead}\t#{pane_pid}\t#{@muxgrove_shell_fallback}"
	out, err := c.RunChecked(ctx, append(args, "-F", format)...)
	if err != nil {
		return nil, err
	}
	var res []PaneInfo
	if strings.TrimSpace(out) == "" {
		return res, nil
	}
	for _, line := range strings.Split(out, "\n") {
		f := splitFields(line, 9)
		pid, _ := strconv.Atoi(strings.TrimSpace(f[7]))
		res = append(res, PaneInfo{ID: f[0], WindowID: f[1], SessionID: f[2], Role: f[3], Command: f[4], CWD: f[5], Dead: f[6] == "1", PID: pid, FallbackShell: strings.TrimSpace(f[8]) == "1"})
	}
	return res, nil
}

func CreateSession(ctx context.Context, c *Client, name, path, wsID, generation string) (SessionInfo, map[string]string, error) {
	out, err := c.RunChecked(ctx, "new-session", "-d", "-s", name, "-c", path, "-P", "-F", "#{session_id}\t#{window_id}\t#{pane_id}")
	if err != nil {
		return SessionInfo{}, nil, err
	}
	f := splitFields(strings.Split(out, "\n")[0], 3)
	sess := SessionInfo{ID: f[0], WorktreePath: path, WorkspaceID: wsID, Generation: generation}
	for _, kv := range [][2]string{{OptWorkspaceID, wsID}, {OptGeneration, generation}, {OptPath, path}} {
		if _, err := c.RunChecked(ctx, "set-option", "-t", sess.ID, kv[0], kv[1]); err != nil {
			return sess, nil, fmt.Errorf("set session option %s: %w", kv[0], err)
		}
	}
	// Read back actual session name (tmux may sanitize characters).
	if nameOut, err := c.RunChecked(ctx, "display-message", "-p", "-t", sess.ID, "#{session_name}"); err == nil {
		sess.Name = nameOut
	}
	panes := map[string]string{"shell": f[2]}
	_ = c.SetPaneRole(ctx, f[2], "shell")
	return sess, panes, nil
}

func (c *Client) SetPaneRole(ctx context.Context, paneID, role string) error {
	_, err := c.RunChecked(ctx, "set-option", "-p", "-t", paneID, OptRole, role)
	return err
}

// SwitchClient switches only the named tmux client to target (session $N, window @N, or pane %N).
func (c *Client) SwitchClient(ctx context.Context, client, target string) error {
	_, err := c.RunChecked(ctx, "switch-client", "-c", client, "-t", target)
	return err
}

func (c *Client) ClientExists(ctx context.Context, client string) bool {
	out, err := c.RunChecked(ctx, "list-clients", "-F", "#{client_name}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == client {
			return true
		}
	}
	return false
}

// ClientLocation returns the client's current session, window and pane IDs.
// list-clients evaluates formats in each client's context, unlike display-message -c
// which does not match "client-..." names in tmux 3.6.
func (c *Client) ClientLocation(ctx context.Context, client string) (sessionID, windowID, paneID string, err error) {
	out, err := c.RunChecked(ctx, "list-clients", "-F", "#{client_name}\t#{session_id}\t#{window_id}\t#{pane_id}")
	if err != nil {
		return "", "", "", err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) >= 4 && f[0] == client {
			return f[1], f[2], f[3], nil
		}
	}
	return "", "", "", fmt.Errorf("client %q not found", client)
}

func (c *Client) TargetExists(ctx context.Context, kind, id string) bool {
	if id == "" {
		return false
	}
	switch kind {
	case "pane":
		out, err := c.RunChecked(ctx, "list-panes", "-a", "-F", "#{pane_id}")
		return err == nil && containsLine(out, id)
	case "window":
		out, err := c.RunChecked(ctx, "list-windows", "-a", "-F", "#{window_id}")
		return err == nil && containsLine(out, id)
	case "session":
		out, err := c.RunChecked(ctx, "list-sessions", "-F", "#{session_id}")
		return err == nil && containsLine(out, id)
	}
	return false
}

func containsLine(out, want string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) == want {
			return true
		}
	}
	return false
}
