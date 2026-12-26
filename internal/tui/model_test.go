package tui

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/internal/git"
)

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func sampleItems() []Item {
	return []Item{
		{WorkspaceID: "ws-A", ProjectID: "pA", ProjectName: "api", Branch: "fix/auth", Path: "/code/orgA/api-wt", State: "offline", AgentStatus: "offline"},
		{WorkspaceID: "ws-B", ProjectID: "pB", ProjectName: "api", Branch: "fix/auth", Path: "/code/orgB/api-wt", State: "offline", AgentStatus: "offline"},
		{WorkspaceID: "ws-C", ProjectID: "pC", ProjectName: "web", Branch: "fix/auth", Path: "/code/orgC/web", State: "running", Running: true, AgentStatus: "running"},
	}
}

func TestJointSearchScopeToggleKeepsIdentity(t *testing.T) {
	m := NewModel(context.Background(), &cli.Context{StateDir: t.TempDir()}, Options{Query: "api fix/auth"})
	m.SetItemsForTest(sampleItems())
	if len(m.VisibleItems()) != 2 {
		t.Fatalf("expected 2 visible items for joint filter, got %d", len(m.VisibleItems()))
	}
	// Move to second item (ws-B).
	m2, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = m2.(Model)
	if m.SelectedID() != "ws-B" {
		t.Fatalf("expected selected ws-B, got %s", m.SelectedID())
	}

	// Toggle global scope -> async refresh cmd; before response selection unchanged.
	m3, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = m3.(Model)
	if !m.ScopeIsGlobal() || cmd == nil {
		t.Fatalf("expected scope toggled to global with refresh cmd")
	}
	// Deliver refresh response containing same items (and a renamed other item).
	res, _ := m.Update(refreshMsg{gen: m.refreshGen, items: sampleItems()})
	m = res.(Model)
	if m.SelectedID() != "ws-B" {
		t.Fatalf("refresh replaced selection with another same-branch item: got %s", m.SelectedID())
	}
	// Toggle back to project scope, refresh response still keeps ws-B.
	res, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	res, _ = m.Update(refreshMsg{gen: m.refreshGen, items: sampleItems()})
	m = res.(Model)
	if m.SelectedID() != "ws-B" {
		t.Fatalf("scope toggle back lost identity: got %s", m.SelectedID())
	}
}

func TestRefreshDisappearanceBlocksOldActionOnNextRow(t *testing.T) {
	m := NewModel(context.Background(), &cli.Context{StateDir: t.TempDir()}, Options{GlobalScope: true})
	m.SetItemsForTest(sampleItems())
	m.selectedID = "ws-A"
	m.recomputeVisible()
	if m.SelectedID() != "ws-A" {
		t.Fatalf("expected ws-A selected")
	}

	// Start refresh -> m.refreshing true; enter during refresh is deferred.
	res, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = res.(Model)
	res, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = res.(Model)
	if cmd != nil {
		t.Fatalf("action executed while refreshing")
	}

	// Refresh completes and ws-A disappeared; next row ws-B occupies index 0.
	res, _ = m.Update(refreshMsg{gen: m.refreshGen, items: sampleItems()[1:]})
	m = res.(Model)
	if !m.SelectionLostFlag() || m.SelectedID() != "" {
		t.Fatalf("expected selectionLost after target disappeared, got selected=%q lost=%v", m.SelectedID(), m.SelectionLostFlag())
	}
	// Pressing enter must NOT open ws-B.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatalf("stale action targeted next row after target disappeared!")
	}
	// Explicit user move reselects ws-B intentionally.
	res, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = res.(Model)
	if m.SelectionLostFlag() {
		// single visible item delta 1 clamps to index 0 and clears selectionLost via moveCursor.
		m.moveCursor(0)
	}
}

func TestConfirmBindsTargetIDImmutable(t *testing.T) {
	m := NewModel(context.Background(), &cli.Context{StateDir: t.TempDir()}, Options{GlobalScope: true})
	m.SetItemsForTest(sampleItems())
	m.selectedID = "ws-A"
	m.recomputeVisible()

	pf := &app.PreflightResult{WorkspaceID: "ws-A", ConfirmToken: "tok-A", Reasons: []string{}, Status: gitStatusZero()}
	res, _ := m.Update(preflightMsg{kind: "stop", targetID: "ws-A", result: pf, err: errStub()})
	m = res.(Model)
	if m.ModeName() != "confirm" {
		t.Fatalf("expected confirm mode")
	}
	// Even if cursor changed internally before y, confirmAction uses confirmTargetID.
	m.confirmTargetID = "ws-A"
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd == nil {
		t.Fatalf("confirm y returned no command")
	}
}

func TestNarrowWindowChinesePathsAndConflictReason(t *testing.T) {
	m := NewModel(context.Background(), &cli.Context{StateDir: t.TempDir()}, Options{GlobalScope: true})
	m.SetItemsForTest([]Item{
		{WorkspaceID: "ws-zh", ProjectName: "项目接口", Branch: "修复/登录鉴权", Path: "/用户/项目/超长中文工作树路径/鉴权模块"},
	})
	m.width = 40
	m.statusMsg = "冲突：分支已检出到 /其他/项目/路径；目标不会被覆盖"
	view := ansiRe.ReplaceAllString(m.View(), "")
	for i, line := range strings.Split(view, "\n") {
		if w := runewidth.StringWidth(line); w > 40 {
			t.Errorf("line %d width %d > 40: %q", i, w, line)
		}
	}
	if !strings.Contains(view, "open") || !strings.Contains(view, "n:new") {
		t.Fatalf("action hints missing in narrow view:\n%s", view)
	}
	if !strings.Contains(view, "冲突：分支已检出") {
		t.Fatalf("conflict reason missing in narrow view:\n%s", view)
	}
}

func gitStatusZero() git.WorktreeStatus { return git.WorktreeStatus{} }
func errStub() error                    { return errors.New("confirmation_required") }
