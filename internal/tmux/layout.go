package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"muxgrove/internal/template"
)

// ProviderCommandResolver can be overridden by the agent package; default launches binary.
var ProviderCommandResolver = func(provider string) []string {
	return []string{provider}
}

func paneCommandForClient(p template.ResolvedPane, c *Client) []string {
	var cmd []string
	if len(p.Command) > 0 {
		cmd = append([]string{}, p.Command...)
	} else if p.Provider != "" {
		cmd = append([]string{}, ProviderCommandResolver(p.Provider)...)
	} else {
		return nil // login shell
	}
	// Resolve executable against client PATH so tmux exec does not depend on server env.
	if cmd[0] != "" && !strings.Contains(cmd[0], "/") {
		if full := lookPathIn(cmd[0], envValue(c.Env, "PATH")); full != "" {
			cmd[0] = full
		}
	}
	label := p.Role
	if label == "" {
		label = "process"
	}
	return ShellFallbackCommand(cmd, label)
}

func shellQuoteArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// ShellFallbackCommand runs cmd and then execs a login shell on any exit code so the
// tmux pane never becomes a dead pane (remain-on-exit=failed) or closes on exit 0.
// Trapped INT/QUIT are reset to default in the executed child per POSIX while keeping
// the wrapper shell alive to finish exec'ing the login shell.
func ShellFallbackCommand(cmd []string, label string) []string {
	if len(cmd) == 0 {
		return cmd
	}
	if label == "" {
		label = "process"
	}
	parts := make([]string, 0, len(cmd))
	for _, a := range cmd {
		parts = append(parts, shellQuoteArg(a))
	}
	script := "trap ':' INT QUIT\n" +
		strings.Join(parts, " ") +
		"\nrc=$?\n" +
		"command tmux set-option -p -t \"$TMUX_PANE\" @muxgrove_shell_fallback 1 >/dev/null 2>&1 || true\n" +
		"if [ \"$rc\" -ne 0 ]; then printf '\\n[muxgrove] %s exited with status %s\\n' " + shellQuoteArg(label) + " \"$rc\" >&2; fi\n" +
		"trap - INT QUIT\nexec \"${SHELL:-/bin/sh}\" -l"
	return []string{"/bin/sh", "-c", script}
}

func paneCommand(p template.ResolvedPane) []string {
	if len(p.Command) > 0 {
		return p.Command
	}
	if p.Provider != "" {
		return ProviderCommandResolver(p.Provider)
	}
	return nil
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return strings.TrimPrefix(kv, key+"=")
		}
	}
	return ""
}

func lookPathIn(file, pathEnv string) string {
	if pathEnv == "" {
		return ""
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, file)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cand
		}
	}
	return ""
}

func (c *Client) sessionEnvFlags() []string {
	path := envValue(c.Env, "PATH")
	if path != "" {
		return []string{"-e", "PATH=" + path}
	}
	return nil
}

func appendEnvFlags(args []string, env map[string]string) []string {
	for k, v := range env {
		if validEnvKey(k) {
			args = append(args, "-e", k+"="+v)
		}
	}
	return args
}

func validEnvKey(k string) bool {
	if k == "" || strings.Contains(k, "=") {
		return false
	}
	for _, r := range k {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

func (c *Client) runLayoutCmd(ctx context.Context, args ...string) (string, error) {
	return c.RunChecked(ctx, args...)
}

// ApplyLayout builds windows/panes for res in sessionID and repairs only missing or dead
// panes, leaving running panes (and their processes) untouched.
func ApplyLayout(ctx context.Context, c *Client, sessionID string, res *template.Resolved, basePaneID string) (map[string]string, error) {
	if _, err := c.runLayoutCmd(ctx, "set-option", "-t", sessionID, "remain-on-exit", "failed"); err != nil {
		return nil, err
	}
	for k, v := range res.Env {
		if validEnvKey(k) {
			_, _ = c.runLayoutCmd(ctx, "set-environment", "-t", sessionID, k, v)
		}
	}

	// Window inventory.
	winOut, err := c.runLayoutCmd(ctx, "list-windows", "-t", sessionID, "-F", "#{window_id}\t#{@muxgrove_win}")
	if err != nil {
		return nil, err
	}
	winByName := map[string]string{}
	var orderedWins []string
	for _, line := range strings.Split(strings.TrimSpace(winOut), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		wid := parts[0]
		orderedWins = append(orderedWins, wid)
		if len(parts) > 1 && parts[1] != "" {
			winByName[parts[1]] = wid
		}
	}
	if len(orderedWins) == 0 {
		return nil, fmt.Errorf("session %s has no windows", sessionID)
	}

	// Existing pane inventory (includes dead panes via remain-on-exit).
	existingPanes, err := ListPanes(ctx, c, sessionID)
	if err != nil {
		return nil, err
	}
	byRole := map[string]PaneInfo{}
	byID := map[string]PaneInfo{}
	for _, p := range existingPanes {
		byID[p.ID] = p
		if p.Role != "" {
			byRole[p.Role] = p
		}
	}

	// Group resolved panes by window order.
	type wGroup struct {
		name  string
		panes []template.ResolvedPane
	}
	byWinIdx := map[int][]template.ResolvedPane{}
	var winOrder []int
	for _, p := range res.Panes {
		if _, seen := byWinIdx[p.WindowIndex]; !seen {
			winOrder = append(winOrder, p.WindowIndex)
		}
		byWinIdx[p.WindowIndex] = append(byWinIdx[p.WindowIndex], p)
	}
	var groups []wGroup
	for _, idx := range winOrder {
		groups = append(groups, wGroup{name: res.Windows[idx], panes: byWinIdx[idx]})
	}

	resultPanes := map[string]string{}
	roleWindow := map[string]string{}
	rolePaneID := map[string]string{}

	for gi, grp := range groups {
		winName := grp.name
		winID := winByName[winName]
		createdFirstTogether := false
		if winID == "" {
			if gi == 0 && len(orderedWins) > 0 {
				winID = orderedWins[0]
			} else {
				first := grp.panes[0]
				args := []string{"new-window", "-d", "-t", sessionID, "-n", winName}
				args = append(args, c.sessionEnvFlags()...)
				args = appendEnvFlags(args, res.Env)
				args = append(args, "-c", first.CWD, "-P", "-F", "#{window_id}\t#{pane_id}")
				args = appendCommandTail(args, paneCommandForClient(first, c))
				out, err := c.runLayoutCmd(ctx, args...)
				if err != nil {
					return resultPanes, fmt.Errorf("new-window %s: %w", winName, err)
				}
				f := strings.Split(strings.TrimSpace(strings.Split(out, "\n")[0]), "\t")
				winID = f[0]
				if err := c.finishNewPane(ctx, first, f[1], winID, resultPanes, roleWindow, rolePaneID); err != nil {
					return resultPanes, err
				}
				byRole[first.Role] = PaneInfo{ID: f[1], WindowID: winID, Role: first.Role}
				createdFirstTogether = true
			}
			if _, err := c.runLayoutCmd(ctx, "set-option", "-t", winID, "@muxgrove_win", winName); err != nil {
				return resultPanes, err
			}
			winByName[winName] = winID
		}

		_ = c.SetWindowOpt(ctx, winID, "remain-on-exit", "failed")
		for pi, p := range grp.panes {
			if pi == 0 && createdFirstTogether {
				continue
			}
			if stInfo, statErr := os.Stat(p.CWD); statErr != nil || !stInfo.IsDir() {
				return resultPanes, fmt.Errorf("pane %s cwd %s does not exist or is not a directory", p.Role, p.CWD)
			}
			if ep, ok := byRole[p.Role]; ok {
				if !ep.Dead && !ep.FallbackShell {
					resultPanes[p.Role] = ep.ID
					rolePaneID[p.Role] = ep.ID
					roleWindow[p.Role] = ep.WindowID
					continue
				}
				// Dead or exited-to-shell pane with this role -> respawn in place (same pane ID).
				if err := c.respawnAndTag(ctx, p, ep.ID, ep.WindowID); err != nil {
					return resultPanes, err
				}
				resultPanes[p.Role] = ep.ID
				rolePaneID[p.Role] = ep.ID
				roleWindow[p.Role] = ep.WindowID
				continue
			}

			if pi == 0 {
				// First pane of an existing window: use an unroled base pane or respawn basePaneID.
				panesInWin, _ := ListPanesInWindow(ctx, c, winID)
				baseID := ""
				for _, bp := range panesInWin {
					if bp.Role == "" || (basePaneID != "" && bp.ID == basePaneID) {
						baseID = bp.ID
						break
					}
				}
				if baseID == "" && basePaneID != "" && gi == 0 {
					baseID = basePaneID
				}
				if baseID != "" {
					if err := c.respawnAndTag(ctx, p, baseID, winID); err != nil {
						return resultPanes, err
					}
					resultPanes[p.Role] = baseID
					rolePaneID[p.Role] = baseID
					roleWindow[p.Role] = winID
					continue
				}
				if len(panesInWin) > 0 {
					paneID, serr := splitRolePane(ctx, c, p, panesInWin[0].ID, true, res.Env)
					if serr != nil {
						return resultPanes, serr
					}
					if err := c.finishNewPane(ctx, p, paneID, winID, resultPanes, roleWindow, rolePaneID); err != nil {
						return resultPanes, err
					}
					byRole[p.Role] = PaneInfo{ID: paneID, WindowID: winID, Role: p.Role}
					continue
				}
			}

			targetPaneID := rolePaneID[p.SplitTarget]
			if targetPaneID != "" && !c.TargetExists(ctx, "pane", targetPaneID) {
				return resultPanes, fmt.Errorf("split target pane %s for role %q no longer exists", targetPaneID, p.Role)
			}
			if targetPaneID == "" {
				return resultPanes, fmt.Errorf("split target role %q for %q has no pane ID yet", p.SplitTarget, p.Role)
			}
			paneID, serr := splitRolePane(ctx, c, p, targetPaneID, false, res.Env)
			if serr != nil {
				return resultPanes, serr
			}
			if err := c.finishNewPane(ctx, p, paneID, winID, resultPanes, roleWindow, rolePaneID); err != nil {
				return resultPanes, err
			}
			byRole[p.Role] = PaneInfo{ID: paneID, WindowID: winID, Role: p.Role}
		}
	}

	// Select focus role window/pane inside session for attached/switching client.
	focusRole := res.FocusRole
	if focusRole == "" {
		if id, ok := resultPanes["editor"]; ok && id != "" {
			focusRole = "editor"
		} else if len(resultPanes) > 0 {
			for r := range resultPanes {
				if focusRole == "" || r < focusRole {
					focusRole = r
				}
			}
		}
	}
	if pid := resultPanes[focusRole]; pid != "" {
		_, _ = c.runLayoutCmd(ctx, "select-window", "-t", roleWindow[focusRole])
		_, _ = c.runLayoutCmd(ctx, "select-pane", "-t", pid)
	}
	return resultPanes, nil
}

// ApplyWindowLayout applies ONLY the first window group's pane layout inside windowID.
// Unlike ApplyLayout it never reads or mutates sibling windows or session options/env,
// making it safe for window-mode environments inside shared multi-project sessions.
func ApplyWindowLayout(ctx context.Context, c *Client, windowID string, res *template.Resolved, basePaneID string) (map[string]string, error) {
	if err := c.SetWindowOpt(ctx, windowID, "remain-on-exit", "failed"); err != nil {
		return nil, err
	}
	existingPanes, err := ListPanesInWindow(ctx, c, windowID)
	if err != nil {
		return nil, err
	}
	byRole := map[string]PaneInfo{}
	for _, p := range existingPanes {
		if p.Role != "" {
			if _, exists := byRole[p.Role]; !exists {
				byRole[p.Role] = p
			}
		}
	}

	var firstGroup []template.ResolvedPane
	if len(res.Panes) > 0 {
		firstIdx := res.Panes[0].WindowIndex
		for _, p := range res.Panes {
			if p.WindowIndex == firstIdx {
				firstGroup = append(firstGroup, p)
			}
		}
	}
	resultPanes := map[string]string{}
	rolePaneID := map[string]string{}

	respawnWinPane := func(p template.ResolvedPane, paneID string) error {
		args := []string{"respawn-pane", "-k", "-t", paneID}
		args = append(args, c.sessionEnvFlags()...)
		args = appendEnvFlags(args, res.Env)
		args = append(args, "-c", p.CWD)
		args = appendCommandTail(args, paneCommandForClient(p, c))
		if _, err := c.runLayoutCmd(ctx, args...); err != nil {
			return fmt.Errorf("respawn role %s: %w", p.Role, err)
		}
		if err := c.SetPaneRole(ctx, paneID, p.Role); err != nil {
			return err
		}
		_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_shell_fallback", "0")
		if p.Provider != "" {
			_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_provider", p.Provider)
		}
		return nil
	}

	for pi, p := range firstGroup {
		if stInfo, statErr := os.Stat(p.CWD); statErr != nil || !stInfo.IsDir() {
			return resultPanes, fmt.Errorf("pane %s cwd %s does not exist or is not a directory", p.Role, p.CWD)
		}
		if ep, ok := byRole[p.Role]; ok {
			if !ep.Dead && !ep.FallbackShell {
				resultPanes[p.Role] = ep.ID
				rolePaneID[p.Role] = ep.ID
				continue
			}
			// Dead or exited-to-shell pane: respawn in place, keeping the pane ID.
			if err := respawnWinPane(p, ep.ID); err != nil {
				return resultPanes, err
			}
			resultPanes[p.Role] = ep.ID
			rolePaneID[p.Role] = ep.ID
			continue
		}
		if pi == 0 {
			panesInWin, _ := ListPanesInWindow(ctx, c, windowID)
			baseID := ""
			if basePaneID != "" {
				for _, bp := range panesInWin {
					if bp.ID == basePaneID {
						baseID = bp.ID
						break
					}
				}
			}
			if baseID == "" {
				for _, bp := range panesInWin {
					if bp.Role == "" || bp.Role == p.Role {
						baseID = bp.ID
						break
					}
				}
			}
			if baseID != "" {
				if err := respawnWinPane(p, baseID); err != nil {
					return resultPanes, err
				}
				resultPanes[p.Role] = baseID
				rolePaneID[p.Role] = baseID
				continue
			}
			if len(panesInWin) > 0 {
				paneID, serr := splitRolePane(ctx, c, p, panesInWin[0].ID, true, res.Env)
				if serr != nil {
					return resultPanes, serr
				}
				if err := c.SetPaneRole(ctx, paneID, p.Role); err != nil {
					return resultPanes, err
				}
				if p.Provider != "" {
					_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_provider", p.Provider)
				}
				resultPanes[p.Role] = paneID
				rolePaneID[p.Role] = paneID
				continue
			}
		}

		targetPaneID := rolePaneID[p.SplitTarget]
		if targetPaneID == "" || !c.TargetExists(ctx, "pane", targetPaneID) {
			return resultPanes, fmt.Errorf("split target role %q for %q has no live pane", p.SplitTarget, p.Role)
		}
		paneID, serr := splitRolePane(ctx, c, p, targetPaneID, false, res.Env)
		if serr != nil {
			return resultPanes, serr
		}
		if err := c.SetPaneRole(ctx, paneID, p.Role); err != nil {
			return resultPanes, err
		}
		if p.Provider != "" {
			_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_provider", p.Provider)
		}
		resultPanes[p.Role] = paneID
		rolePaneID[p.Role] = paneID
		byRole[p.Role] = PaneInfo{ID: paneID, WindowID: windowID, Role: p.Role}
	}

	focusRole := res.FocusRole
	if focusRole == "" {
		if _, ok := resultPanes["editor"]; ok {
			focusRole = "editor"
		}
	}
	if pid := resultPanes[focusRole]; pid != "" {
		_, _ = c.runLayoutCmd(ctx, "select-pane", "-t", pid)
	}
	return resultPanes, nil
}

func appendCommandTail(args, cmd []string) []string {
	if len(cmd) > 0 {
		args = append(args, "--")
		args = append(args, cmd...)
	}
	return args
}

func (c *Client) finishNewPane(ctx context.Context, p template.ResolvedPane, paneID, winID string, resultPanes map[string]string, roleWindow map[string]string, rolePaneID map[string]string) error {
	if paneID == "" {
		return fmt.Errorf("empty pane id for role %s", p.Role)
	}
	if err := c.SetPaneRole(ctx, paneID, p.Role); err != nil {
		return err
	}
	_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_shell_fallback", "0")
	if p.Provider != "" {
		_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_provider", p.Provider)
	}
	resultPanes[p.Role] = paneID
	roleWindow[p.Role] = winID
	rolePaneID[p.Role] = paneID
	return nil
}

func (c *Client) respawnAndTag(ctx context.Context, p template.ResolvedPane, paneID, winID string) error {
	args := []string{"respawn-pane", "-k", "-t", paneID}
	args = append(args, c.sessionEnvFlags()...)
	args = append(args, "-c", p.CWD)
	args = appendCommandTail(args, paneCommandForClient(p, c))
	if _, err := c.runLayoutCmd(ctx, args...); err != nil {
		return fmt.Errorf("respawn role %s: %w", p.Role, err)
	}
	if err := c.SetPaneRole(ctx, paneID, p.Role); err != nil {
		return err
	}
	_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_shell_fallback", "0")
	if p.Provider != "" {
		_, _ = c.runLayoutCmd(ctx, "set-option", "-p", "-t", paneID, "@muxgrove_provider", p.Provider)
	}
	_, _ = c.runLayoutCmd(ctx, "set-option", "-t", winID, "@muxgrove_win", p.Window)
	return nil
}

func ListPanesInWindow(ctx context.Context, c *Client, windowID string) ([]PaneInfo, error) {
	format := "#{pane_id}\t#{window_id}\t#{session_id}\t#{@muxgrove_role}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_dead}\t#{pane_pid}\t#{@muxgrove_shell_fallback}"
	out, err := c.runLayoutCmd(ctx, "list-panes", "-t", windowID, "-F", format)
	if err != nil {
		return nil, err
	}
	var res []PaneInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		f := splitFields(line, 9)
		pid, _ := strconv.Atoi(strings.TrimSpace(f[7]))
		res = append(res, PaneInfo{ID: f[0], WindowID: f[1], SessionID: f[2], Role: f[3], Command: f[4], CWD: f[5], Dead: f[6] == "1", PID: pid, FallbackShell: strings.TrimSpace(f[8]) == "1"})
	}
	return res, nil
}

// PaneExecutableMissing is a small helper for callers checking provider binaries before launch.
func PaneExecutableMissing(cmdName string) bool {
	if cmdName == "" {
		return false
	}
	_, err := exec.LookPath(cmdName)
	return err != nil && !filepathExists(cmdName)
}

func filepathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func splitRolePane(ctx context.Context, c *Client, p template.ResolvedPane, targetPaneID string, before bool, env map[string]string) (string, error) {
	args := []string{"split-window", "-d", "-P", "-F", "#{pane_id}", "-t", targetPaneID}
	switch p.Direction {
	case "right":
		args = append(args, "-h")
	case "left":
		args = append(args, "-h", "-b")
	case "down":
		args = append(args, "-v")
	case "up":
		args = append(args, "-v", "-b")
	default:
		args = append(args, "-h")
	}
	if before {
		hasBefore := false
		for _, a := range args {
			if a == "-b" {
				hasBefore = true
			}
		}
		if !hasBefore {
			args = append(args, "-b")
		}
	}
	if p.Size > 0 {
		args = append(args, "-p", fmt.Sprintf("%d", p.Size))
	}
	args = append(args, c.sessionEnvFlags()...)
	args = appendEnvFlags(args, env)
	args = append(args, "-c", p.CWD)
	args = appendCommandTail(args, paneCommandForClient(p, c))
	out, err := c.runLayoutCmd(ctx, args...)
	if err != nil {
		return "", fmt.Errorf("split role %s: %w", p.Role, err)
	}
	paneID := strings.TrimSpace(strings.Split(out, "\n")[0])
	if paneID == "" {
		return "", fmt.Errorf("split role %s returned empty pane ID", p.Role)
	}
	return paneID, nil
}
