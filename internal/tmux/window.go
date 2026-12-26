package tmux

import (
	"context"
	"fmt"
	"strings"
)

// Window-scoped management options. Deliberately named differently from
// session-level @muxgrove_* options so a multi-project host session never looks
// like a managed session to ListManagedSessions (tmux formats inherit options).
const (
	OptWindowWorkspace  = "@muxgrove_window_workspace"
	OptWindowGeneration = "@muxgrove_window_generation"
	OptWindowPath       = "@muxgrove_window_path"
	// OptProjectSessionID marks a WT project session that hosts multiple worktree windows.
	// Distinct from @muxgrove_workspace so it is never mistaken for a session-per-worktree binding.
	OptProjectSessionID = "@muxgrove_project_id"
)

type ManagedWindowInfo struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	Name         string `json:"name"`
	WorkspaceID  string `json:"workspace_id"`
	Generation   string `json:"generation"`
	WorktreePath string `json:"worktree_path"`
	PaneCount    int    `json:"pane_count"`
}

// ListManagedWindows lists windows on the socket in a single tmux invocation.
// Window-mode environments are tagged on the window; session-managed windows are not.
func ListManagedWindows(ctx context.Context, c *Client) ([]ManagedWindowInfo, error) {
	format := "#{window_id}\t#{session_id}\t#{window_name}\t#{@muxgrove_window_workspace}\t#{@muxgrove_window_generation}\t#{@muxgrove_window_path}\t#{window_panes}"
	resRun, err := c.Run(ctx, "list-windows", "-a", "-F", format)
	if err != nil {
		return nil, err
	}
	if resRun.ExitCode != 0 {
		msg := resRun.Stderr + resRun.Stdout
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") || strings.Contains(msg, "No such file or directory") {
			return nil, nil
		}
		return nil, fmt.Errorf("tmux list-windows failed: %s", strings.TrimSpace(msg))
	}
	out := strings.TrimRight(resRun.Stdout, "\n")
	var res []ManagedWindowInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		f := splitFields(line, 7)
		count := 0
		fmt.Sscanf(f[6], "%d", &count)
		res = append(res, ManagedWindowInfo{
			ID: f[0], SessionID: f[1], Name: f[2], WorkspaceID: f[3],
			Generation: f[4], WorktreePath: f[5], PaneCount: count,
		})
	}
	return res, nil
}

type WindowEnvironment struct {
	WindowID    string
	WindowName  string
	SessionID   string
	WorkspaceID string
	Generation  string
	Panes       map[string]string
	PaneList    []PaneInfo
}

// ResolveWindowEnvironment finds a live window-mode environment tagged for wsID.
// Returns (nil, nil) when no tagged window exists.
func ResolveWindowEnvironment(ctx context.Context, c *Client, wsID string) (*WindowEnvironment, error) {
	if wsID == "" {
		return nil, nil
	}
	wins, err := ListManagedWindows(ctx, c)
	if err != nil {
		return nil, err
	}
	var found *ManagedWindowInfo
	for i := range wins {
		if wins[i].WorkspaceID == wsID {
			found = &wins[i]
			break
		}
	}
	if found == nil {
		return nil, nil
	}
	panes, err := ListPanesInWindow(ctx, c, found.ID)
	if err != nil {
		return nil, err
	}
	env := &WindowEnvironment{
		WindowID: found.ID, WindowName: found.Name, SessionID: found.SessionID,
		WorkspaceID: found.WorkspaceID, Generation: found.Generation,
		Panes: map[string]string{}, PaneList: panes,
	}
	for _, p := range panes {
		if p.Role != "" {
			if _, exists := env.Panes[p.Role]; !exists {
				env.Panes[p.Role] = p.ID
			}
		}
	}
	return env, nil
}

func (c *Client) SetWindowOpt(ctx context.Context, windowID, key, val string) error {
	_, err := c.RunChecked(ctx, "set-option", "-w", "-t", windowID, key, val)
	return err
}

// CreateWindowInSession creates a detached window inside an existing host session
// tagged with window-scoped MuxGrove options. Session options are never modified.
func CreateWindowInSession(ctx context.Context, c *Client, sessionID, name, cwd, wsID, generation string, extraEnv map[string]string) (string, string, string, error) {
	args := []string{"new-window", "-d", "-t", sessionID}
	if name != "" {
		args = append(args, "-n", name)
	}
	args = append(args, c.sessionEnvFlags()...)
	args = appendEnvFlags(args, extraEnv)
	args = append(args, "-c", cwd, "-P", "-F", "#{window_id}\t#{pane_id}")
	out, err := c.RunChecked(ctx, args...)
	if err != nil {
		return "", "", "", err
	}
	f := splitFields(strings.Split(out, "\n")[0], 2)
	winID, paneID := f[0], f[1]
	for _, kv := range [][2]string{
		{OptWindowWorkspace, wsID},
		{OptWindowGeneration, generation},
		{OptWindowPath, cwd},
	} {
		if err := c.SetWindowOpt(ctx, winID, kv[0], kv[1]); err != nil {
			return winID, paneID, "", fmt.Errorf("set window option %s: %w", kv[0], err)
		}
	}
	_ = c.SetWindowOpt(ctx, winID, "automatic-rename", "off")
	actualName := name
	if n, err := c.RunChecked(ctx, "display-message", "-p", "-t", winID, "#{window_name}"); err == nil && n != "" {
		actualName = n
	}
	return winID, paneID, actualName, nil
}

// FindProjectSession finds a live WT project session tagged with projectID.
func FindProjectSession(ctx context.Context, c *Client, projectID string) (sessionID, sessionName string, found bool, err error) {
	if projectID == "" {
		return "", "", false, nil
	}
	resRun, err := c.Run(ctx, "list-sessions", "-F", "#{session_id}\t#{session_name}\t#{@muxgrove_project_id}")
	if err != nil {
		return "", "", false, err
	}
	if resRun.ExitCode != 0 {
		msg := resRun.Stderr + resRun.Stdout
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") || strings.Contains(msg, "No such file or directory") {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("tmux list-sessions failed: %s", strings.TrimSpace(msg))
	}
	out := strings.TrimRight(resRun.Stdout, "\n")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		f := splitFields(line, 3)
		if f[2] == projectID {
			return f[0], f[1], true, nil
		}
	}
	return "", "", false, nil
}

// CreateProjectSession creates a session named WT-<name> tagged with OptProjectSessionID.
// Never sets @muxgrove_workspace so the session itself is not a single-worktree binding.
func CreateProjectSession(ctx context.Context, c *Client, name, cwd, projectID string) (sessID, winID, paneID, actualSessName, actualWinName string, err error) {
	out, err := c.RunChecked(ctx, "new-session", "-d", "-s", name, "-c", cwd, "-P", "-F", "#{session_id}\t#{window_id}\t#{pane_id}\t#{window_name}")
	if err != nil {
		return "", "", "", "", "", err
	}
	f := splitFields(strings.Split(out, "\n")[0], 4)
	sessID, winID, paneID, actualWinName = f[0], f[1], f[2], f[3]
	if _, err = c.RunChecked(ctx, "set-option", "-t", sessID, OptProjectSessionID, projectID); err != nil {
		return sessID, winID, paneID, "", "", err
	}
	if s, err := c.RunChecked(ctx, "display-message", "-p", "-t", sessID, "#{session_name}"); err == nil && s != "" {
		actualSessName = s
	} else {
		actualSessName = name
	}
	return sessID, winID, paneID, actualSessName, actualWinName, nil
}
