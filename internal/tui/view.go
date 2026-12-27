package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("4"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
)

func fitWidth(s string, w int) string {
	if w <= 0 {
		return s
	}
	return runewidth.Truncate(s, w, "…")
}

func padWidth(s string, w int) string {
	s = runewidth.Truncate(s, w, "")
	return runewidth.FillRight(s, w)
}

func (m Model) View() string {
	w := m.width
	if w <= 0 {
		w = 100
	}
	switch m.mode {
	case "confirm":
		return m.viewConfirm(w)
	case "new":
		return m.viewNew(w)
	}
	return m.viewList(w)
}

func (m Model) viewList(w int) string {
	var b strings.Builder
	scope := "project"
	if m.scopeGlobal {
		scope = "global"
	}
	extra := ""
	if m.waitingOnly {
		extra = " [waiting only]"
	}
	header := fmt.Sprintf(" MuxGrove  scope:%s%s  items:%d/%d", scope, extra, len(m.visible), len(m.items))
	b.WriteString(titleStyle.Render(fitWidth(header, w)) + "\n")

	fline := " filter: " + m.filterInput.Value()
	if m.searching {
		fline += "  [typing... enter apply / esc clear]"
	} else {
		fline = m.filterInput.View()
		fline = " filter: " + fline
	}
	b.WriteString(dimStyle.Render(fitWidth(fline, w)) + "\n")

	if len(m.visible) == 0 {
		emptyMsg := " no workspaces match. press n to create, g to register current repo, or tab for global scope."
		if len(m.items) == 0 && m.scopeGlobal {
			emptyMsg = " no registered projects. press g to register current directory, n to create, q to quit."
		}
		b.WriteString(fitWidth(emptyMsg, w) + "\n")
	}

	// Column layout adapted to terminal width.
	projW := 18
	if w < 60 {
		projW = 10
	}
	stW := 12
	prefixW := 4 // "> "
	rest := w - prefixW - stW - projW - 6
	if rest < 16 {
		rest = 16
	}
	for i, it := range m.visible {
		proj := it.ProjectName
		if it.ProjectAlias != "" {
			proj = it.ProjectAlias
		}
		st := it.AgentStatus
		if st == "" {
			st = it.State
		}
		pin := "  "
		if it.Pinned {
			pin = "* "
		}
		mid := it.Branch + " " + it.Path
		row := pin + padWidth(fitWidth(proj, projW), projW) + " " + padWidth(fitWidth(st, stW), stW) + " " + fitWidth(mid, rest)
		line := "> " + row
		if i != m.cursor {
			line = "  " + row
		}
		line = fitWidth(line, w)
		if i == m.cursor {
			line = selStyle.Render(line)
		}
		b.WriteString(line + "\n")
	}

	// Status & key help always include action hints and conflict/failure reason.
	status := m.statusMsg
	if status == "" && m.selectionLost {
		status = "selection lost after refresh; move cursor to reselect"
	}
	b.WriteString("\n")
	if status != "" {
		b.WriteString(warnStyle.Render(fitWidth(" "+status, w)) + "\n")
	}
	help := " enter:open b:bg n:new s:stop d:remove w:wait p:pin r:refresh tab:scope /:filter g:add q:quit"
	b.WriteString(dimStyle.Render(fitWidth(help, w)) + "\n")
	return b.String()
}

func (m Model) viewConfirm(w int) string {
	var b strings.Builder
	pf := m.preflight
	title := fmt.Sprintf(" Confirm %s — impact preview", strings.ToUpper(m.confirmKind))
	b.WriteString(titleStyle.Render(fitWidth(title, w)) + "\n")
	if pf == nil {
		b.WriteString(fitWidth(" Loading preflight...", w) + "\n")
		return b.String()
	}
	b.WriteString(fitWidth(fmt.Sprintf(" workspace: %s", pf.WorkspaceID), w) + "\n")
	b.WriteString(fitWidth(fmt.Sprintf(" path: %s", pf.Path), w) + "\n")
	b.WriteString(fitWidth(fmt.Sprintf(" branch: %s   main:%v locked:%v", pf.Branch, pf.IsMain, pf.Locked), w) + "\n")
	b.WriteString(fitWidth(fmt.Sprintf(" status: tracked=%d untracked=%d ignored=%d", pf.Status.TrackedCount, pf.Status.UntrackedCount, pf.Status.IgnoredCount), w) + "\n")
	b.WriteString(fitWidth(fmt.Sprintf(" target env: %+v", pf.TargetEnvironment), w) + "\n")
	if len(pf.Environments) > 0 {
		for _, e := range pf.Environments {
			b.WriteString(fitWidth(fmt.Sprintf(" env: socket=%s session=%s state=%s clients=%v", e.Socket, e.SessionID, e.State, e.Clients), w) + "\n")
		}
	}
	if pf.Blocked {
		b.WriteString(errStyle.Render(fitWidth(" BLOCKED: "+strings.Join(pf.Reasons, "; "), w)) + "\n")
		if pf.CanCloseWindows {
			b.WriteString(warnStyle.Render(fitWidth(fmt.Sprintf(" y will close %d tmux window(s) on target socket and remove worktree.", pf.ClosableWindowCount), w)) + "\n")
		} else {
			b.WriteString(warnStyle.Render(fitWidth(" active environments must be stopped or worktree cleaned first.", w)) + "\n")
		}
	}
	b.WriteString("\n" + fitWidth(" y: confirm    n / esc: cancel (no changes)", w) + "\n")
	return b.String()
}

func (m Model) viewNew(w int) string {
	labels := []string{"Branch   : ", "Start at : ", "Template : ", "Task     : "}
	var b strings.Builder
	b.WriteString(titleStyle.Render(fitWidth(" New worktree environment", w)) + "\n")
	for i, l := range labels {
		line := " " + l + m.newInputs[i].View()
		b.WriteString(fitWidth(line, w) + "\n")
	}
	b.WriteString(dimStyle.Render(fitWidth(" tab/shift-tab: next field   enter: create & open   esc: cancel", w)) + "\n")
	if m.statusMsg != "" {
		b.WriteString(warnStyle.Render(fitWidth(" "+m.statusMsg, w)) + "\n")
	}
	return b.String()
}
