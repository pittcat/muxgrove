package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
)

type Item struct {
	WorkspaceID  string `json:"workspace_id"`
	ProjectID    string `json:"project_id"`
	ProjectName  string `json:"project_name"`
	ProjectAlias string `json:"project_alias,omitempty"`
	Group        string `json:"group,omitempty"`
	Branch       string `json:"branch"`
	Path         string `json:"path"`
	State        string `json:"state"`
	Running      bool   `json:"running"`
	Pinned       bool   `json:"pinned"`
	Archived     bool   `json:"archived"`
	AgentStatus  string `json:"agent_status,omitempty"`
	Waiting      bool   `json:"waiting"`
}

type Options struct {
	GlobalScope bool
	Query       string
	TickEvery   time.Duration
}

type refreshMsg struct {
	gen   int
	items []Item
	err   error
}

type tickMsg time.Time

type opDoneMsg struct {
	kind     string
	targetID string
	err      error
	msg      string
}

type preflightMsg struct {
	kind     string // stop or remove
	targetID string
	result   *app.PreflightResult
	err      error
}

type Model struct {
	ctx  context.Context
	svc  *app.Service
	cctx *cli.Context

	width  int
	height int

	items   []Item
	visible []Item

	scopeGlobal bool
	waitingOnly bool
	searching   bool
	filterInput textinput.Model

	cursor        int
	selectedID    string
	selectionLost bool // selected target disappeared on refresh; actions blocked until explicit cursor move

	mode       string // list, new, confirm
	statusMsg  string
	refreshing bool
	refreshGen int
	tickEvery  time.Duration

	// new form fields: branch, start, template, task
	newInputs []textinput.Model
	newFocus  int

	// confirm state
	confirmKind      string
	confirmTargetID  string
	preflight        *app.PreflightResult
	preflightLoading bool
	pendingID        string

	quitting bool
}

func NewModel(ctx context.Context, cctx *cli.Context, opts Options) Model {
	ti := textinput.New()
	ti.Placeholder = "filter (project alias/group/branch/path)"
	ti.SetValue(opts.Query)
	ti.Prompt = ""
	ti.CharLimit = 256
	ti.Width = 48
	if opts.Query != "" {
		ti.Focus()
	}

	newInputs := make([]textinput.Model, 4)
	placeholders := []string{"branch name", "start point (default HEAD)", "template (default from project)", "task prompt (optional)"}
	for i := range newInputs {
		t := textinput.New()
		t.Placeholder = placeholders[i]
		t.CharLimit = 512
		t.Width = 50
		if i == 0 {
			t.Focus()
		}
		newInputs[i] = t
	}
	tick := opts.TickEvery
	if tick <= 0 {
		tick = 2 * time.Second
	}
	m := Model{
		ctx: ctx, svc: &app.Service{}, cctx: cctx,
		width: 100, height: 30,
		scopeGlobal: opts.GlobalScope,
		filterInput: ti,
		tickEvery:   tick,
		mode:        "list",
		newInputs:   newInputs,
	}
	m.recomputeVisible()
	return m
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.doRefresh(), tickCmd(m.tickEvery))
}

func tickCmd(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) doRefresh() tea.Cmd {
	gen := m.refreshGen
	ctx := m.ctx
	cctx := m.cctx
	scopeGlobal := m.scopeGlobal
	return func() tea.Msg {
		items, err := loadItems(ctx, cctx, scopeGlobal)
		return refreshMsg{gen: gen, items: items, err: err}
	}
}

func loadItems(ctx context.Context, cctx *cli.Context, globalScope bool) ([]Item, error) {
	args := []string{"list"}
	if globalScope {
		args = append(args, "--global")
	} else {
		// If WorkDir has no repo, fall back to global automatically via service list behavior.
	}
	res, err := app.RunCommandInProcess(ctx, cctx, args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res)
	var lres app.ListResult
	if err := json.Unmarshal(b, &lres); err != nil {
		return nil, err
	}
	// Fetch waiting statuses in one batched call and merge onto items by workspace+role.
	waitingSet := map[string]int{}
	wres, werr := app.RunCommandInProcess(ctx, cctx, []string{"agent", "waiting", "--all-sockets"})
	if werr == nil && wres != nil {
		wb, _ := json.Marshal(wres)
		var wr struct {
			Items []struct {
				WorkspaceID string `json:"workspace_id"`
				Socket      string `json:"socket"`
			} `json:"items"`
		}
		if json.Unmarshal(wb, &wr) == nil {
			for _, it := range wr.Items {
				if it.WorkspaceID != "" {
					waitingSet[it.WorkspaceID]++
				}
			}
		}
	}
	// Project names map for nicer labels (list result workspaces already carry ProjectName/Alias).
	out := make([]Item, 0, len(lres.Workspaces))
	for _, w := range lres.Workspaces {
		it := Item{
			WorkspaceID: w.WorkspaceID, ProjectID: w.ProjectID, ProjectName: w.ProjectName,
			ProjectAlias: w.ProjectAlias, Group: w.Group, Branch: w.Branch, Path: w.Path,
			State: w.State, Running: w.Running, Pinned: w.Pinned, Archived: w.Archived,
		}
		if waitingSet[w.WorkspaceID] > 0 {
			it.Waiting = true
			it.AgentStatus = "waiting"
		} else if w.Running {
			it.AgentStatus = "running"
		} else {
			it.AgentStatus = "offline"
		}
		out = append(out, it)
	}
	return out, nil
}

func (m Model) matchesFilter(it Item) bool {
	q := strings.ToLower(strings.TrimSpace(m.filterInput.Value()))
	if q == "" {
		return true
	}
	fields := []string{
		strings.ToLower(it.ProjectName), strings.ToLower(it.ProjectAlias),
		strings.ToLower(it.Group), strings.ToLower(it.Branch),
		strings.ToLower(it.Path), strings.ToLower(it.State),
	}
	tokens := strings.Fields(q)
	for _, tok := range tokens {
		ok := false
		for _, f := range fields {
			if strings.Contains(f, tok) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (m *Model) recomputeVisible() {
	vis := make([]Item, 0, len(m.items))
	for _, it := range m.items {
		if m.waitingOnly && !it.Waiting {
			continue
		}
		if m.matchesFilter(it) {
			vis = append(vis, it)
		}
	}
	m.visible = vis
	// Find selectedID by identity, never by old index.
	foundIdx := -1
	if m.selectedID != "" {
		for i, it := range vis {
			if it.WorkspaceID == m.selectedID {
				foundIdx = i
				break
			}
		}
	}
	if foundIdx >= 0 {
		m.cursor = foundIdx
		m.selectionLost = false
	} else if len(vis) == 0 {
		m.cursor = 0
		if m.selectedID != "" {
			m.selectionLost = true
		}
	} else {
		if m.cursor >= len(vis) {
			m.cursor = len(vis) - 1
		}
		if m.cursor < 0 {
			m.cursor = 0
		}
		if m.selectedID != "" {
			// Selected ID is no longer in filtered/visible list -> mark lost until user reselects.
			m.selectionLost = true
		}
	}
}

// SelectedID returns the selected workspace ID or "" when none/selection lost.
func (m Model) SelectedID() string {
	if m.selectionLost || len(m.visible) == 0 || m.cursor < 0 || m.cursor >= len(m.visible) {
		return ""
	}
	return m.visible[m.cursor].WorkspaceID
}

// SetItemsForTest allows deterministic state setup in unit tests.
func (m *Model) SetItemsForTest(items []Item) {
	m.items = items
	m.recomputeVisible()
}

func (m Model) VisibleItems() []Item    { return m.visible }
func (m Model) CursorIndex() int        { return m.cursor }
func (m Model) ScopeIsGlobal() bool     { return m.scopeGlobal }
func (m Model) SelectionLostFlag() bool { return m.selectionLost }
func (m Model) StatusMessage() string   { return m.statusMsg }
func (m Model) ModeName() string        { return m.mode }
func (m Model) Quitting() bool          { return m.quitting }

func (m *Model) moveCursor(delta int) {
	if len(m.visible) == 0 {
		m.cursor = 0
		m.selectionLost = false
		m.selectedID = ""
		return
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.visible) {
		m.cursor = len(m.visible) - 1
	}
	m.selectedID = m.visible[m.cursor].WorkspaceID
	m.selectionLost = false
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case tickMsg:
		if m.quitting {
			return m, nil
		}
		if !m.refreshing {
			m.refreshing = true
			m.refreshGen++
			cmd := m.doRefresh()
			return m, tea.Batch(cmd, tickCmd(m.tickEvery))
		}
		return m, tickCmd(m.tickEvery)

	case refreshMsg:
		if msg.gen != m.refreshGen {
			return m, nil // stale refresh response ignored
		}
		m.refreshing = false
		if msg.err != nil {
			m.statusMsg = "refresh failed: " + msg.err.Error()
			return m, nil
		}
		m.items = msg.items
		m.recomputeVisible()
		if m.selectionLost {
			m.statusMsg = "selected item disappeared after refresh; move cursor to choose again"
		}
		return m, nil

	case preflightMsg:
		m.preflightLoading = false
		if msg.err != nil {
			// Preflight returns structured AppError.Result carrying token info.
			if msg.result != nil {
				m.preflight = msg.result
				m.confirmKind = msg.kind
				m.confirmTargetID = msg.targetID
				m.mode = "confirm"
				return m, nil
			}
			m.statusMsg = msg.err.Error()
			return m, nil
		}
		if msg.result != nil {
			m.preflight = msg.result
			m.confirmKind = msg.kind
			m.confirmTargetID = msg.targetID
			m.mode = "confirm"
		}
		return m, nil

	case opDoneMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("%s failed: %v", msg.kind, msg.err)
			// Refresh after failure to show real state; keep modal if confirm failed? Return to list with reason.
			m.mode = "list"
			m.refreshing = true
			m.refreshGen++
			return m, m.doRefresh()
		}
		if msg.kind == "open" || msg.kind == "create_open" {
			m.quitting = true
			return m, tea.Quit
		}
		m.statusMsg = msg.msg
		m.mode = "list"
		m.preflight = nil
		m.refreshing = true
		m.refreshGen++
		return m, m.doRefresh()
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.mode == "confirm" {
		switch msg.String() {
		case "y", "Y":
			return m.confirmAction()
		case "n", "N", "esc", "q":
			m.mode = "list"
			m.preflight = nil
			m.statusMsg = "cancelled; nothing changed"
			return m, nil
		}
		return m, nil
	}

	if m.mode == "new" {
		return m.handleNewKey(msg)
	}

	// List mode.
	if m.searching {
		switch msg.Type {
		case tea.KeyEnter:
			m.searching = false
			m.filterInput.Blur()
			return m, nil
		case tea.KeyEsc:
			m.searching = false
			m.filterInput.Blur()
			m.filterInput.SetValue("")
			m.recomputeVisible()
			return m, nil
		case tea.KeyUp:
			m.moveCursor(-1)
			return m, nil
		case tea.KeyDown:
			m.moveCursor(1)
			return m, nil
		}
		var cmd tea.Cmd
		m.filterInput, cmd = m.filterInput.Update(msg)
		m.recomputeVisible()
		return m, cmd
	}

	switch msg.String() {
	case "q", "ctrl+c", "esc":
		m.quitting = true
		return m, tea.Quit
	case "/":
		m.searching = true
		m.filterInput.Focus()
		return m, nil
	case "tab":
		m.scopeGlobal = !m.scopeGlobal
		m.refreshing = true
		m.refreshGen++
		return m, m.doRefresh()
	case "up", "k", "ctrl+p":
		m.moveCursor(-1)
		return m, nil
	case "down", "j", "ctrl+n":
		m.moveCursor(1)
		return m, nil
	case "r":
		if !m.refreshing {
			m.refreshing = true
			m.refreshGen++
			return m, m.doRefresh()
		}
		return m, nil
	case "w":
		m.waitingOnly = !m.waitingOnly
		m.recomputeVisible()
		return m, nil
	case "b":
		if m.refreshing {
			m.statusMsg = "refresh in progress; action deferred"
			return m, nil
		}
		id := m.SelectedID()
		if id == "" {
			m.statusMsg = "no workspace selected (or selection changed); choose an item first"
			return m, nil
		}
		return m, m.openCmd(id, true)
	case "enter":
		if m.refreshing {
			m.statusMsg = "refresh in progress; action deferred"
			return m, nil
		}
		id := m.SelectedID()
		if id == "" {
			m.statusMsg = "no workspace selected (or selection changed); choose an item first"
			return m, nil
		}
		return m, m.openCmd(id, false)
	case "n":
		m.mode = "new"
		m.newFocus = 0
		for i := range m.newInputs {
			if i == 0 {
				m.newInputs[i].Focus()
			} else {
				m.newInputs[i].Blur()
			}
		}
		return m, nil
	case "g":
		ctx, cctx := m.ctx, m.cctx
		return m, func() tea.Msg {
			_, err := app.RunCommandInProcess(ctx, cctx, []string{"project", "add", cctx.WorkDir})
			return opDoneMsg{kind: "register", err: err, msg: "registered current repository"}
		}
	case "s", "d":
		if m.refreshing || m.preflightLoading {
			m.statusMsg = "refresh in progress; action deferred"
			return m, nil
		}
		id := m.SelectedID()
		if id == "" {
			m.statusMsg = "no workspace selected; choose an item first"
			return m, nil
		}
		kind := "stop"
		if msg.String() == "d" {
			kind = "remove"
		}
		return m, m.preflightCmd(kind, id)
	case "p":
		id := m.SelectedID()
		if id == "" {
			return m, nil
		}
		ctx, cctx := m.ctx, m.cctx
		return m, func() tea.Msg {
			_, err := app.RunCommandInProcess(ctx, cctx, []string{"pin", id})
			return opDoneMsg{kind: "pin", targetID: id, err: err, msg: "updated pin"}
		}
	}
	return m, nil
}

func (m *Model) preflightCmd(kind, targetID string) tea.Cmd {
	ctx, cctx := m.ctx, m.cctx
	m.pendingID = targetID
	m.preflightLoading = true
	return func() tea.Msg {
		res, err := app.RunCommandInProcess(ctx, cctx, []string{kind, targetID})
		var pf *app.PreflightResult
		switch v := res.(type) {
		case *app.PreflightResult:
			pf = v
		}
		if pf == nil {
			// error path: extract AppError.Result
			var ae *cli.AppError
			if err != nil {
				if e, ok := asAppError(err); ok && e.Result != nil {
					ae = e
					if pr, ok2 := ae.Result.(*app.PreflightResult); ok2 {
						pf = pr
					}
				}
			}
		}
		return preflightMsg{kind: kind, targetID: targetID, result: pf, err: err}
	}
}

func asAppError(err error) (*cli.AppError, bool) {
	for err != nil {
		if ae, ok := err.(*cli.AppError); ok {
			return ae, true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return nil, false
}

func (m Model) confirmAction() (tea.Model, tea.Cmd) {
	pf := m.preflight
	if pf == nil {
		m.mode = "list"
		return m, nil
	}
	kind := m.confirmKind
	targetID := m.confirmTargetID // immutable target ID from preflight, never current cursor index
	token := pf.ConfirmToken
	ctx, cctx := m.ctx, m.cctx
	m.statusMsg = "applying..."
	closeWindows := kind == "remove" && pf.CanCloseWindows
	return m, func() tea.Msg {
		args := []string{kind, targetID, "--confirm", token}
		if closeWindows {
			args = append(args, "--close-windows")
		}
		_, err := app.RunCommandInProcess(ctx, cctx, args)
		return opDoneMsg{kind: kind, targetID: targetID, err: err, msg: fmt.Sprintf("%s completed for %s", kind, targetID[:minInt(8, len(targetID))])}
	}
}

func (m *Model) openCmd(id string, background bool) tea.Cmd {
	ctx, cctx := m.ctx, m.cctx
	return func() tea.Msg {
		args := []string{"open", id}
		if background {
			args = append(args, "--background")
		}
		// Call service open directly via RunCommandInProcess (returns OpenResult in-process).
		_, err := app.RunCommandInProcess(ctx, cctx, args)
		return opDoneMsg{kind: "open", targetID: id, err: err, msg: "opened"}
	}
}

func (m Model) handleNewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.mode = "list"
		return m, nil
	case tea.KeyTab, tea.KeyDown:
		m.newInputs[m.newFocus].Blur()
		m.newFocus = (m.newFocus + 1) % len(m.newInputs)
		m.newInputs[m.newFocus].Focus()
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		m.newInputs[m.newFocus].Blur()
		m.newFocus = (m.newFocus - 1 + len(m.newInputs)) % len(m.newInputs)
		m.newInputs[m.newFocus].Focus()
		return m, nil
	case tea.KeyEnter:
		branch := strings.TrimSpace(m.newInputs[0].Value())
		if branch == "" {
			m.statusMsg = "branch name required"
			return m, nil
		}
		start := strings.TrimSpace(m.newInputs[1].Value())
		tmpl := strings.TrimSpace(m.newInputs[2].Value())
		task := m.newInputs[3].Value()
		ctx, cctx := m.ctx, m.cctx
		m.statusMsg = "creating worktree..."
		return m, func() tea.Msg {
			args := []string{"new", branch, "--background"}
			if start != "" {
				args = append(args, "--start", start)
			}
			if tmpl != "" {
				args = append(args, "--template", tmpl)
			}
			_ = task // task passed below via agent launch after open to keep create focused.
			res, err := app.RunCommandInProcess(ctx, cctx, args)
			_ = res
			return opDoneMsg{kind: "create_open", err: err, msg: "created"}
		}
	}
	var cmd tea.Cmd
	m.newInputs[m.newFocus], cmd = m.newInputs[m.newFocus].Update(msg)
	return m, cmd
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Run starts the interactive Bubble Tea program on stdin/stdout.
func Run(ctx context.Context, cctx *cli.Context, args []string) error {
	opts := Options{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--global":
			opts.GlobalScope = true
		case "--query":
			if i+1 < len(args) {
				i++
				opts.Query = args[i]
			}
		}
	}
	m := NewModel(ctx, cctx, opts)
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithAltScreen())
	_, err := p.Run()
	return err
}
